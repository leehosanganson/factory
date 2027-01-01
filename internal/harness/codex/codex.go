// Package codex runs OpenAI Codex CLI headless as a Worker harness.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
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

// Provider is the only provider ID the Codex adapter accepts.
const Provider = "openai"

// Models are the first three models that the pinned Codex CLI (0.175.0) lists
// as visible and API-supported, in its own priority order. They come from the
// model catalog bundled in the CLI and were not checked against the live API.
var Models = []string{"gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.1-terra"}

const (
	shutdownGrace      = time.Second
	sessionFile        = "codex-session-id"
	homeDir            = "codex-home"
	maxEventBytes      = 64 << 10
	maxDiagnosticBytes = 16 << 10
)

type Runner struct {
	Executable string
	Model      string
	// APIKey, when set, is the OpenAI API key the operator saved in the
	// browser. It replaces CODEX_API_KEY from the Worker's own environment.
	APIKey string
	// BaseURL, when set, is the Responses API endpoint Codex calls instead of
	// the OpenAI default.
	BaseURL string
	// HTTPOnly makes Codex stream from BaseURL over plain HTTP. Codex's
	// built-in OpenAI provider opens a websocket first and does not fall back,
	// so Codex then uses a provider of its own for BaseURL. The sandbox's
	// model gateway carries no websockets.
	HTTPOnly bool
	// ExtraEnv adds variables, such as a sandbox's proxy, to the environment
	// Codex runs with. Codex's own variables take precedence.
	ExtraEnv []string
	// DisableRemoteFeatures turns off plugins and API-key model discovery,
	// which call hosts other than the model API and send the key there.
	DisableRemoteFeatures bool
	// Sandbox, when set, runs the agent inside the host sandbox, which confines
	// it to its job's folders. Nil runs it unconfined.
	Sandbox *hostsandbox.Sandbox
}

// remoteFeatures are the Codex features DisableRemoteFeatures turns off.
var remoteFeatures = []string{"--disable", "plugins", "--disable", "remote_plugin", "--disable", "api_key_model_discovery"}

// job is the host sandbox's view of one run: its worktree, its Thread state, and the agent program.
func (r Runner) job(workDir, stateDir string, readOnly ...string) hostsandbox.Job {
	return hostsandbox.Job{WorkDir: workDir, StateDir: stateDir, ReadOnly: readOnly, Executable: r.Executable}
}

// Run sends the task on stdin and returns the agent's last message. Each Thread
// keeps one Codex session, whose ID is stored in the Thread's state directory
// together with a private CODEX_HOME that holds the session's history.
func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if task.TextOnly {
		return harness.Reply{}, harness.ErrTextOnlyUnsupported
	}
	if err := r.checkModel(); err != nil {
		return harness.Reply{}, err
	}
	overrides, err := r.configArgs()
	if err != nil {
		return harness.Reply{}, err
	}
	home := filepath.Join(task.StateDir, homeDir)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return harness.Reply{}, err
	}
	args := []string{"exec"}
	if task.Resume {
		id, err := storedSession(task.StateDir)
		if err != nil {
			return harness.Reply{}, fmt.Errorf("retained Codex %w", err)
		}
		args = append(args, "resume", id)
	}
	scratch, err := os.MkdirTemp(task.StateDir, "run-")
	if err != nil {
		return harness.Reply{}, err
	}
	defer os.RemoveAll(scratch)
	last := filepath.Join(scratch, "last-message")
	args = append(args, "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox", "-o", last)
	if r.Model != "" {
		args = append(args, "-m", r.Model)
	}
	args = append(append(args, overrides...), "-")

	cmd := r.Sandbox.Command(ctx, r.job(task.WorkDir, task.StateDir, task.NotesDir), r.Executable, args...)
	cmd.Dir = task.WorkDir
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.Env = r.environment(home)
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
	events := &harness.BoundedCapture{Max: maxEventBytes}
	failure := ""
	stream := harness.JSONLines{Event: func(line []byte) {
		recordUsage(task.Usage, line)
		if message := errorMessage(line); message != "" {
			failure = message
		}
	}}
	cmd.Stdout = io.MultiWriter(events, &stream)
	cmd.Stderr = task.Log
	runErr := harness.RunStarted(cmd, task.Started)

	stream.Flush()
	// The thread ID arrives first in the event stream, so it is kept even when
	// the turn fails; a later Resume can then continue that session.
	id := threadID(events.String())
	if id != "" && !task.Resume {
		if err := harness.WriteStateFile(filepath.Join(task.StateDir, sessionFile), []byte(id+"\n")); err != nil {
			return harness.Reply{}, err
		}
	}
	if runErr != nil {
		if ctx.Err() != nil {
			return harness.Reply{}, ctx.Err()
		}
		if isQuotaExhausted(failure) {
			return harness.Reply{}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
		}
		return harness.Reply{}, errors.New("Codex did not complete successfully")
	}
	if !task.Resume && id == "" {
		return harness.Reply{}, errors.New("Codex did not report a session")
	}
	reply, truncated, err := readReply(task.StateDir, filepath.Join(filepath.Base(scratch), filepath.Base(last)), task.ReplyLimit)
	if err != nil {
		return harness.Reply{}, errors.New("Codex did not write a reply")
	}
	if reply == "" {
		return harness.Reply{}, errors.New("Codex returned an empty reply")
	}
	return harness.Reply{Text: reply, Truncated: truncated}, nil
}

// Validate makes one tool-free, unsaved request. Like the other harnesses, a
// failure leaves the Worker only as a fixed reason; Codex output is never kept.
// Without a provider and model it checks the model Codex uses by itself.
func (r Runner) Validate(ctx context.Context, provider string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if provider != Provider && (provider != "" || r.Model != "") {
		return harness.ValidationError{Reason: harness.ReasonUnknownProvider}
	}
	if err := r.checkModel(); err != nil {
		return err
	}
	if r.key() == "" {
		return harness.ValidationError{Reason: harness.ReasonCredentialsUnavailable}
	}
	overrides, err := r.configArgs()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	last := filepath.Join(dir, "last-message")
	args := []string{"exec", "--ephemeral", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox", "--disable", "shell_tool", "-o", last}
	if r.Model != "" {
		args = append(args, "-m", r.Model)
	}
	args = append(append(args, overrides...), "-")
	output := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	cmd := r.Sandbox.Command(ctx, r.job(dir, dir), r.Executable, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("Reply only OK.")
	cmd.Env = r.environment(dir)
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	text := output.String()
	if reply, _, err := readReply(dir, filepath.Base(last), maxDiagnosticBytes); err == nil && reply != "" {
		if runErr == nil {
			return nil
		}
		text = "" // It repeats the model's answer.
	}
	return harness.ValidationError{Reason: classifyFailure(text, errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// CredentialsReady reports whether the Worker's environment has a Codex API
// key. Each thread has a private CODEX_HOME, so no operator sign-in file is read.
func CredentialsReady() bool {
	return os.Getenv("CODEX_API_KEY") != ""
}

// checkModel rejects a model ID that is not a bounded choice. The model is
// passed as an argument, so a value such as "--flag" must never reach Codex.
func (r Runner) checkModel() error {
	if r.Model != "" && !harness.ValidChoice(r.Model) {
		return errors.New("invalid Codex model")
	}
	return nil
}

// configArgs turns off Codex's update checks, analytics, and OpenTelemetry
// export, and points Codex at BaseURL when one is set (see HTTPOnly). These
// are config overrides, so Codex writes no config file of its own. With
// DisableRemoteFeatures it also turns off Codex's remote features.
func (r Runner) configArgs() ([]string, error) {
	args := []string{"-c", "check_for_update_on_startup=false", "-c", "analytics.enabled=false", "-c", `otel.exporter="none"`}
	if r.DisableRemoteFeatures {
		args = append(args, remoteFeatures...)
	}
	if r.BaseURL == "" {
		return args, nil
	}
	u, err := url.Parse(r.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.ContainsAny(r.BaseURL, "\"\\ \t\r\n") {
		return nil, errors.New("invalid Codex base URL")
	}
	if r.HTTPOnly {
		provider := `model_providers.factory={name="Factory",base_url="` + r.BaseURL + `",env_key="CODEX_API_KEY",wire_api="responses",supports_websockets=false}`
		return append(args, "-c", "model_provider=factory", "-c", provider), nil
	}
	return append(args, "-c", `openai_base_url="`+r.BaseURL+`"`), nil
}

// environment passes Codex only what it needs: its private home and the API
// key, after any ExtraEnv. Codex reads no other OpenAI variable, so none is
// passed.
func (r Runner) environment(home string) []string {
	env := append(slices.Clone(r.ExtraEnv), "PATH="+os.Getenv("PATH"), "HOME="+os.Getenv("HOME"), "CODEX_HOME="+home)
	if key := r.key(); key != "" {
		env = append(env, "CODEX_API_KEY="+key)
	}
	return env
}

func (r Runner) key() string {
	if r.APIKey != "" {
		return r.APIKey
	}
	return os.Getenv("CODEX_API_KEY")
}

func killGroup(pid int) error {
	group := -pid
	if err := syscall.Kill(group, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	time.Sleep(shutdownGrace)
	if err := syscall.Kill(group, syscall.SIGKILL); !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func storedSession(stateDir string) (string, error) {
	data, err := harness.ReadAgentFile(stateDir, sessionFile, 1<<10)
	id := strings.TrimSpace(string(data))
	if err != nil || !sessionIDPattern.MatchString(id) {
		return "", harness.ErrSessionUnavailable
	}
	return id, nil
}

// Codex includes cache hits in input. Read the final event even after the bounded session capture fills.
func recordUsage(log *harness.UsageLog, line []byte) {
	var event struct {
		Type, Model string
		Usage       struct {
			Input  *int64 `json:"input_tokens"`
			Cached *int64 `json:"cached_input_tokens"`
			Output *int64 `json:"output_tokens"`
		}
	}
	if json.Unmarshal(line, &event) != nil || event.Type != "turn.completed" {
		return
	}
	u := event.Usage
	if u.Input == nil || u.Cached == nil {
		u.Input = nil
	} else if *u.Cached < 0 || *u.Cached > *u.Input {
		u.Input, u.Cached = nil, nil
	} else {
		u.Input = new(*u.Input - *u.Cached)
	}
	log.Add(harness.Usage{Model: event.Model, Input: u.Input, Cached: u.Cached, Output: u.Output})
}

// errorMessage returns what an error event says. Answers and tool output are in item events.
func errorMessage(line []byte) string {
	var event struct {
		Type, Message string
		Error         struct{ Message string }
	}
	if json.Unmarshal(line, &event) != nil {
		return ""
	}
	switch event.Type {
	case "error":
		return event.Message
	case "turn.failed":
		return event.Error.Message
	}
	return ""
}

// threadID finds the session ID in the JSON event stream from `codex exec --json`.
func threadID(events string) string {
	for _, line := range strings.Split(events, "\n") {
		var event struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
		}
		if json.Unmarshal([]byte(line), &event) == nil && event.Type == "thread.started" && sessionIDPattern.MatchString(event.ThreadID) {
			return event.ThreadID
		}
	}
	return ""
}

// readReply reads at most limit bytes of the last message Codex wrote, named relative to stateDir.
func readReply(stateDir, name string, limit int) (string, bool, error) {
	data, err := harness.ReadAgentFile(stateDir, name, int64(limit)+1)
	if err != nil {
		return "", false, err
	}
	truncated := len(data) > limit
	if truncated {
		data = data[:limit]
	}
	text := strings.ToValidUTF8(string(data), "")
	return strings.TrimSpace(workflow.TerminalSafeText(text)), truncated, nil
}

var (
	authRejected = regexp.MustCompile(`\b40[13]\b`)
	modelMissing = regexp.MustCompile(`\b404\b`)
)

// classifyFailure maps Codex diagnostics to the shared fixed reasons.
func classifyFailure(output string, timedOut bool) string {
	text := strings.ToLower(output)
	switch {
	case timedOut:
		return harness.ReasonTimeout
	case isQuotaExhausted(output):
		return harness.ReasonQuotaExhausted
	case containsAny(text, "missing bearer", "not logged in", "no api key"):
		return harness.ReasonCredentialsUnavailable
	case containsAny(text, "invalid_api_key", "incorrect api key", "unauthorized") || authRejected.MatchString(text):
		return harness.ReasonAuthenticationRejected
	case containsAny(text, "model_not_found", "model not found", "does not exist", "unsupported model") || modelMissing.MatchString(text):
		return harness.ReasonModelUnavailable
	case containsAny(text, "error sending request", "failed to connect", "connection failed", "connection refused", "dns error", "network unreachable"):
		return harness.ReasonProviderUnreachable
	}
	return harness.ReasonUnknown
}

func isQuotaExhausted(text string) bool {
	text = strings.ReplaceAll(strings.ToLower(text), "’", "'")
	return strings.Contains(text, "quota exceeded") && !harness.ShortLimit(text) && !harness.ZeroLimit(text) || containsAny(text,
		"you've hit your usage limit",
		"usage_limit_reached",
		"insufficient_quota",
		"credit_balance_exhausted",
		"has reached its spend limit",
		"api_key_spend_limit_exceeded",
		"project_spend_limit_exceeded",
		"organization_spend_limit_exceeded",
		"spend_limit_reached",
		"you hit your spend cap",
		"your workspace is out of credits",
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
