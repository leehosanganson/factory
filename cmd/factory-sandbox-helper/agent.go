package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/claude"
	"github.com/leehosanganson/factory/internal/harness/codex"
	"github.com/leehosanganson/factory/internal/harness/opencode"
	"github.com/leehosanganson/factory/internal/harness/pi"
	"github.com/leehosanganson/factory/internal/sandbox"
)

const (
	maxAgentLogBytes = 1 << 20
	maxCheckLogBytes = 1 << 20
	// resultReserve keeps room in the result for the evidence and logs.
	resultReserve        = 4 << 20
	resultReserveEntries = 16
)

// agentHarness runs the job's agent on the snapshot. workDir is the extracted
// snapshot; its parent is the sandbox's scratch space, where the helper lays
// out the run:
//
//	project/  the project, always at this path so a resumed session finds it
//	job/      job.json and the agent's state, moved out of the project
//	git/      the baseline Git repository, kept outside the project tree
//	home/     HOME for the agent and the checks; tmp/ is TMPDIR and /tmp
//
// An agent that fails still produces a result with its status and logs; only
// a fault in the sandbox itself returns an error.
func agentHarness(ctx context.Context, _ sandbox.Job, workDir, resultDir string) error {
	run, err := prepareRun(filepath.Dir(workDir), workDir)
	if err != nil {
		return err
	}
	return run.execute(ctx, resultDir)
}

type agentRun struct {
	spec    sandbox.JobSpec
	gateway gatewayAccess
	project string
	state   string
	home    string
}

// prepareRun moves the snapshot into place, reads the job, and records the
// baseline commit the agent's changes are measured against.
func prepareRun(scratch, snapshot string) (*agentRun, error) {
	jobDir := filepath.Join(scratch, "job")
	if err := os.Rename(filepath.Join(snapshot, sandbox.JobDir), jobDir); err != nil {
		return nil, errors.New("the snapshot carries no job")
	}
	data, err := os.ReadFile(filepath.Join(jobDir, "job.json"))
	if err != nil {
		return nil, err
	}
	spec, err := sandbox.DecodeJobSpec(data)
	if err != nil {
		return nil, err
	}
	gateway, err := gatewayFromEnvironment(spec.Provider)
	if err != nil {
		return nil, err
	}
	run := &agentRun{spec: spec, gateway: gateway, project: filepath.Join(scratch, "project"), state: filepath.Join(jobDir, "state"), home: filepath.Join(scratch, "home")}
	if err := os.Rename(snapshot, run.project); err != nil {
		return nil, err
	}
	for _, dir := range []string{run.state, run.home, filepath.Join(scratch, "tmp")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	// The runners pass HOME on from this process; TMPDIR is for the checks.
	for name, value := range map[string]string{"HOME": run.home, "TMPDIR": filepath.Join(scratch, "tmp"), "GIT_CONFIG_NOSYSTEM": "1"} {
		if err := os.Setenv(name, value); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(run.home, ".gitconfig"), []byte("[user]\n\tname = Factory agent\n\temail = agent@factory.invalid\n"), 0o600); err != nil {
		return nil, err
	}
	if spec.Mode == sandbox.ModeAgent {
		if err := baselineCommit(run.project, filepath.Join(scratch, "git")); err != nil {
			return nil, fmt.Errorf("record the baseline: %w", err)
		}
	}
	return run, nil
}

// baselineCommit commits the snapshot to a repository whose Git directory is
// outside the project, so the agent can use git status and git diff.
func baselineCommit(project, gitDir string) error {
	for _, args := range [][]string{
		{"init", "--quiet", "--separate-git-dir=" + gitDir, "--initial-branch=factory", project},
		{"-C", project, "add", "--all", "--force"},
		{"-C", project, "commit", "--quiet", "--no-verify", "--allow-empty", "--message=Factory snapshot"},
	} {
		cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "user.name=Factory", "-c", "user.email=factory@factory.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func (r *agentRun) execute(ctx context.Context, resultDir string) error {
	agent, err := r.agent()
	if err != nil {
		return err
	}
	out := resultWriter{dir: resultDir, token: r.gateway.token, project: r.project}
	if r.spec.Mode == sandbox.ModeValidate {
		status := sandbox.Status{Outcome: sandbox.OutcomeSucceeded}
		if err := agent.validate(ctx); err != nil {
			status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ValidationReason(err)}
		}
		return out.status(status)
	}
	base, err := manifest(r.project)
	if err != nil {
		return err
	}
	agentLog := &harness.BoundedCapture{Max: maxAgentLogBytes}
	task := harness.Task{WorkDir: r.project, StateDir: r.state, Prompt: r.spec.Prompt, ReplyLimit: r.spec.ReplyLimit, Resume: r.spec.Resume, Log: agentLog}
	reply, runErr := agent.runner.Run(ctx, task)
	if task.Resume && errors.Is(runErr, harness.ErrSessionUnavailable) {
		// As on a worker: the files remain, only the conversation is lost.
		task.Resume = false
		reply, runErr = agent.runner.Run(ctx, task)
	}
	if err := out.text("logs/agent.txt", agentLog.String()); err != nil {
		return err
	}
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "factory-sandbox-helper: agent: %v\n", runErr)
		return out.finish(sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonAgentFailed}, nil, r.state)
	}
	if err := out.text(sandbox.EvidenceReply, safeReply(reply.Text, r.gateway.token)); err != nil {
		return err
	}
	status := sandbox.Status{Outcome: sandbox.OutcomeSucceeded, ReplyTruncated: reply.Truncated && reply.Text != ""}
	checkLog := &harness.BoundedCapture{Max: maxCheckLogBytes}
	var results []sandbox.CheckResult
	var changes projectChanges
	// Advisory checks may leave build output behind; their effects are not
	// returned, so the changes are taken before they run. Configured checks
	// keep their effects, as on a worker.
	advisory := len(r.spec.Checks) > 0 && r.spec.Checks[0].Advisory
	if !advisory {
		results = runChecks(ctx, r.project, r.home, r.spec.Checks, checkLog)
	}
	changes, err = changesSince(ctx, r.project, base)
	if err != nil {
		return err
	}
	if advisory {
		results = runChecks(ctx, r.project, r.home, r.spec.Checks, checkLog)
	}
	if len(r.spec.Checks) > 0 {
		if err := out.json(sandbox.EvidenceChecks, results); err != nil {
			return err
		}
		if err := out.text("logs/checks.txt", checkLog.String()); err != nil {
			return err
		}
	}
	status.Skipped, status.SkippedCapped = capSkipped(changes.skipped)
	return out.finish(status, &changes, r.state)
}

// agentChoice is a runner for the job's agent and its connection check.
type agentChoice struct {
	runner   harness.Runner
	validate func(context.Context) error
}

// agent builds the job's runner, pointed at the model gateway. The runners
// are the ones a worker uses outside a sandbox; only their settings differ.
func (r *agentRun) agent() (agentChoice, error) {
	spec, gw := r.spec, r.gateway
	switch spec.Adapter {
	case "claude":
		// Claude Code keeps its sessions in its configuration folder, so it
		// lives in the state that returns to the worker.
		if err := os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.state, "claude-config")); err != nil {
			return agentChoice{}, err
		}
		runner := claude.Runner{Executable: "claude", Model: spec.Model, APIKey: gw.token}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	case "codex":
		runner := codex.Runner{Executable: "codex", Model: spec.Model, APIKey: gw.token, BaseURL: gw.baseURL, HTTPOnly: true}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	case "opencode":
		runner := opencode.Runner{Executable: "opencode", Provider: spec.Provider, Model: spec.Model, APIKey: gw.token, BaseURL: gw.openCodeURL()}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	case "pi":
		agentDir, err := writePiConfig(r.home, spec.Provider, gw)
		if err != nil {
			return agentChoice{}, err
		}
		if err := os.Setenv("PI_CODING_AGENT_DIR", agentDir); err != nil {
			return agentChoice{}, err
		}
		runner := pi.Runner{Executable: "pi", Provider: spec.Provider, Model: spec.Model}
		return agentChoice{runner, runner.Validate}, nil
	}
	return agentChoice{}, fmt.Errorf("agent %q cannot run in a sandbox", spec.Adapter)
}

// gatewayAccess is the job's route to the model gateway: the provider's base
// URL and the attempt-scoped token the sandbox backend passed in.
type gatewayAccess struct {
	provider string
	baseURL  string
	token    string
}

// gatewayFromEnvironment reads the gateway route for provider. The backend
// sets ANTHROPIC_BASE_URL to <gateway>/anthropic and OPENAI_BASE_URL to
// <gateway>/openai/v1, each with the token as the matching API key.
func gatewayFromEnvironment(provider string) (gatewayAccess, error) {
	names := map[string][2]string{"anthropic": {"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY"}, "openai": {"OPENAI_BASE_URL", "OPENAI_API_KEY"}}
	pair, ok := names[provider]
	if !ok {
		return gatewayAccess{}, fmt.Errorf("no model gateway route for provider %q", provider)
	}
	access := gatewayAccess{provider: provider, baseURL: os.Getenv(pair[0]), token: os.Getenv(pair[1])}
	if access.baseURL == "" || access.token == "" {
		return gatewayAccess{}, errors.New("the sandbox has no model gateway access")
	}
	return access, nil
}

// openCodeURL is the base URL OpenCode's provider SDK expects: the Anthropic
// SDK adds only /messages, so its base includes /v1.
func (g gatewayAccess) openCodeURL() string {
	if g.provider == "anthropic" {
		return strings.TrimSuffix(g.baseURL, "/") + "/v1"
	}
	return g.baseURL
}

// writePiConfig writes Pi's agent folder under home: models.json points the
// provider's built-in models at the gateway with the token, which Pi needs as
// a literal because the runner passes it no key variables. The folder is
// outside the state, so the token never returns to the worker.
func writePiConfig(home, provider string, gw gatewayAccess) (string, error) {
	dir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	models := map[string]any{"providers": map[string]any{provider: map[string]string{"baseUrl": gw.baseURL, "apiKey": gw.token}}}
	// The gateway refuses protocol upgrades, so Pi uses server-sent events.
	settings := map[string]any{"enableInstallTelemetry": false, "defaultProjectTrust": "never", "quietStartup": true, "transport": "sse"}
	for name, value := range map[string]any{"models.json": models, "settings.json": settings} {
		data, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// fileState is what the helper compares to find a changed file.
type fileState struct {
	sum  [sha256.Size]byte
	exec bool
}

// manifest records every regular file in the project before the agent runs.
// Changes are measured against it rather than against the Git repository,
// which the agent can rewrite.
func manifest(project string) (map[string]fileState, error) {
	files := map[string]fileState{}
	err := filepath.WalkDir(project, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Name() == ".git" && entry.IsDir() {
			return filepath.SkipDir
		}
		if err != nil || !entry.Type().IsRegular() || entry.Name() == ".git" {
			return err
		}
		rel, err := filepath.Rel(project, path)
		if err != nil {
			return err
		}
		state, err := readState(path)
		files[filepath.ToSlash(rel)] = state
		return err
	})
	return files, err
}

func readState(path string) (fileState, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fileState{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fileState{}, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fileState{}, err
	}
	var state fileState
	copy(state.sum[:], hash.Sum(nil))
	state.exec = info.Mode()&0o100 != 0
	return state, nil
}

type projectChanges struct {
	changed []string
	deleted []string
	skipped []sandbox.Skipped
}

// changesSince lists the project files that differ from base. It lists the
// project as a worker would: files Git sees, without ignored files.
func changesSince(ctx context.Context, project string, base map[string]fileState) (projectChanges, error) {
	files, skipped, err := sandbox.ProjectFiles(ctx, project)
	if errors.Is(err, sandbox.ErrReservedPath) {
		// The agent made the reserved folder; it is not returned.
		skipped = append(skipped, sandbox.Skipped{Path: sandbox.JobDir, Reason: sandbox.SkipUnsafeName})
		files, err = projectFilesExcept(ctx, project, sandbox.JobDir)
	}
	if err != nil {
		return projectChanges{}, err
	}
	changes := projectChanges{skipped: skipped}
	present := map[string]bool{}
	for _, file := range files {
		present[file.Name] = true
		state, err := readState(file.Path)
		if err != nil {
			return projectChanges{}, err
		}
		if previous, ok := base[file.Name]; !ok || previous != state {
			changes.changed = append(changes.changed, file.Name)
		}
	}
	for _, skip := range skipped {
		present[skip.Path] = true
	}
	for name := range base {
		if present[name] {
			continue
		}
		// A file still on disk that Git no longer lists is kept, not deleted.
		if _, err := os.Lstat(filepath.Join(project, filepath.FromSlash(name))); errors.Is(err, fs.ErrNotExist) {
			changes.deleted = append(changes.deleted, name)
		}
	}
	slices.Sort(changes.changed)
	slices.Sort(changes.deleted)
	return changes, nil
}

// projectFilesExcept lists the project files with the reserved folder moved
// aside, so an agent that made it still gets its other changes returned.
func projectFilesExcept(ctx context.Context, project, reserved string) ([]sandbox.SourceFile, error) {
	aside := filepath.Join(filepath.Dir(project), "reserved-by-agent")
	if err := os.Rename(filepath.Join(project, reserved), aside); err != nil {
		return nil, err
	}
	files, _, err := sandbox.ProjectFiles(ctx, project)
	return files, err
}

func capSkipped(skipped []sandbox.Skipped) ([]sandbox.Skipped, bool) {
	const max = 1000
	if len(skipped) > max {
		return skipped[:max], true
	}
	return skipped, false
}

// runChecks runs the plan in the project. The checks get no model gateway
// access: their environment has only PATH, HOME, and TMPDIR.
func runChecks(ctx context.Context, project, home string, checks []sandbox.CheckSpec, log io.Writer) []sandbox.CheckResult {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + os.Getenv("TMPDIR"), "PWD=" + project}
	results := make([]sandbox.CheckResult, len(checks))
	stopped := false
	for i, check := range checks {
		results[i] = sandbox.CheckResult{Name: check.Name, Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckNotRun}
		if stopped {
			continue
		}
		fmt.Fprintf(log, "== %s\n", check.Name)
		results[i] = runCheck(ctx, project, env, check, log)
		results[i].Name = check.Name
		if results[i].Outcome != sandbox.CheckPassed && !check.Advisory {
			stopped = true
		}
	}
	return results
}

func runCheck(ctx context.Context, project string, env []string, check sandbox.CheckSpec, log io.Writer) sandbox.CheckResult {
	program := check.Argv[0]
	if strings.Contains(program, "/") {
		if !filepath.IsAbs(program) {
			program = filepath.Join(project, program)
		}
		if _, err := os.Stat(program); err != nil {
			return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckMissingTool}
		}
	} else if found, err := exec.LookPath(program); err != nil {
		return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckMissingTool}
	} else {
		program = found
	}
	checkCtx, cancel := context.WithTimeout(ctx, time.Duration(check.TimeoutSeconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(checkCtx, program, check.Argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = project, env, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return sandbox.CheckResult{Outcome: sandbox.CheckPassed}
	case checkCtx.Err() != nil:
		return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckTimeout}
	case errors.As(err, &exit):
		return sandbox.CheckResult{Outcome: sandbox.CheckFailed}
	default:
		fmt.Fprintf(log, "could not start: %v\n", err)
		return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckCannotRun}
	}
}

// safeReply drops control characters other than line breaks and tabs, and the
// gateway token should the agent echo it.
func safeReply(text, token string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return -1
		}
		return r
	}, redact(text, token))
}

// resultWriter writes files into the result directory. It removes the
// gateway token from text it writes; it is attempt-scoped, but has no place
// in logs that outlive the attempt.
type resultWriter struct {
	dir     string
	token   string
	project string
}

func (w resultWriter) text(name, content string) error {
	return w.write(name, []byte(redact(content, w.token)), 0o600)
}

func redact(text, token string) string {
	if token == "" {
		return text
	}
	return strings.ReplaceAll(text, token, "[gateway token]")
}

func (w resultWriter) json(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return w.write(name, data, 0o600)
}

func (w resultWriter) write(name string, data []byte, perm os.FileMode) error {
	path := filepath.Join(w.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, perm)
}

func (w resultWriter) status(status sandbox.Status) error {
	status.Version = 1
	return w.json(sandbox.EvidenceStatus, status)
}

// finish adds the patch and the agent state that fit the result limits, then
// the status. A patch that does not fit fails the run as result_too_large; a
// state that does not fit is dropped and reported.
func (w resultWriter) finish(status sandbox.Status, changes *projectChanges, stateDir string) error {
	limits := sandbox.ResultLimits()
	budget := resultBudget{entries: limits.MaxEntries - resultReserveEntries, bytes: limits.MaxTotalBytes - resultReserve}
	used, err := w.used()
	if err != nil {
		return err
	}
	budget.entries -= used.entries
	budget.bytes -= used.bytes
	if changes != nil {
		var patch []sandbox.SourceFile
		for _, name := range changes.changed {
			patch = append(patch, sandbox.SourceFile{Name: sandbox.PatchFilesDir + "/" + name, Path: filepath.Join(w.project, filepath.FromSlash(name))})
		}
		if !budget.take(patch, limits) {
			// Only a successful run has a reply.
			status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonResultTooLarge, Skipped: status.Skipped, SkippedCapped: status.SkippedCapped}
			if err := os.Remove(filepath.Join(w.dir, filepath.FromSlash(sandbox.EvidenceReply))); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		} else {
			if err := w.copyAll(patch); err != nil {
				return err
			}
			if len(changes.deleted) > 0 {
				if err := w.write(sandbox.PatchDeleted, []byte(strings.Join(changes.deleted, "\n")+"\n"), 0o600); err != nil {
					return err
				}
			}
		}
	}
	state, err := stateFiles(stateDir)
	if err != nil {
		state, status.StateDropped = nil, true
	}
	if !budget.take(state, limits) {
		state, status.StateDropped = nil, true
	}
	if err := w.copyAll(state); err != nil {
		return err
	}
	return w.status(status)
}

// stateFiles lists the regular files in the agent's state to return. Links
// and other special files stay behind: agents make them afresh on each run,
// as Codex does for its helper commands in CODEX_HOME.
func stateFiles(dir string) ([]sandbox.SourceFile, error) {
	var files []sandbox.SourceFile
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files = append(files, sandbox.SourceFile{Name: string(sandbox.KindState) + "/" + filepath.ToSlash(rel), Path: path})
		return nil
	})
	return files, err
}

type resultBudget struct {
	entries int
	bytes   int64
}

// take reserves room for files and reports whether they all fit.
func (b *resultBudget) take(files []sandbox.SourceFile, limits sandbox.Limits) bool {
	var size int64
	for _, file := range files {
		info, err := os.Lstat(file.Path)
		if err != nil || info.Size() > limits.MaxFileBytes || len(file.Name) > limits.MaxPathBytes {
			return false
		}
		size += info.Size()
	}
	if len(files) > b.entries || size > b.bytes {
		return false
	}
	b.entries -= len(files)
	b.bytes -= size
	return true
}

func (w resultWriter) used() (resultBudget, error) {
	var used resultBudget
	err := filepath.WalkDir(w.dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		used.entries++
		used.bytes += info.Size()
		return err
	})
	return used, err
}

func (w resultWriter) copyAll(files []sandbox.SourceFile) error {
	for _, file := range files {
		state, err := os.Lstat(file.Path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file.Path)
		if err != nil {
			return err
		}
		perm := os.FileMode(0o600)
		if state.Mode()&0o100 != 0 {
			perm = 0o700
		}
		if err := w.write(file.Name, data, perm); err != nil {
			return err
		}
	}
	return nil
}
