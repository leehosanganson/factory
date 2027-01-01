// Package opencode runs OpenCode headless as a Worker harness.
package opencode

import (
	"bytes"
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

// Providers are the provider IDs the OpenCode adapter accepts. Each is also
// the OpenCode provider ID, and each has one API key environment variable.
var Providers = []string{"anthropic", "openai"}

// Choice is one provider and model offered in Harness settings.
type Choice struct {
	Provider string
	Model    string
}

// Models are current models from the catalog bundled in the pinned OpenCode
// CLI (1.19.6). They were not checked against the live APIs; Validate does that.
var Models = []Choice{
	{"anthropic", "claude-sonnet-5"},
	{"anthropic", "claude-opus-5"},
	{"anthropic", "claude-haiku-5-5"},
	{"openai", "gpt-5.6-sol"},
	{"openai", "gpt-5.6-terra"},
}

const (
	shutdownGrace      = time.Second
	sessionFile        = "opencode-session-id"
	homeDir            = "opencode-home"
	maxEventBytes      = 1 << 20
	maxDiagnosticBytes = 16 << 10
)

type Runner struct {
	Executable string
	Provider   string
	Model      string
	// APIKey, when set, is the API key the operator saved in the browser for
	// Provider. It replaces the matching variable in the Worker's environment.
	APIKey string
	// BaseURL, when set, is the API endpoint OpenCode calls for Provider instead
	// of the provider's default. It is an operator-only Worker setting.
	BaseURL string
	// ExtraEnv adds variables, such as a sandbox's proxy, to the environment
	// OpenCode runs with. OpenCode's own variables take precedence.
	ExtraEnv []string
	// Sandbox, when set, runs the agent inside the host sandbox, which confines
	// it to its job's folders. Nil runs it unconfined.
	Sandbox *hostsandbox.Sandbox
}

// job is the host sandbox's view of one run: its worktree, its Thread state, and the agent program.
func (r Runner) job(workDir, stateDir string, readOnly ...string) hostsandbox.Job {
	return hostsandbox.Job{WorkDir: workDir, StateDir: stateDir, ReadOnly: readOnly, Executable: r.Executable}
}

// Run sends the task on stdin and returns the agent's last text. Each
// Thread keeps one OpenCode session, whose ID is stored in the Thread's state
// directory together with a private HOME that holds the session's history.
func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if task.TextOnly {
		return harness.Reply{}, harness.ErrTextOnlyUnsupported
	}
	if err := r.checkChoice(); err != nil {
		return harness.Reply{}, err
	}
	config, err := r.configContent()
	if err != nil {
		return harness.Reply{}, err
	}
	home := filepath.Join(task.StateDir, homeDir)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return harness.Reply{}, err
	}
	args := []string{"run", "--format", "json", "--auto", "--model", r.Provider + "/" + r.Model}
	if task.Resume {
		id, err := storedSession(task.StateDir)
		if err != nil {
			return harness.Reply{}, fmt.Errorf("retained OpenCode %w", err)
		}
		args = append(args, "--session", id)
	}
	// Without a positional message, `opencode run` reads the message from stdin.
	// Sending it there keeps the task out of the process list and clear of the
	// per-argument size limit.
	cmd := r.Sandbox.Command(ctx, r.job(task.WorkDir, task.StateDir, task.NotesDir), r.Executable, args...)
	cmd.Dir = task.WorkDir
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.Env = r.environment(home, config)
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
	events := &eventReader{}
	cmd.Stdout = events
	cmd.Stderr = task.Log
	runErr := harness.RunStarted(cmd, task.Started)
	events.flush()

	// The session ID arrives on the first event, so it is kept even when the
	// turn fails; a later Resume can then continue that session.
	if events.session != "" && !task.Resume {
		if err := harness.WriteStateFile(filepath.Join(task.StateDir, sessionFile), []byte(events.session+"\n")); err != nil {
			return harness.Reply{}, err
		}
	}
	if runErr != nil && ctx.Err() != nil {
		return harness.Reply{}, ctx.Err()
	}
	if isQuotaExhausted(events.failure) {
		return harness.Reply{}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
	}
	if runErr != nil {
		return harness.Reply{}, errors.New("OpenCode did not complete successfully")
	}
	if events.failed {
		return harness.Reply{}, errors.New("OpenCode reported an error")
	}
	if !task.Resume && events.session == "" {
		return harness.Reply{}, errors.New("OpenCode did not report a session")
	}
	reply, truncated := terminalText(events.reply, task.ReplyLimit)
	if reply == "" {
		return harness.Reply{}, errors.New("OpenCode returned an empty reply")
	}
	return harness.Reply{Text: reply, Truncated: truncated}, nil
}

// Validate makes one tool-free, unsaved request. Like the other harnesses, a
// failure leaves the Worker only as a fixed reason; OpenCode output is never kept.
func (r Runner) Validate(ctx context.Context, provider string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !isProvider(provider) {
		return harness.ValidationError{Reason: harness.ReasonUnknownProvider}
	}
	if r.Model == "" {
		return errors.New("model required")
	}
	r.Provider = provider
	if err := r.checkChoice(); err != nil {
		return err
	}
	if r.key() == "" {
		return harness.ValidationError{Reason: harness.ReasonCredentialsUnavailable}
	}
	config, err := r.configContent()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	args := []string{"run", "--format", "json", "--auto", "--model", r.Provider + "/" + r.Model}
	output := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	events := &eventReader{}
	cmd := r.Sandbox.Command(ctx, r.job(dir, dir), r.Executable, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("Reply only OK.")
	cmd.Env = r.environment(dir, config)
	cmd.Stdout = io.MultiWriter(events, output)
	cmd.Stderr = output
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	events.flush()
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	if reply, _ := terminalText(events.reply, maxDiagnosticBytes); runErr == nil && !events.failed && reply != "" {
		return nil
	}
	text := output.String()
	if events.reply != "" {
		text = events.failure // The output also holds the model's answer.
	}
	return harness.ValidationError{Reason: classifyFailure(text, errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// CredentialsReady reports whether the Worker's environment has an API key for
// any provider this adapter accepts. Each run gets only the key it needs.
func CredentialsReady() bool {
	for _, provider := range Providers {
		if os.Getenv(keyVariable(provider)) != "" {
			return true
		}
	}
	return false
}

func isProvider(provider string) bool {
	for _, known := range Providers {
		if provider == known {
			return true
		}
	}
	return false
}

// keyVariable is the environment variable OpenCode reads the key for a provider from.
func keyVariable(provider string) string {
	if provider == "openai" {
		return "OPENAI_API_KEY"
	}
	return "ANTHROPIC_API_KEY"
}

// checkChoice rejects a provider or model that is not a bounded choice. The
// model is passed as an argument, so a value such as "--flag" must never reach OpenCode.
func (r Runner) checkChoice() error {
	if !isProvider(r.Provider) {
		return errors.New("invalid OpenCode provider")
	}
	if r.Model == "" || !harness.ValidChoice(r.Model) {
		return errors.New("invalid OpenCode model")
	}
	return nil
}

// configContent returns the inline OpenCode config that points the provider at
// BaseURL, or "" when no base URL is set. The URL is checked and JSON-encoded,
// so it cannot break out of its field.
func (r Runner) configContent() (string, error) {
	if r.BaseURL == "" {
		return "", nil
	}
	u, err := url.Parse(r.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.ContainsAny(r.BaseURL, "\"\\ \t\r\n") {
		return "", errors.New("invalid OpenCode base URL")
	}
	config := map[string]any{
		"$schema":  "https://opencode.ai/config.json",
		"provider": map[string]any{r.Provider: map[string]any{"options": map[string]string{"baseURL": r.BaseURL}}},
	}
	data, err := json.Marshal(config)
	if err != nil {
		return "", errors.New("invalid OpenCode base URL")
	}
	return string(data), nil
}

// environment passes OpenCode only what it needs: a private HOME, its update
// and project-config switches, and the key for the provider it is calling.
// OPENCODE_DISABLE_PROJECT_CONFIG keeps a repository's own opencode.json from
// changing the provider, its endpoint, or its permissions. Any ExtraEnv comes
// first, so these take precedence.
func (r Runner) environment(home, config string) []string {
	env := append(slices.Clone(r.ExtraEnv),
		"PATH="+os.Getenv("PATH"),
		"HOME="+home,
		"OPENCODE_DISABLE_AUTOUPDATE=1",
		"OPENCODE_DISABLE_MODELS_FETCH=1",
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1",
	)
	if key := r.key(); key != "" {
		env = append(env, keyVariable(r.Provider)+"="+key)
	}
	if config != "" {
		env = append(env, "OPENCODE_CONFIG_CONTENT="+config)
	}
	return env
}

func (r Runner) key() string {
	if r.APIKey != "" {
		return r.APIKey
	}
	return os.Getenv(keyVariable(r.Provider))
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

var sessionIDPattern = regexp.MustCompile(`^ses_[A-Za-z0-9]{1,64}$`)

func storedSession(stateDir string) (string, error) {
	data, err := harness.ReadAgentFile(stateDir, sessionFile, 1<<10)
	id := strings.TrimSpace(string(data))
	if err != nil || !sessionIDPattern.MatchString(id) {
		return "", harness.ErrSessionUnavailable
	}
	return id, nil
}

// eventReader reads the JSON lines that `opencode run --format json` prints.
// It keeps the first session ID, the latest text part, whether an error event
// appeared, and the latest such event. A line longer than maxEventBytes is dropped, not kept.
type eventReader struct {
	line     []byte
	overflow bool
	session  string
	reply    string
	failed   bool
	failure  string
}

type event struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionID"`
	Part      struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"part"`
}

func (e *eventReader) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			e.add(p)
			break
		}
		e.add(p[:i])
		e.flush()
		p = p[i+1:]
	}
	return n, nil
}

func (e *eventReader) add(chunk []byte) {
	if e.overflow {
		return
	}
	if len(e.line)+len(chunk) > maxEventBytes {
		e.overflow, e.line = true, nil
		return
	}
	e.line = append(e.line, chunk...)
}

// flush handles the pending line, if any, and starts the next one.
func (e *eventReader) flush() {
	if !e.overflow && len(e.line) > 0 {
		var ev event
		if json.Unmarshal(e.line, &ev) == nil {
			if e.session == "" && sessionIDPattern.MatchString(ev.SessionID) {
				e.session = ev.SessionID
			}
			switch {
			case ev.Type == "error":
				e.failed, e.failure = true, string(e.line)
			case ev.Type == "text" && ev.Part.Type == "text" && ev.Part.Text != "":
				e.reply = ev.Part.Text
			}
		}
	}
	e.line, e.overflow = e.line[:0], false
}

// terminalText makes the reply safe to show and trims it to limit bytes.
func terminalText(text string, limit int) (string, bool) {
	truncated := len(text) > limit
	if truncated {
		text = text[:limit]
	}
	text = strings.ToValidUTF8(text, "")
	return strings.TrimSpace(workflow.TerminalSafeText(text)), truncated
}

var (
	authRejected  = regexp.MustCompile(`\b40[13]\b`)
	modelMissing  = regexp.MustCompile(`\b404\b`)
	quotaExceeded = regexp.MustCompile(`(?:^|[^a-z0-9_])quota[-_\s]?exceeded\b`)
)

// classifyFailure maps OpenCode diagnostics to the shared fixed reasons.
func classifyFailure(output string, timedOut bool) string {
	text := strings.ToLower(output)
	switch {
	case timedOut:
		return harness.ReasonTimeout
	case isQuotaExhausted(output):
		return harness.ReasonQuotaExhausted
	case containsAny(text, "api key is missing", "no api key", "missing api key", "not logged in"):
		return harness.ReasonCredentialsUnavailable
	case containsAny(text, "invalid x-api-key", "invalid_api_key", "incorrect api key", "unauthorized", "authentication_error") || authRejected.MatchString(text):
		return harness.ReasonAuthenticationRejected
	case containsAny(text, "modelnotfound", "model not found", "model_not_found", "does not exist", "not_found_error") || modelMissing.MatchString(text):
		return harness.ReasonModelUnavailable
	case containsAny(text, "error sending request", "failed to connect", "connection failed", "connection refused", "dns error", "network unreachable", "unable to connect"):
		return harness.ReasonProviderUnreachable
	}
	return harness.ReasonUnknown
}

func isQuotaExhausted(text string) bool {
	text = strings.ToLower(text)
	if containsAny(text,
		"insufficient_quota",
		"insufficient quota",
		"insufficient_balance",
		"insufficient balance",
		"billing_error",
		"contract_spend_limit_reached",
		"enforced_spend_limit_reached",
		"gousagelimiterror",
		"budgetlimiterror",
		"freeusagelimiterror",
		"freelimitgoactiveerror",
		"creditlimitexceeded",
		"subscription_sharing_usage_limit_exceeded",
		"subscription_sharing_workplace_individual_usage_limit_exceeded",
		"chatgpt usage limit reached",
		"free usage limit reached",
		"workspace usage limit reached",
		"reached the spend limit for this model",
		"budget exceeded",
		"credit balance is too low",
		"credit balance too low",
		"provider.free-limit",
		"provider.go-limit",
		"provider.go-active",
		"provider.budget-limit",
		"provider.model-budget-limit",
		"provider.chatgpt-limit",
		"provider.chatgpt-workspace-limit",
	) {
		return true
	}
	if strings.Contains(text, "opencode go") && strings.Contains(text, "usage limit reached") {
		return true
	}
	return quotaExceeded.MatchString(text) && !strings.Contains(text, "token_quota_exceeded") && !harness.ShortLimit(text) && !harness.ZeroLimit(text)
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
