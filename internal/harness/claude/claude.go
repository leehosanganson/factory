// Package claude runs Claude Code headless as a Worker harness.
package claude

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	"github.com/leehosanganson/factory/internal/workflow"
)

// Provider is the only provider ID the Claude adapter accepts.
const Provider = "anthropic"

// Models are the aliases Claude Code resolves to the current model of each tier.
var Models = []string{"sonnet", "opus", "haiku"}

const (
	shutdownGrace      = time.Second
	sessionFile        = "claude-session-id"
	maxDiagnosticBytes = 16 << 10
)

type Runner struct {
	Executable string
	Model      string
	// APIKey, when set, is the Anthropic API key the operator saved in the
	// browser. It replaces any key or token in the Worker's own environment.
	APIKey string
	// ExtraEnv adds variables, such as a sandbox's proxy, to the environment
	// Claude Code runs with. Claude Code's own variables take precedence.
	ExtraEnv []string
	// Sandbox, when set, runs the agent inside the host sandbox, which confines
	// it to its job's folders. Nil runs it unconfined.
	Sandbox *hostsandbox.Sandbox
}

// ownerSetup makes Claude Code load the settings, skills, agents, commands, hooks and MCP servers in the config folder of
// the Worker's owner, and none of a project's own (.claude and .mcp.json), which could run anything as the Worker. It also
// leaves out the project's CLAUDE.md, so instructionArgs passes that text on.
var ownerSetup = []string{"--setting-sources", "user"}

// plain also leaves out the owner's MCP servers, skills and commands, for text-only replies and the model check.
var plain = append(slices.Clone(ownerSetup), "--strict-mcp-config", "--disable-slash-commands")

// job is the host sandbox's view of one run: its worktree, its Thread state, and the agent program. Claude Code's
// config folder for a sandboxed run is inside the Thread state (see sandboxConfig), so nothing else is mounted.
func (r Runner) job(workDir, stateDir string, readOnly ...string) hostsandbox.Job {
	return hostsandbox.Job{WorkDir: workDir, StateDir: stateDir, ReadOnly: readOnly, Executable: r.Executable}
}

// loginFile is Claude Code's sign-in file inside its config folder. Only an unsandboxed run uses the Worker's copy.
const loginFile = ".credentials.json"

// SandboxSignInFix tells the operator how to sign in a sandboxed Claude Code. The Worker logs it when a readiness check
// fails for want of a key.
const SandboxSignInFix = "Claude Code in the host sandbox uses only an API key saved in Factory under Users > Agents, or ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN set for this Worker; a Claude subscription sign-in file is never used there"

// sandboxConfig returns the config folder a sandboxed Claude Code run uses: an empty folder inside the Thread's state.
// The Worker's own folder holds every Claude Thread's sessions and sign-in, so it is never mounted or copied. A link,
// or a sign-in file an earlier run left in the folder, is removed and never followed.
func sandboxConfig(stateDir string) (string, error) {
	dir := filepath.Join(stateDir, "claude-config")
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(dir); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.RemoveAll(filepath.Join(dir, loginFile)); err != nil {
		return "", err
	}
	return dir, nil
}

// sandboxedSessionExists reports whether Claude Code kept the session in this Thread's sandboxed config folder. A
// session started before the sandbox was turned on lives in the Worker's own folder, so it is not found here.
func sandboxedSessionExists(configDir, id string) bool {
	matches, err := filepath.Glob(filepath.Join(configDir, "projects", "*", id+".jsonl"))
	return err == nil && len(matches) > 0
}

// Run sends the task on stdin and captures the printed reply. Each Thread keeps
// one Claude session, named by an ID stored in the Thread's state directory.
func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if task.TextOnly {
		// A reply keeps nothing, so it has no state folder: in the sandbox its throwaway work folder serves.
		task.StateDir = task.WorkDir
		args = append(args, plain...)
	} else {
		args = append(args, "--permission-mode", "bypassPermissions")
		args = append(args, ownerSetup...)
	}
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	configDir := ""
	if r.Sandbox != nil {
		var err error
		if configDir, err = sandboxConfig(task.StateDir); err != nil {
			return harness.Reply{}, err
		}
	}
	path := filepath.Join(task.StateDir, sessionFile)
	if task.TextOnly {
		args = append(args, "--no-session-persistence", "--tools", "")
	} else if task.Resume {
		data, err := harness.ReadAgentFile(task.StateDir, sessionFile, 1<<10)
		id := strings.TrimSpace(string(data))
		if err != nil || !sessionIDPattern.MatchString(id) {
			return harness.Reply{}, fmt.Errorf("retained Claude %w", harness.ErrSessionUnavailable)
		}
		if r.Sandbox != nil && !sandboxedSessionExists(configDir, id) {
			return harness.Reply{}, fmt.Errorf("retained Claude %w", harness.ErrSessionUnavailable)
		}
		args = append(args, "--resume", id)
	} else {
		id, err := newSessionID()
		if err != nil {
			return harness.Reply{}, err
		}
		if err := os.MkdirAll(task.StateDir, 0o700); err != nil {
			return harness.Reply{}, err
		}
		if err := harness.WriteStateFile(path, []byte(id+"\n")); err != nil {
			return harness.Reply{}, err
		}
		args = append(args, "--session-id", id)
	}
	if !task.TextOnly {
		args = append(args, instructionArgs(task.WorkDir, task.StateDir)...)
	}
	cmd := r.Sandbox.Command(ctx, r.job(task.WorkDir, task.StateDir, task.NotesDir), r.Executable, args...)
	cmd.Dir = task.WorkDir
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.Env = r.environment(configDir)
	cmd.Cancel = func() error {
		group := -cmd.Process.Pid
		if err := syscall.Kill(group, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		time.Sleep(shutdownGrace)
		if err := syscall.Kill(group, syscall.SIGKILL); !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	output := workflow.NewBoundedOutputWriter(ctx, nil, task.ReplyLimit)
	onStep, usage := task.OnStep, task.Usage
	if task.TextOnly {
		onStep, usage = nil, nil
	}
	readEvent := events(onStep, usage, func(text string) {
		output = workflow.NewBoundedOutputWriter(ctx, nil, task.ReplyLimit)
		_, _ = output.Write([]byte(text))
	})
	var limit limitReader
	stream := harness.JSONLines{Event: func(line []byte) {
		readEvent(line)
		limit.read(line)
	}}
	cmd.Stdout = &stream
	cmd.Stderr = task.Log
	runErr := harness.RunStarted(cmd, task.Started)
	stream.Flush()
	if runErr != nil && ctx.Err() != nil {
		return harness.Reply{}, ctx.Err()
	}
	if limit.reached {
		return harness.Reply{}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
	}
	if runErr != nil {
		return harness.Reply{}, errors.New("Claude Code did not complete successfully")
	}
	raw := strings.ToValidUTF8(strings.TrimSuffix(output.String(), workflow.OutputTruncatedMarker), "")
	reply := strings.TrimSpace(workflow.TerminalSafeText(raw))
	return harness.Reply{Text: reply, Truncated: reply != "" && output.Truncated()}, nil
}

// Validate makes one tool-free, unsaved request. Like Pi, a failure leaves the
// Worker only as a fixed reason; Claude Code's output is never retained. Without
// a provider and model it checks the model Claude Code uses by itself.
func (r Runner) Validate(ctx context.Context, provider string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if provider != Provider && (provider != "" || r.Model != "") {
		return harness.ValidationError{Reason: harness.ReasonUnknownProvider}
	}
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	output := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	args := append([]string{"-p", "--no-session-persistence", "--tools", "", "--output-format", "json"}, plain...)
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	configDir := ""
	if r.Sandbox != nil {
		if configDir, err = sandboxConfig(dir); err != nil {
			return errors.New("validation unavailable")
		}
	}
	cmd := r.Sandbox.Command(ctx, r.job(dir, dir), r.Executable, append(args, "Reply only OK.")...)
	cmd.Dir = dir
	// Claude Code retries a rejected key for longer than this check's time
	// limit, which would report a wrong key as a timeout. Tasks keep the
	// default retries.
	cmd.Env = append(r.environment(configDir), "CLAUDE_CODE_MAX_RETRIES=2")
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	text := output.String()
	if !reportsError(text) {
		if runErr == nil {
			return nil
		}
		text = "" // It is the model's answer.
	}
	return harness.ValidationError{Reason: classifyFailure(text, errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// CredentialsReady reports whether Claude Code has a key or a long-lived token in the Worker's environment or, when the
// run is not sandboxed, a signed-in credentials file. A sandboxed run never reads that file. It reads no secret beyond
// checking shape.
func CredentialsReady(sandboxed bool) bool {
	if os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return true
	}
	if sandboxed {
		return false
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), ".credentials.json")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 2 || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	var credentials map[string]json.RawMessage
	return err == nil && json.Unmarshal(data, &credentials) == nil && len(credentials) > 0
}

// environment passes Claude Code only what it needs: its config directory,
// credentials, and an optional endpoint. Update checks and telemetry are off.
// A saved API key replaces the Worker's own key and sign-in token. Any
// ExtraEnv comes first, so these take precedence.
func (r Runner) environment(configDir string) []string {
	env := append(slices.Clone(r.ExtraEnv), "PATH="+os.Getenv("PATH"), "HOME="+os.Getenv("HOME"), "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	names := []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL"}
	if r.APIKey != "" {
		env = append(env, "ANTHROPIC_API_KEY="+r.APIKey)
		names = []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_BASE_URL"}
	}
	if configDir != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+configDir)
	}
	for _, name := range names {
		if name == "CLAUDE_CONFIG_DIR" && configDir != "" {
			continue
		}
		if value := os.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}

var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// reportsError reads the is_error flag of Claude Code's JSON result.
func reportsError(output string) bool {
	var result struct {
		IsError bool `json:"is_error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &result); err != nil {
		return true
	}
	return result.IsError
}

var (
	authRejected = regexp.MustCompile(`\b40[13]\b`)
	modelMissing = regexp.MustCompile(`\b404\b`)
)

// classifyFailure maps Claude Code diagnostics to the shared fixed reasons.
func classifyFailure(output string, timedOut bool) string {
	text := strings.ToLower(output)
	switch {
	case timedOut:
		return harness.ReasonTimeout
	case isQuotaExhausted(output):
		return harness.ReasonQuotaExhausted
	case containsAny(text, "not logged in", "please run /login", "no api key"):
		return harness.ReasonCredentialsUnavailable
	case containsAny(text, "authentication_error", "invalid api key", "oauth token has expired", "unauthorized") || authRejected.MatchString(text):
		return harness.ReasonAuthenticationRejected
	case containsAny(text, "not_found_error", "model not found", "invalid model", "issue with the selected model") || modelMissing.MatchString(text):
		return harness.ReasonModelUnavailable
	case containsAny(text, "connection error", "enotfound", "econnrefused", "etimedout", "fetch failed"):
		return harness.ReasonProviderUnreachable
	}
	return harness.ReasonUnknown
}

func isQuotaExhausted(text string) bool {
	text = strings.ReplaceAll(strings.ToLower(text), "’", "'")
	return containsAny(text,
		"you've hit your limit",
		"you've hit your session limit",
		"you've hit your weekly limit",
		"you've hit your opus limit",
		"you've hit your sonnet limit",
		"you've hit your monthly spend limit",
		"you've hit your individual spend limit",
		"you've hit your org's monthly spend limit",
		"you've hit your channel's monthly spend limit",
		"you've hit your team's shared budget",
		"you've hit your individual usage limit",
		"spend limit reached",
		"exceeds your group's budget",
		"usage credits ran out",
		"out of usage credits",
		"credit balance is too low",
		"credit balance too low",
		"usage limit reached",
		"usage is paused for your organization",
	)
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
