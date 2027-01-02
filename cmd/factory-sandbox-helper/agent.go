package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/leehosanganson/factory/internal/checkoutput"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/claude"
	"github.com/leehosanganson/factory/internal/harness/codex"
	"github.com/leehosanganson/factory/internal/harness/gemini"
	"github.com/leehosanganson/factory/internal/harness/opencode"
	"github.com/leehosanganson/factory/internal/harness/pi"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	restworker "github.com/leehosanganson/factory/internal/worker"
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
//	job/      job.json, the agent's state and the project's notes, moved out of
//	          the project
//	git/      the baseline Git repository, kept outside the project tree
//	home/     HOME for the agent and the checks; tmp/ is TMPDIR and /tmp
//
// An agent that fails still produces a result with its changes, status and logs; only
// a fault in the sandbox itself returns an error.
//
// When ctx ends, the job was stopped: the agent, or the check that is running,
// is ended, and the result holds the changes and the state as they are, with
// ReasonStopped and any checks that ran.
//
// Its error goes to the helper's standard error, which the worker logs, so it
// carries no secret: errors from before the secrets are known name no value,
// and later ones have every secret removed.
func agentHarness(ctx context.Context, _ sandbox.Job, workDir, resultDir string) error {
	run, err := prepareRun(filepath.Dir(workDir), workDir)
	if err != nil {
		return err
	}
	return run.secrets.redactError(run.execute(ctx, resultDir))
}

type agentRun struct {
	spec    sandbox.JobSpec
	gateway gatewayAccess
	// login is the operator's login as NAME=value, empty without one.
	login   []string
	secrets secrets
	project string
	state   string
	home    string
}

// prepareRun moves the snapshot into place, reads the job, and records the
// baseline commit the agent's changes are measured against.
func prepareRun(scratch, snapshot string) (_ *agentRun, err error) {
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
	gateway, err := gatewayFromEnvironment(spec.Provider, spec.LoginEnv != nil)
	if err != nil {
		return nil, err
	}
	login, err := loginFromEnvironment(spec.LoginEnv)
	if err != nil {
		return nil, err
	}
	run := &agentRun{spec: spec, gateway: gateway, login: login, secrets: newSecrets(gateway.token, login), project: filepath.Join(scratch, "project"), state: filepath.Join(jobDir, "state"), home: filepath.Join(scratch, "home")}
	// From here an error can quote a path or Git's output.
	defer func() { err = run.secrets.redactError(err) }()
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
	if spec.Mode != sandbox.ModeValidate && !spec.TextOnly && !spec.Notebook {
		if err := baselineCommit(run.project, filepath.Join(scratch, "git"), jobDir, spec.Review); err != nil {
			return nil, fmt.Errorf("record the baseline: %w", err)
		}
	}
	return run, nil
}

// baselineCommit commits the snapshot to a repository whose Git directory is
// outside the project, so the agent can use git status and git diff. For an
// independent check it commits the project from before the build, so Git shows
// what the build changed, as it does without a sandbox.
func baselineCommit(project, gitDir, jobDir string, review bool) error {
	git := func(input io.Reader, args ...string) error {
		cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "user.name=Factory", "-c", "user.email=factory@factory.invalid"}, args...)...)
		cmd.Stdin = input
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := git(nil, "init", "--quiet", "--separate-git-dir="+gitDir, "--initial-branch=factory", project); err != nil {
		return err
	}
	if err := git(nil, "-C", project, "add", "--all", "--force"); err != nil {
		return err
	}
	if review {
		before, changed := filepath.Join(jobDir, path.Base(sandbox.JobBeforeDir)), filepath.Join(jobDir, path.Base(sandbox.JobChangedFile))
		names, err := os.Open(changed)
		if err != nil {
			return err
		}
		defer names.Close()
		if err := git(names, "-C", project, "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return err
		}
		if _, err := os.Stat(before); err == nil {
			if err := git(nil, "--git-dir="+gitDir, "--work-tree="+before, "-C", before, "add", "--force", "--ignore-removal", "--", "."); err != nil {
				return err
			}
		}
		if err := errors.Join(os.RemoveAll(before), os.Remove(changed)); err != nil {
			return err
		}
	}
	return git(nil, "-C", project, "commit", "--quiet", "--no-verify", "--allow-empty", "--message=Factory snapshot")
}

func (r *agentRun) execute(ctx context.Context, resultDir string) error {
	var agent agentChoice
	var err error
	if r.spec.Mode != sandbox.ModeChecks {
		agent, err = r.agent()
		if err != nil {
			return err
		}
	}
	if err := becomeSubreaper(); err != nil {
		return err
	}
	out := newResult(r.secrets)
	if r.spec.Mode == sandbox.ModeValidate {
		out.status = sandbox.Status{Outcome: sandbox.OutcomeSucceeded}
		if err := agent.validate(ctx); err != nil {
			out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ValidationReason(err)}
		}
		if err := stopStrays(); err != nil {
			return err
		}
		return out.write(resultDir)
	}
	var checkStart string
	if r.spec.SkipUnchanged {
		checkStart = restworker.CleanProjectCommit(ctx, r.project, "HEAD")
	}
	var base map[string]fileState
	notebook, unchanged := sandbox.Notebook{}, map[string]string{}
	if r.spec.Notebook {
		pages := filepath.Join(r.project, "pages")
		if err := os.MkdirAll(pages, 0700); err != nil {
			return err
		}
		files, err := sandbox.TreeFiles(r.project)
		if err != nil {
			return err
		}
		for _, file := range append(files, sandbox.SourceFile{Name: "pages", Path: pages}) {
			f, err := os.Open(file.Path)
			if err != nil {
				return err
			}
			// Pictures can be larger together than a result may be, so an unchanged one goes back as its checksum.
			if file.Name != "pages" && !strings.HasSuffix(file.Name, ".md") {
				hash := sha256.New()
				_, err := io.Copy(hash, f)
				f.Close()
				if err != nil {
					return err
				}
				unchanged[file.Name] = fmt.Sprintf("%x", hash.Sum(nil))
				continue
			}
			defer f.Close()
			notebook[file.Name] = f
		}
	} else if !r.spec.TextOnly && !r.spec.Review {
		base, err = manifest(r.project)
		if err != nil {
			return err
		}
	}
	agentLog := &harness.BoundedCapture{Max: maxAgentLogBytes}
	task := harness.Task{Usage: &harness.UsageLog{}, WorkDir: r.project, StateDir: r.state, Prompt: r.spec.Prompt, ReplyLimit: r.spec.ReplyLimit, TextOnly: r.spec.TextOnly, Resume: r.spec.Resume, Log: agentLog}
	notes := filepath.Join(filepath.Dir(r.state), path.Base(sandbox.JobNotesDir))
	if _, err := os.Stat(notes); err == nil {
		task.NotesDir = notes
	}
	if !task.TextOnly {
		// The Worker says in the prompt whether the agent may use it. The empty folders do not travel.
		for _, kind := range append(handInKinds, "evidence", "files") {
			if err := os.MkdirAll(filepath.Join(r.state, sandbox.HandInDir, kind), 0o700); err != nil {
				return err
			}
		}
		task.HandInDir = filepath.Join(r.state, sandbox.HandInDir)
	}
	// A runner names a new session before its agent starts, so a job stopped by
	// now must not reach it: the next job would resume a session that never was.
	reply, runErr := harness.Reply{}, ctx.Err()
	if runErr == nil && r.spec.Mode != sandbox.ModeChecks {
		reply, runErr = harness.RunCounted(ctx, agent.runner, task)
	}
	if task.Resume && errors.Is(runErr, harness.ErrSessionUnavailable) {
		// As on a worker: the files remain, only the conversation is lost.
		task.Resume = false
		task.Prompt += r.spec.FreshHistory
		reply, runErr = harness.RunCounted(ctx, agent.runner, task)
	}
	if err := stopStrays(); err != nil {
		return err
	}
	// The notes are for the agent and not for the checks.
	if task.NotesDir != "" && !r.spec.Notebook {
		removeNotes(notes)
	}
	if r.spec.Notebook && runErr == nil {
		report, err := notebook.Collect(r.project)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(r.project)
		if err != nil {
			return err
		}
		defer root.Close()
		// Notes go first, so that pictures can never take their room.
		order := func(e sandbox.NoteEntry) int {
			if strings.HasSuffix(e.Path, ".md") {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(report.Entries, func(a, b sandbox.NoteEntry) int { return order(a) - order(b) })
		if !out.budget.take([]resultFile{{data: make([]byte, sandbox.MaxNoteReportBytes)}}, sandbox.ResultLimits()) {
			return sandbox.ErrUnsafe
		}
		var files []resultFile
		for i, e := range report.Entries {
			if out.holdsSecret([]byte(e.Path)) {
				return sandbox.ErrUnsafe
			}
			if !e.Regular() {
				continue
			}
			file, ok, err := readRegular(root, e.Path, e.Size)
			if err != nil || !ok {
				return sandbox.ErrUnsafe
			}
			if sum := fmt.Sprintf("%x", sha256.Sum256(file.data)); unchanged[e.Path] == sum {
				report.Entries[i].SHA256 = sum
				continue
			}
			if out.holdsSecret(file.data) {
				return sandbox.ErrUnsafe
			}
			if !out.budget.take([]resultFile{file}, sandbox.ResultLimits()) {
				report.Entries[i].Kind = "no room"
				continue
			}
			file.name = fmt.Sprintf("notebook/%d", i)
			files = append(files, file)
		}
		data, err := json.Marshal(report)
		if err != nil {
			return err
		}
		index := resultFile{name: "notebook/report.json", data: data}
		if len(data) > sandbox.MaxNoteReportBytes || out.holdsSecret(data) {
			return sandbox.ErrUnsafe
		}
		out.files = append(append(out.files, files...), index)
	}
	if task.TextOnly || r.spec.Notebook {
		out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: agentFailureReason(runErr)}
		if runErr == nil {
			out.text(sandbox.EvidenceReply, safeReply(reply.Text, r.secrets))
			out.status = sandbox.Status{Outcome: sandbox.OutcomeSucceeded, ReplyTruncated: reply.Truncated && reply.Text != ""}
			out.addReport(r.state)
		}
		return out.write(resultDir)
	}
	out.text("logs/agent.txt", agentLog.String())
	if runErr != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "factory-sandbox-helper: agent: %s\n", r.secrets.redact(runErr.Error()))

	}
	if r.spec.Review {
		// What the agent did to its copy goes with the container, also when it is too large to return.
		switch {
		case ctx.Err() != nil:
			out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonStopped}
		case runErr != nil:
			out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: agentFailureReason(runErr)}
		default:
			out.text(sandbox.EvidenceReply, safeReply(reply.Text, r.secrets))
			out.status = sandbox.Status{Outcome: sandbox.OutcomeSucceeded, ReplyTruncated: reply.Truncated && reply.Text != ""}
			out.addReport(r.state)
		}
		out.status.Usage = task.Usage.Report()
		return out.write(resultDir)
	}
	var requestText []byte
	if r.spec.PullRequest {
		requestText = readPullRequest(r.state)
	}
	var proof []resultFile
	if runErr == nil && !task.TextOnly && !r.spec.NoProof {
		if root, err := os.OpenRoot(r.state); err == nil {
			for _, file := range sandbox.ProofReport(ctx, root, sandbox.HandInDir, string(requestText)+"\n"+reply.Text) {
				if file.Reason == "invalid file name" || out.holdsSecret([]byte(file.Name)) || out.holdsSecret(file.Data) {
					continue
				}
				name := "evidence/" + file.Name
				if file.Reason != "" {
					name = sandbox.HandInLinks + "/" + name
					file.Data = []byte(file.Reason)
				}
				proof = append(proof, resultFile{name: string(sandbox.KindState) + "/" + sandbox.HandInDir + "/" + name, data: file.Data})
			}
			root.Close()
		}
	}
	checkLog := &harness.BoundedCapture{Max: maxCheckLogBytes}
	var results []sandbox.CheckResult
	// Configured checks keep their effects, as on a worker, so they run before
	// the changes are taken. Advisory checks may leave build output behind;
	// their effects are not returned, so they run after the changes are read.
	advisory := len(r.spec.Checks) > 0 && r.spec.Checks[0].Advisory
	if runErr == nil && len(r.spec.Checks) > 0 && !advisory && ctx.Err() == nil {
		before, err := changesSince(ctx, r.project, base)
		if err != nil {
			return err
		}
		results = runChecks(ctx, r.project, r.home, before, r.spec, checkLog, r.secrets.redact)
		if err := stopStrays(); err != nil {
			return err
		}
	}
	// A stop ends the agent and the checks, not the collecting of the result.
	changes, err := changesSince(context.WithoutCancel(ctx), r.project, base)
	if err != nil {
		return err
	}
	handIn := !r.spec.PullRequest || r.spec.HandIn
	// Leave room for refusal markers even if the patch fills the result.
	if handIn {
		out.budget.entries -= maxHandInEntries
	}
	failure, err := out.addPatch(r.project, changes)
	if handIn {
		out.budget.entries += maxHandInEntries
	}
	if err != nil {
		return err
	}
	// A patch does not capture local commits or staged edits.
	skip := runErr == nil && checkStart != "" && len(changes.changed) == 0 && len(changes.deleted) == 0 && len(changes.skipped) == 0 &&
		restworker.CleanProjectCommit(ctx, r.project, checkStart) != ""
	if runErr == nil && advisory && !skip && ctx.Err() == nil {
		results = runChecks(ctx, r.project, r.home, changes, r.spec, checkLog, r.secrets.redact)
		if err := stopStrays(); err != nil {
			return err
		}
	}
	stopped := ctx.Err() != nil
	// A stopped run says what its checks printed too, if any of them began. The
	// one that was running did not complete.
	if !skip && len(r.spec.Checks) > 0 && ((runErr == nil && !stopped) || results != nil) {
		if err := out.json(sandbox.EvidenceChecks, results); err != nil {
			return err
		}
		outputs := make([]sandbox.CheckOutput, len(results))
		for i, result := range results {
			outputs[i] = result.CheckOutput
		}
		if err := out.json(sandbox.EvidenceCheckOutput, outputs); err != nil {
			return err
		}
		out.text("logs/checks.txt", checkLog.String())
	}
	if runErr != nil && !stopped && failure == "" {
		out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: agentFailureReason(runErr)}
		out.status.Skipped, out.status.SkippedCapped = capSkipped(changes.skipped)
	} else if stopped && failure == "" {
		out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonStopped}
		out.status.Skipped, out.status.SkippedCapped = capSkipped(changes.skipped)
	} else if failure != "" {
		// Only a successful run has a reply, and a run whose changes carried
		// a secret lists no project paths either.
		out.status = sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: failure}
		if failure == sandbox.ReasonResultTooLarge {
			out.status.Skipped, out.status.SkippedCapped = capSkipped(changes.skipped)
		}
	} else {
		out.text(sandbox.EvidenceReply, safeReply(reply.Text, r.secrets))
		out.status = sandbox.Status{Outcome: sandbox.OutcomeSucceeded, ReplyTruncated: reply.Truncated && reply.Text != "", ProjectUnchanged: skip}
		out.status.Skipped, out.status.SkippedCapped = capSkipped(changes.skipped)
	}
	out.status.Usage = task.Usage.Report()
	out.addState(r.state, handIn)
	// Optional publication text must never displace the agent's state.
	if len(requestText) > 0 && !out.status.StateDropped {
		file := resultFile{name: string(sandbox.KindState) + "/" + sandbox.HandInDir + "/" + sandbox.PullRequestFile, data: []byte(r.secrets.redact(string(requestText)))}
		if out.budget.take([]resultFile{file}, sandbox.ResultLimits()) {
			out.files = append(out.files, file)
		}
	}
	if !out.status.StateDropped {
		for _, file := range proof {
			if !out.budget.take([]resultFile{file}, sandbox.ResultLimits()) {
				if strings.Contains(file.name, "/"+sandbox.HandInLinks+"/") {
					continue
				}
				file.name = strings.Replace(file.name, "/evidence/", "/"+sandbox.HandInLinks+"/evidence/", 1)
				file.data = []byte("too large for the sandbox result")
				if !out.budget.take([]resultFile{file}, sandbox.ResultLimits()) {
					continue
				}
			}
			out.files = append(out.files, file)
		}
	}
	if handIn {
		out.returnFiles(r.state)
	}
	return out.write(resultDir)
}

// agentChoice is a runner for the job's agent and its connection check.
type agentChoice struct {
	runner   harness.Runner
	validate func(context.Context) error
}

func agentFailureReason(err error) sandbox.Reason {
	if sandbox.ValidationReason(err) == harness.ReasonQuotaExhausted {
		return harness.ReasonQuotaExhausted
	}
	return sandbox.ReasonAgentFailed
}

// removeNotes removes the notes. The agent, which has ended, may have locked, moved or replaced the folders. That must
// not cost the finished work, and a link in the place of the job folder must not lead the removal into the project.
func removeNotes(dir string) {
	if parent, err := os.Lstat(filepath.Dir(dir)); err != nil || !parent.IsDir() {
		return
	}
	_ = os.Chmod(filepath.Dir(dir), 0o700)
	_ = filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			_ = os.Chmod(name, 0o700)
		}
		return nil
	})
	if os.RemoveAll(dir) != nil {
		fmt.Fprintln(os.Stderr, "factory-sandbox-helper: the project's notes could not be removed")
	}
}

// agent builds the job's runner, pointed at the model gateway. The runners
// are the ones a worker uses outside a sandbox; only their settings differ.
// With an operator login, each runner gets the gateway only as its proxy and
// the login as it is, and calls the provider's own API through the tunnel.
func (r *agentRun) agent() (agentChoice, error) {
	if r.login != nil {
		return r.loginAgent()
	}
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
		agentDir, err := writePiConfig(r.home, spec.Provider, map[string]string{"baseUrl": gw.baseURL, "apiKey": gw.token})
		if err != nil {
			return agentChoice{}, err
		}
		if err := os.Setenv("PI_CODING_AGENT_DIR", agentDir); err != nil {
			return agentChoice{}, err
		}
		runner := pi.Runner{Executable: "pi", Provider: spec.Provider, Model: spec.Model}
		return agentChoice{runner, runner.Validate}, nil
	case "gemini":
		// Gemini keeps its session history in a home folder inside the state.
		runner := gemini.Runner{Executable: "gemini", Model: spec.Model, APIKey: gw.token, BaseURL: gw.baseURL, SystemSettings: geminiSystemSettings}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	}
	return agentChoice{}, fmt.Errorf("agent %q cannot run in a sandbox", spec.Adapter)
}

// loginAgent builds the job's runner for an operator login. Its environment
// adds only HTTPS_PROXY and the login to what the runner passes anyway, and
// Codex's calls to hosts other than the model API are off.
func (r *agentRun) loginAgent() (agentChoice, error) {
	spec := r.spec
	extra := append([]string{"HTTPS_PROXY=" + r.gateway.proxy}, r.login...)
	switch spec.Adapter {
	case "claude":
		if err := os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.state, "claude-config")); err != nil {
			return agentChoice{}, err
		}
		runner := claude.Runner{Executable: "claude", Model: spec.Model, ExtraEnv: extra}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	case "codex":
		runner := codex.Runner{Executable: "codex", Model: spec.Model, ExtraEnv: extra, DisableRemoteFeatures: true}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	case "opencode":
		runner := opencode.Runner{Executable: "opencode", Provider: spec.Provider, Model: spec.Model, ExtraEnv: extra}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	case "pi":
		// Pi reads the provider's key from models.json, as a literal, and
		// calls the provider's own API since there is no baseUrl.
		provider := map[string]string{}
		if key := os.Getenv(gatewayRoutes[spec.Provider][1]); key != "" {
			provider["apiKey"] = key
		}
		agentDir, err := writePiConfig(r.home, spec.Provider, provider)
		if err != nil {
			return agentChoice{}, err
		}
		if err := os.Setenv("PI_CODING_AGENT_DIR", agentDir); err != nil {
			return agentChoice{}, err
		}
		runner := pi.Runner{Executable: "pi", Provider: spec.Provider, Model: spec.Model, ExtraEnv: extra}
		return agentChoice{runner, runner.Validate}, nil
	case "gemini":
		// Gemini reads its key from GEMINI_API_KEY, the login, and calls
		// Google's own API.
		runner := gemini.Runner{Executable: "gemini", Model: spec.Model, ExtraEnv: extra, SystemSettings: geminiSystemSettings}
		return agentChoice{runner, func(ctx context.Context) error { return runner.Validate(ctx, spec.Provider) }}, nil
	}
	return agentChoice{}, fmt.Errorf("agent %q cannot run in a sandbox", spec.Adapter)
}

// gatewayAccess is the job's route to the model gateway: the provider's base
// URL and the attempt-scoped token the sandbox backend passed in, or, with an
// operator login, the gateway as an HTTPS proxy with the token as password.
type gatewayAccess struct {
	provider string
	baseURL  string
	proxy    string
	token    string
}

// geminiSystemSettings is the root-owned Gemini CLI system settings file the
// sandbox image ships, as the worker image does.
var geminiSystemSettings = gemini.SystemSettingsPath

// gatewayRoutes are the base URL and key variables the backend sets for each
// provider without an operator login.
var gatewayRoutes = map[string][2]string{
	"anthropic": {"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY"},
	"openai":    {"OPENAI_BASE_URL", "OPENAI_API_KEY"},
	"google":    {"GOOGLE_GEMINI_BASE_URL", "GEMINI_API_KEY"},
}

// gatewayFromEnvironment reads the gateway route for provider. The backend
// sets ANTHROPIC_BASE_URL to <gateway>/anthropic, OPENAI_BASE_URL to
// <gateway>/openai/v1 and GOOGLE_GEMINI_BASE_URL to <gateway>/google, each
// with the token as the matching API key. With an
// operator login it sets only HTTPS_PROXY, http://factory:<token>@<gateway>.
func gatewayFromEnvironment(provider string, login bool) (gatewayAccess, error) {
	pair, ok := gatewayRoutes[provider]
	if !ok {
		return gatewayAccess{}, fmt.Errorf("no model gateway route for provider %q", provider)
	}
	if login {
		proxy := os.Getenv("HTTPS_PROXY")
		u, err := url.Parse(proxy)
		if err != nil || proxy == "" || u.User == nil {
			return gatewayAccess{}, errors.New("the sandbox has no model gateway proxy")
		}
		token, ok := u.User.Password()
		if !ok || token == "" {
			return gatewayAccess{}, errors.New("the sandbox has no model gateway proxy")
		}
		return gatewayAccess{provider: provider, proxy: proxy, token: token}, nil
	}
	access := gatewayAccess{provider: provider, baseURL: os.Getenv(pair[0]), token: os.Getenv(pair[1])}
	if access.baseURL == "" || access.token == "" {
		return gatewayAccess{}, errors.New("the sandbox has no model gateway access")
	}
	return access, nil
}

// loginFromEnvironment reads the operator's login variables, which the
// backend copied by name from the worker's environment, as NAME=value.
func loginFromEnvironment(names []string) ([]string, error) {
	var login []string
	for _, name := range names {
		value := os.Getenv(name)
		if err := sandbox.CheckLoginValue(name, value); err != nil {
			return nil, fmt.Errorf("%w in the sandbox", err)
		}
		login = append(login, name+"="+value)
	}
	return login, nil
}

// openCodeURL is the base URL OpenCode's provider SDK expects: the Anthropic
// SDK adds only /messages, so its base includes /v1.
func (g gatewayAccess) openCodeURL() string {
	if g.provider == "anthropic" {
		return strings.TrimSuffix(g.baseURL, "/") + "/v1"
	}
	return g.baseURL
}

// writePiConfig writes Pi's agent folder under home: models.json overrides
// the provider's built-in models with settings, such as the gateway and the
// token, which Pi needs as a literal because the runner passes it no key
// variables. The folder is outside the state, so no key in it ever returns
// to the worker.
func writePiConfig(home, provider string, override map[string]string) (string, error) {
	dir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	providers := map[string]any{}
	if len(override) > 0 {
		providers[provider] = override
	}
	models := map[string]any{"providers": providers}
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

// capSkipped keeps the skipped paths that fit the status: at most 1,000 of
// them, none longer than a result path, and 256 KiB of paths in all.
func capSkipped(skipped []sandbox.Skipped) ([]sandbox.Skipped, bool) {
	const maxPaths, maxBytes = 1000, 256 << 10
	var kept []sandbox.Skipped
	size := 0
	for _, skip := range skipped {
		if len(kept) == maxPaths || size+len(skip.Path) > maxBytes {
			return kept, true
		}
		if len(skip.Path) > sandbox.ResultLimits().MaxPathBytes {
			continue
		}
		kept = append(kept, skip)
		size += len(skip.Path)
	}
	return kept, len(kept) < len(skipped)
}

// runChecks runs the plan in the project. The checks get no model gateway
// access. They get the same NUL-separated paths as host checks.
func runChecks(ctx context.Context, project, home string, changes projectChanges, spec sandbox.JobSpec, log io.Writer, redact func(string) string) []sandbox.CheckResult {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + os.Getenv("TMPDIR"), "PWD=" + project}
	checks, paths := spec.Checks, spec.MergePaths
	var readErr error
	if spec.Mode == sandbox.ModeChecks {
		if paths == nil {
			readErr = errors.New("merge paths unavailable")
		}
	} else {
		paths = nil
		for _, name := range slices.Concat(changes.changed, changes.deleted) {
			paths = append(paths, name...)
			paths = append(paths, 0)
		}
	}
	results := make([]sandbox.CheckResult, len(checks))
	// Only check processes use this child context. A check timeout must not
	// turn a successful agent reply into a stopped run.
	checkCtx := ctx
	if deadline, err := time.Parse(time.RFC3339Nano, os.Getenv("FACTORY_CHECK_DEADLINE")); err == nil {
		var cancel context.CancelFunc
		checkCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)*40/100)
		defer cancel()
	}
	stopped := false
	for i, check := range checks {
		results[i] = sandbox.CheckResult{Name: check.Name, Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckNotRun}
		if ctx.Err() != nil {
			results[i].Reason = sandbox.CheckInterrupted
			continue
		}
		if stopped {
			continue
		}
		if checkCtx.Err() != nil {
			results[i].Reason = sandbox.CheckBudget
			continue
		}
		fmt.Fprintf(log, "== %s\n", check.Name)
		var printed checkoutput.Recorder
		checkEnv, marker, cleanup := checkoutput.Environment(env, filepath.Dir(project), paths, readErr)
		results[i] = runCheck(checkCtx, project, checkEnv, marker, check, io.MultiWriter(log, &printed), &printed)
		cleanup()
		if results[i].Reason == sandbox.CheckTimeout && checkCtx.Err() != nil {
			if ctx.Err() != nil {
				results[i].Reason = sandbox.CheckInterrupted
			} else {
				results[i].Reason = sandbox.CheckBudget
			}
		}
		results[i].Name = check.Name
		kept := restjobs.VerificationCheck{Outcome: string(results[i].Outcome)}
		printed.Record(&kept, redact)
		results[i].CheckOutput = sandbox.CheckOutput{Output: kept.Output, OutputTruncated: kept.OutputTruncated, DurationMS: kept.DurationMS}
		if results[i].Outcome != sandbox.CheckPassed && results[i].Reason != sandbox.CheckNotRun && !check.Advisory {
			stopped = true
		}
	}
	return results
}

func runCheck(ctx context.Context, project string, env []string, marker string, check sandbox.CheckSpec, log io.Writer, printed *checkoutput.Recorder) sandbox.CheckResult {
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
	printed.Start()
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case checkCtx.Err() != nil:
		// A check may end just after its time ran out; that is not a result.
		return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckTimeout}
	case err == nil && checkoutput.Skipped(cmd.ProcessState.ExitCode(), marker):
		return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckNotRun}
	case err == nil:
		return sandbox.CheckResult{Outcome: sandbox.CheckPassed}
	case errors.As(err, &exit):
		return sandbox.CheckResult{Outcome: sandbox.CheckFailed}
	default:
		fmt.Fprintf(log, "could not start: %v\n", err)
		return sandbox.CheckResult{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckCannotRun}
	}
}

// safeReply drops control characters other than line breaks and tabs, and
// any secret should the agent echo it.
func safeReply(text string, s secrets) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return -1
		}
		return r
	}, s.redact(text))
}

// secrets are the values the helper never returns: the gateway token, which
// is attempt-scoped but has no place in logs that outlive the attempt, and
// the values of an operator login. The longest come first, so a value that
// holds another is removed whole.
type secrets []secret

type secret struct{ value, label string }

func newSecrets(token string, login []string) secrets {
	var s secrets
	if token != "" {
		s = append(s, secret{token, "[gateway token]"})
	}
	for _, entry := range login {
		if _, value, _ := strings.Cut(entry, "="); value != "" {
			s = append(s, secret{value, "[operator login]"})
		}
	}
	slices.SortStableFunc(s, func(a, b secret) int { return len(b.value) - len(a.value) })
	return s
}

// redact replaces each secret in text with its label.
func (s secrets) redact(text string) string {
	for _, secret := range s {
		text = strings.ReplaceAll(text, secret.value, secret.label)
	}
	return text
}

// redactError returns err with every secret removed from its message. An
// error that holds none is returned as it is.
func (s secrets) redactError(err error) error {
	if err == nil || !s.in([]byte(err.Error())) {
		return err
	}
	return errors.New(s.redact(err.Error()))
}

// in reports whether data holds any secret.
func (s secrets) in(data []byte) bool {
	return slices.ContainsFunc(s, func(secret secret) bool { return bytes.Contains(data, []byte(secret.value)) })
}

// result is the run's output. It is held in memory and written to the result
// directory only at the end, once nothing else runs in the sandbox: every
// process there runs as the same user, so anything still running could write
// into the result directory itself.
type result struct {
	secrets secrets
	files   []resultFile
	budget  resultBudget
	status  sandbox.Status
}

type resultFile struct {
	name string
	data []byte
	exec bool
}

// resultBudget is what is left of the result limits for the patch and the
// state, after a reserve for the evidence and logs.
type resultBudget struct {
	entries int
	bytes   int64
}

func newResult(secrets secrets) *result {
	limits := sandbox.ResultLimits()
	return &result{secrets: secrets, budget: resultBudget{entries: limits.MaxEntries - resultReserveEntries, bytes: limits.MaxTotalBytes - resultReserve}}
}

func (r *result) text(name, content string) {
	r.files = append(r.files, resultFile{name: name, data: []byte(r.secrets.redact(content))})
}

func (r *result) json(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	r.files = append(r.files, resultFile{name: name, data: data})
	return nil
}

func (r *result) holdsSecret(data []byte) bool {
	return r.secrets.in(data)
}

// addPatch reads the changed files into the result with the list of deleted
// ones. It returns a failure reason, and adds nothing, when the patch does
// not fit the result limits or carries a secret anywhere: in a file,
// a file name, or a skipped path. It returns an error when a listed file can
// no longer be read as a regular file in the project.
func (r *result) addPatch(project string, changes projectChanges) (sandbox.Reason, error) {
	for _, skip := range changes.skipped {
		if r.holdsSecret([]byte(skip.Path)) {
			return sandbox.ReasonTokenInChanges, nil
		}
	}
	limits := sandbox.ResultLimits()
	budget := r.budget
	var patch []resultFile
	if len(changes.deleted) > 0 {
		patch = append(patch, resultFile{name: sandbox.PatchDeleted, data: []byte(strings.Join(changes.deleted, "\n") + "\n")})
	}
	if len(changes.changed)+len(patch) > budget.entries {
		return sandbox.ReasonResultTooLarge, nil
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, name := range changes.changed {
		if r.holdsSecret([]byte(name)) {
			return sandbox.ReasonTokenInChanges, nil
		}
		file, ok, err := readRegular(root, name, limits.MaxFileBytes)
		if err != nil {
			return "", fmt.Errorf("read changed file: %w", err)
		}
		if !ok {
			return sandbox.ReasonResultTooLarge, nil
		}
		if r.holdsSecret(file.data) {
			return sandbox.ReasonTokenInChanges, nil
		}
		file.name = sandbox.PatchFilesDir + "/" + name
		patch = append(patch, file)
	}
	if !budget.take(patch, limits) {
		return sandbox.ReasonResultTooLarge, nil
	}
	r.budget = budget
	r.files = append(r.files, patch...)
	return "", nil
}

// addState adds the agent's state for the next job on the thread. A state
// file that carries a secret is withheld; the rest of the state is
// dropped when any of it cannot be read or it does not fit.
func (r *result) addState(dir string, handIn bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		r.status.StateDropped = true
		return
	}
	defer root.Close()
	limits := sandbox.ResultLimits()
	// The hand-in belongs to this run, even when the next run cannot resume.
	if handIn {
		for _, file := range r.handIn(root) {
			if int64(len(file.data)) > r.budget.bytes {
				// An empty file keeps its name and gets a refusal from the Worker.
				file.data = nil
			}
			if r.budget.take([]resultFile{file}, limits) {
				r.files = append(r.files, file)
			}
		}
	}
	names, err := stateFiles(dir)
	if err != nil {
		r.status.StateDropped = true
		return
	}
	var state []resultFile
	withheld := 0
	for _, name := range names {
		file, ok, err := readRegular(root, name, limits.MaxFileBytes)
		if err != nil || !ok {
			r.status.StateDropped = true
			return
		}
		if r.holdsSecret([]byte(name)) || r.holdsSecret(file.data) {
			withheld++
			continue
		}
		file.name = string(sandbox.KindState) + "/" + name
		state = append(state, file)
	}
	if !r.budget.take(state, limits) {
		r.status.StateDropped = true
		return
	}
	r.status.StateWithheld = withheld
	r.files = append(r.files, state...)
}

func readPullRequest(dir string) []byte {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	if info, err := root.Lstat(sandbox.HandInDir); err != nil || !info.IsDir() {
		return nil
	}
	_ = root.Chmod(sandbox.HandInDir, 0700)
	data, _ := readHandInFile(root, sandbox.HandInDir+"/"+sandbox.PullRequestFile)
	if len(data) > restjobs.MaxHandInBytes {
		return nil
	}
	return data
}

var handInKinds = []string{"notes", "tickets"}

// maxHandInEntries is far more than the Worker names, and keeps a folder full of files from costing the state.
const maxHandInEntries = 200

// handIn reads the report, tasks, notes and tickets that the agent left. They are for people and not for its next run, so a secret
// in one is taken out instead of withholding the file. Nothing else leaves the folder but names, for the person to see
// what was refused: a link, also a hard one, is an empty file under HandInLinks, a folder or special file in notes or
// tickets is a folder, and what is outside them is an empty file.
func (r *result) handIn(root *os.Root) []resultFile {
	var files []resultFile
	used := map[string]bool{}
	add := func(name string, data []byte) {
		name = strings.Map(func(c rune) rune {
			if c < 0x20 || c == 0x7f || c == '\\' {
				return ' '
			}
			return c
		}, strings.ToValidUTF8(r.secrets.redact(name), " ")) // A bundle holds no other names.
		if used[name] {
			name = path.Join(path.Dir(name), fmt.Sprintf("%d %s", len(files), path.Base(name)))
		}
		used[name] = true
		files = append(files, resultFile{name: string(sandbox.KindState) + "/" + sandbox.HandInDir + "/" + name, data: []byte(r.secrets.redact(string(data)))})
	}
	list := func(dir string) []fs.DirEntry {
		if info, err := root.Lstat(dir); err != nil || !info.IsDir() {
			return nil
		}
		_ = root.Chmod(dir, 0o700)
		entries, _ := fs.ReadDir(root.FS(), dir)
		return entries[:min(len(entries), maxHandInEntries)]
	}
	for _, entry := range list(sandbox.HandInDir) {
		if entry.Name() == sandbox.HandInReport {
			files = append(files, r.report(root)...)
			continue
		}
		if entry.Name() == "tasks.md" {
			data, link := readHandInFile(root, sandbox.HandInDir+"/tasks.md")
			if link {
				add(sandbox.HandInLinks+"/tasks.md", nil)
			} else {
				add("tasks.md", data)
			}
			continue
		}
		if entry.Name() != "evidence" && entry.Name() != "files" && entry.Name() != sandbox.PullRequestFile && entry.Name() != sandbox.HandInLinks && !(entry.IsDir() && slices.Contains(handInKinds, entry.Name())) {
			add(entry.Name(), nil)
		}
	}
	for _, kind := range handInKinds {
		for _, entry := range list(sandbox.HandInDir + "/" + kind) {
			name := kind + "/" + entry.Name()
			switch data, link := readHandInFile(root, sandbox.HandInDir+"/"+name); {
			case link:
				add(sandbox.HandInLinks+"/"+name, nil)
			case data == nil:
				add(name+" (folder)/refused", nil)
			default:
				add(name, data)
			}
		}
	}
	return files
}

// report is the agent's report on its turn, cleaned field by field, because an escape in its JSON can hide a secret.
// One that is not in its exact form does not leave the sandbox.
func (r *result) report(root *os.Root) []resultFile {
	data, link := readHandInFile(root, sandbox.HandInDir+"/"+sandbox.HandInReport)
	report := restjobs.ParseAgentReport(data, r.secrets.redact)
	if link || report == nil {
		return nil
	}
	data, err := json.Marshal(report)
	if err != nil || r.holdsSecret(data) {
		return nil
	}
	return []resultFile{{name: string(sandbox.KindState) + "/" + sandbox.HandInDir + "/" + sandbox.HandInReport, data: data}}
}

// addReport adds the report of a run that returns nothing else of its state.
func (r *result) addReport(state string) {
	root, err := os.OpenRoot(state)
	if err != nil {
		return
	}
	defer root.Close()
	if info, err := root.Lstat(sandbox.HandInDir); err != nil || !info.IsDir() {
		return
	}
	if files := r.report(root); r.budget.take(files, sandbox.ResultLimits()) {
		r.files = append(r.files, files...)
	}
}

// Binary hand-ins get only the space left after state and proof. Never redact
// bytes in place: send the name alone when the original cannot travel.
func (r *result) returnFiles(dir string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	const base = sandbox.HandInDir + "/files"
	if info, err := root.Lstat(sandbox.HandInDir); err != nil || !info.IsDir() {
		return
	}
	if info, err := root.Lstat(base); err == nil && !info.IsDir() {
		file := resultFile{name: string(sandbox.KindState) + "/" + sandbox.HandInDir + "/" + sandbox.HandInLinks + "/files/files"}
		if r.budget.take([]resultFile{file}, sandbox.ResultLimits()) {
			r.files = append(r.files, file)
		}
		return
	}
	limits := sandbox.ResultLimits()
	count := 0
	_ = fs.WalkDir(root.FS(), base, func(name string, entry fs.DirEntry, err error) error {
		if entry == nil && os.IsNotExist(err) || entry != nil && entry.IsDir() && err == nil {
			return nil
		}
		count++
		if count > maxHandInEntries {
			return fs.SkipAll
		}
		rel := strings.TrimPrefix(name, sandbox.HandInDir+"/")
		if r.holdsSecret([]byte(rel)) || !fs.ValidPath(rel) || strings.ContainsFunc(rel, unicode.IsControl) || strings.Contains(rel, "\\") || len(rel) > 518 {
			rel = fmt.Sprintf("files/File %d", count)
			err = fs.ErrInvalid
		}
		var data []byte
		var link bool
		if err == nil {
			data, link = readHandInLimit(root, name, min(r.budget.bytes, limits.MaxFileBytes))
		}
		if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			if _, refusal := restjobs.CheckReturnedArchive(data, r.holdsSecret); refusal != "" {
				data = nil
			}
		}
		if link {
			rel = sandbox.HandInLinks + "/" + rel
		} else if data == nil || int64(len(data)) > min(r.budget.bytes, limits.MaxFileBytes) || r.holdsSecret(data) {
			rel = ".withheld/" + rel
			data = nil
		}
		file := resultFile{name: string(sandbox.KindState) + "/" + sandbox.HandInDir + "/" + rel, data: data}
		if !r.budget.take([]resultFile{file}, limits) {
			return fs.SkipAll
		}
		r.files = append(r.files, file)
		return nil
	})
}

// readHandInFile returns no data for what is not an ordinary file. Of a file that is too long it returns only enough for
// the Worker to refuse it.
func readHandInFile(root *os.Root, name string) (data []byte, link bool) {
	return readHandInLimit(root, name, restjobs.MaxHandInBytes)
}

func readHandInLimit(root *os.Root, name string, limit int64) (data []byte, link bool) {
	if info, err := root.Lstat(name); err != nil || info.Mode()&fs.ModeSymlink != 0 {
		return nil, err == nil
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Nlink > 1 {
		return nil, true
	}
	if data, err = io.ReadAll(io.LimitReader(file, limit+1)); err != nil {
		return nil, false
	}
	return data, false
}

// stateFiles lists the regular files in the agent's state, by their slash
// path under dir. Links and other special files stay behind: agents make them
// afresh on each run, as Codex does for its helper commands in CODEX_HOME.
func stateFiles(dir string) ([]string, error) {
	var names []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if path == filepath.Join(dir, sandbox.HandInDir) && entry != nil && entry.IsDir() {
			return filepath.SkipDir
		}
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		names = append(names, filepath.ToSlash(rel))
		return err
	})
	return names, err
}

// readRegular reads name under root, which the agent could have changed. Root
// refuses a folder on the path that leads outside it, O_NOFOLLOW refuses a
// link as the file itself, and the check on the open file refuses anything
// but a regular file, so a file swapped for a link after it was listed is
// never followed. It reports false, without an error, for a file over max.
func readRegular(root *os.Root, name string, max int64) (resultFile, bool, error) {
	file, err := root.OpenFile(filepath.FromSlash(name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return resultFile{}, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return resultFile{}, false, err
	}
	if !info.Mode().IsRegular() {
		return resultFile{}, false, fmt.Errorf("%s is no longer a regular file", name)
	}
	if info.Size() > max {
		return resultFile{}, false, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		return resultFile{}, false, err
	}
	if int64(len(data)) > max {
		return resultFile{}, false, nil
	}
	return resultFile{data: data, exec: info.Mode()&0o100 != 0}, true, nil
}

// take reserves room for files and reports whether they all fit.
func (b *resultBudget) take(files []resultFile, limits sandbox.Limits) bool {
	var size int64
	for _, file := range files {
		if len(file.name) > limits.MaxPathBytes {
			return false
		}
		size += int64(len(file.data))
	}
	if len(files) > b.entries || size > b.bytes {
		return false
	}
	b.entries -= len(files)
	b.bytes -= size
	return true
}

// write replaces the result directory with the result. Whatever the agent may
// have put in the directory is removed first.
func (r *result) write(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	r.status.Version = 1
	if err := r.json(sandbox.EvidenceStatus, r.status); err != nil {
		return err
	}
	for _, file := range r.files {
		path := filepath.Join(dir, filepath.FromSlash(file.name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		perm := os.FileMode(0o600)
		if file.exec {
			perm = 0o700
		}
		if err := os.WriteFile(path, file.data, perm); err != nil {
			return err
		}
	}
	return nil
}
