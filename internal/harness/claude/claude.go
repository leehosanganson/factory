// Package claude runs Claude Code headless as a Worker harness.
package claude

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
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
}

// isolation keeps the operator's own Claude Code settings, skills, and MCP
// servers out of Worker runs; only the private CLAUDE_CONFIG_DIR is read.
var isolation = []string{"--setting-sources", "user", "--strict-mcp-config", "--disable-slash-commands"}

// Run sends the task on stdin and captures the printed reply. Each Thread keeps
// one Claude session, named by an ID stored in the Thread's state directory.
func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	args := []string{"-p", "--output-format", "text"}
	if !task.TextOnly {
		args = append(args, "--permission-mode", "bypassPermissions")
	}
	args = append(args, isolation...)
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	path := filepath.Join(task.StateDir, sessionFile)
	if task.TextOnly {
		args = append(args, "--no-session-persistence", "--tools", "")
	} else if task.Resume {
		data, err := os.ReadFile(path)
		id := strings.TrimSpace(string(data))
		if err != nil || !sessionIDPattern.MatchString(id) {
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
		if err := os.WriteFile(path, []byte(id+"\n"), 0o600); err != nil {
			return harness.Reply{}, err
		}
		args = append(args, "--session-id", id)
	}
	cmd := exec.CommandContext(ctx, r.Executable, args...)
	cmd.Dir = task.WorkDir
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.Env = r.environment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
	cmd.Stdout = output
	cmd.Stderr = task.Log
	if err := harness.RunStarted(cmd, task.Started); err != nil {
		if ctx.Err() != nil {
			return harness.Reply{}, ctx.Err()
		}
		return harness.Reply{}, errors.New("Claude Code did not complete successfully")
	}
	raw := strings.ToValidUTF8(strings.TrimSuffix(output.String(), workflow.OutputTruncatedMarker), "")
	reply := strings.TrimSpace(workflow.TerminalSafeText(raw))
	return harness.Reply{Text: reply, Truncated: reply != "" && output.Truncated()}, nil
}

// Validate makes one tool-free, unsaved request. Like Pi, a failure leaves the
// Worker only as a fixed reason; Claude Code's output is never retained.
func (r Runner) Validate(ctx context.Context, provider string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if provider != Provider {
		return harness.ValidationError{Reason: harness.ReasonUnknownProvider}
	}
	if r.Model == "" {
		return errors.New("model required")
	}
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	output := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	args := append([]string{"-p", "--no-session-persistence", "--tools", "", "--output-format", "json", "--model", r.Model}, isolation...)
	cmd := exec.CommandContext(ctx, r.Executable, append(args, "Reply only OK.")...)
	cmd.Dir = dir
	// Claude Code retries a rejected key for longer than this check's time
	// limit, which would report a wrong key as a timeout. Tasks keep the
	// default retries.
	cmd.Env = append(r.environment(), "CLAUDE_CODE_MAX_RETRIES=2")
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
	if runErr == nil && !reportsError(text) {
		return nil
	}
	return harness.ValidationError{Reason: classifyFailure(text, errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// CredentialsReady reports whether Claude Code has a key, a long-lived token,
// or a signed-in credentials file. It reads no secret beyond checking shape.
func CredentialsReady() bool {
	if os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return true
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
func (r Runner) environment() []string {
	env := append(slices.Clone(r.ExtraEnv), "PATH="+os.Getenv("PATH"), "HOME="+os.Getenv("HOME"), "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	names := []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL"}
	if r.APIKey != "" {
		env = append(env, "ANTHROPIC_API_KEY="+r.APIKey)
		names = []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_BASE_URL"}
	}
	for _, name := range names {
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
	case containsAny(text, "not logged in", "please run /login", "no api key", "credit balance"):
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

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
