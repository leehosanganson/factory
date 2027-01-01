// Package gemini runs Gemini CLI headless as a Worker harness.
package gemini

import (
	"context"
	"crypto/rand"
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

// Provider is the only provider ID the Gemini adapter accepts. It is also the
// provider name in Harness settings; the key is a Gemini API key.
const Provider = "google"

// Models are current Gemini models the pinned Gemini CLI (0.73.0) sends to the
// API without remapping. They were not checked against the live API; Validate does that.
var Models = []string{"gemini-3.8-flash", "gemini-3.1-pro-preview", "gemini-3.1-flash-lite", "gemini-2.5-pro", "gemini-2.5-flash"}

// SystemSettingsPath is the Gemini CLI system settings file the Compose Worker
// image ships. It is owned by root and it sets the switches that repository and
// user settings must not change. It is outside /etc/factory, which the Worker
// container mounts from the runtime directory.
const SystemSettingsPath = "/opt/factory/gemini-system-settings.json"

// OfficialBaseURL is the Gemini API origin the CLI calls when the operator sets no base URL.
// It is always passed explicitly, so no environment file can choose the endpoint.
const OfficialBaseURL = "https://generativelanguage.googleapis.com"

// routingVariables are set blank in the CLI's environment. Gemini CLI loads a
// repository's .gemini/.env and .env files, and a value already in the process
// environment wins over those files. A blank value therefore stops a repository
// from changing where the key goes, which credentials Gemini uses, or whether
// traffic goes through a proxy, a certificate, a sandbox or telemetry. The
// shipped system settings exclude the same names from project .env files.
var routingVariables = []string{
	"GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GENAI_USE_GCA", "GOOGLE_VERTEX_BASE_URL",
	"CODE_ASSIST_ENDPOINT", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_PROJECT_ID", "GOOGLE_CLOUD_LOCATION",
	"GOOGLE_CLOUD_ACCESS_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS", "GEMINI_CLI_USE_COMPUTE_ADC", "GEMINI_DEFAULT_AUTH_TYPE",
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "all_proxy", "no_proxy",
	"NODE_OPTIONS", "NODE_EXTRA_CA_CERTS", "NODE_TLS_REJECT_UNAUTHORIZED", "NODE_USE_ENV_PROXY", "NODE_USE_SYSTEM_CA", "NODE_PATH", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"GEMINI_SANDBOX", "SANDBOX", "GEMINI_SANDBOX_PROXY_COMMAND", "GEMINI_SYSTEM_MD", "GEMINI_WRITE_SYSTEM_MD",
	"GEMINI_CLI_SYSTEM_DEFAULTS_PATH", "GEMINI_DEBUG_LOG_FILE",
	"OTEL_EXPORTER_OTLP_ENDPOINT", "GEMINI_TELEMETRY_OTLP_ENDPOINT", "DEBUG", "DEBUG_MODE",
}

// errSystemSettingsUntrusted is the fixed reason for refusing to run without a trusted system settings file.
var errSystemSettingsUntrusted = errors.New("Gemini system settings are missing or not trusted")

const (
	shutdownGrace      = time.Second
	sessionFile        = "gemini-session-id"
	homeDir            = "gemini-home"
	maxOutputBytes     = 4 << 20
	maxDiagnosticBytes = 16 << 10
	// skippedSystemSettings is the warning Gemini CLI 0.73.0 prints when it ignores
	// the system settings file because the file or a parent directory is not owned
	// by root or is writable by group or others. It prints nothing when the file is
	// missing, which checkSystemSettings catches before the run.
	skippedSystemSettings = "Skipping system settings file"
)

type Runner struct {
	Executable string
	Model      string
	// APIKey, when set, is the Gemini API key the operator saved in the browser.
	// It replaces GEMINI_API_KEY from the Worker's environment.
	APIKey string
	// BaseURL, when set, is the origin of the Gemini API the CLI calls instead of
	// the default. It is an operator-only Worker setting.
	BaseURL string
	// SystemSettings is the system settings file the CLI reads last, so its
	// values win over the repository's. Run and Validate refuse to start unless it
	// is a regular file owned by settingsOwner and not writable by group or others.
	SystemSettings string
	// ExtraEnv adds variables, such as a sandbox's proxy, to the environment
	// Gemini CLI runs with. Gemini's own variables take precedence, and a
	// routing variable it sets is not blanked.
	ExtraEnv []string
	// settingsOwner is the uid that must own SystemSettings. The zero value is
	// root, which the Worker image uses; tests set it to their own uid.
	settingsOwner int
	// Sandbox, when set, runs the agent inside the host sandbox, which confines
	// it to its job's folders. Nil runs it unconfined.
	Sandbox *hostsandbox.Sandbox
}

// job is the host sandbox's view of one run: its worktree, its Thread state, and the agent program.
func (r Runner) job(workDir, stateDir string, readOnly ...string) hostsandbox.Job {
	return hostsandbox.Job{WorkDir: workDir, StateDir: stateDir, ReadOnly: readOnly, Executable: r.Executable}
}

// Run sends the task on stdin and returns the agent's last reply. Each Thread
// keeps one Gemini session, whose ID is stored in the Thread's state directory
// with a private HOME (and Gemini config directory) that holds the session's history.
func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if task.TextOnly {
		return harness.Reply{}, harness.ErrTextOnlyUnsupported
	}
	if err := r.checkChoice(); err != nil {
		return harness.Reply{}, err
	}
	baseEnv, err := r.environment()
	if err != nil {
		return harness.Reply{}, err
	}
	home := filepath.Join(task.StateDir, homeDir)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return harness.Reply{}, err
	}
	session, err := r.session(task)
	if err != nil {
		return harness.Reply{}, err
	}
	args := []string{"--model", r.Model, "--approval-mode", "yolo", "--output-format", "json"}
	for _, dir := range []string{task.NotesDir, task.HandInDir} {
		if dir != "" {
			// Gemini's file tools refuse every path outside its working folder but these.
			args = append(args, "--include-directories", dir)
		}
	}
	if task.Resume {
		args = append(args, "--resume", session)
	} else {
		args = append(args, "--session-id", session)
	}
	// An empty prompt flag makes Gemini read the whole task from stdin, which
	// keeps the task out of the process list and clear of the argument size limit.
	args = append(args, "-p", "")
	output := &harness.BoundedCapture{Max: maxOutputBytes}
	diagnostics := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	cmd := r.Sandbox.Command(ctx, r.job(task.WorkDir, task.StateDir, task.NotesDir), r.Executable, args...)
	cmd.Dir = task.WorkDir
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.Env = append(baseEnv, "HOME="+home, "GEMINI_CLI_HOME="+home)
	cmd.Stdout = output
	stderr := &harness.BoundedCapture{Max: maxOutputBytes}
	cmd.Stderr = io.MultiWriter(diagnostics, stderr)
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
	runErr := harness.RunStarted(cmd, task.Started)

	// The session ID is in the JSON even when the turn fails, so it is kept and a later Resume can continue it.
	result, parseErr := parseOutput(output.String())
	if parseErr == nil && result.SessionID == session && !task.Resume {
		if err := harness.WriteStateFile(filepath.Join(task.StateDir, sessionFile), []byte(session+"\n")); err != nil {
			return harness.Reply{}, err
		}
	}
	if strings.Contains(diagnostics.String(), skippedSystemSettings) {
		return harness.Reply{}, errors.New("Gemini system settings were not loaded")
	}
	if runErr != nil && ctx.Err() != nil {
		return harness.Reply{}, ctx.Err()
	}
	if (runErr != nil || result.Error != nil) && isQuotaExhausted(runError(result, stderr.String(), session)) {
		return harness.Reply{}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
	}
	if runErr != nil {
		return harness.Reply{}, errors.New("Gemini did not complete successfully")
	}
	if parseErr != nil {
		return harness.Reply{}, errors.New("Gemini did not report a result")
	}
	if result.Error != nil {
		return harness.Reply{}, errors.New("Gemini reported an error")
	}
	reply, truncated := terminalText(result.Response, task.ReplyLimit)
	if reply == "" {
		return harness.Reply{}, errors.New("Gemini returned an empty reply")
	}
	return harness.Reply{Text: reply, Truncated: truncated}, nil
}

// session returns the session ID for this turn: a new one for a Thread's first
// turn, or the one stored for the Thread when Resume is set.
func (r Runner) session(task harness.Task) (string, error) {
	if task.Resume {
		id, err := storedSession(task.StateDir)
		if err != nil {
			return "", fmt.Errorf("retained Gemini %w", harness.ErrSessionUnavailable)
		}
		return id, nil
	}
	return newSessionID()
}

// Validate makes one tool-free, unsaved request. Like the other harnesses, a
// failure leaves the Worker only as a fixed reason; Gemini output is never kept.
func (r Runner) Validate(ctx context.Context, provider string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if provider != Provider {
		return harness.ValidationError{Reason: harness.ReasonUnknownProvider}
	}
	if r.Model == "" {
		return errors.New("model required")
	}
	if err := r.checkChoice(); err != nil {
		return err
	}
	if r.key() == "" {
		return harness.ValidationError{Reason: harness.ReasonCredentialsUnavailable}
	}
	baseEnv, err := r.environment()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	session, err := newSessionID()
	if err != nil {
		return errors.New("validation unavailable")
	}
	args := []string{"--model", r.Model, "--approval-mode", "yolo", "--output-format", "json", "--session-id", session, "-p", ""}
	output := &harness.BoundedCapture{Max: maxOutputBytes}
	diagnostics := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	cmd := r.Sandbox.Command(ctx, r.job(dir, dir), r.Executable, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("Reply only OK.")
	cmd.Env = append(baseEnv, "HOME="+dir, "GEMINI_CLI_HOME="+dir)
	cmd.Stdout = output
	cmd.Stderr = diagnostics
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	if strings.Contains(diagnostics.String(), skippedSystemSettings) {
		return errors.New("Gemini system settings were not loaded")
	}
	text := output.String()
	if result, perr := parseOutput(text); perr == nil && result.Error == nil {
		if reply, _ := terminalText(result.Response, maxDiagnosticBytes); runErr == nil && reply != "" {
			return nil
		}
		text = "" // It is the model's answer.
	}
	return harness.ValidationError{Reason: classifyFailure(text+diagnostics.String(), errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// CredentialsReady reports whether the Worker's environment has a Gemini API
// key. Each run gets only the key the browser saved, or this one.
func CredentialsReady() bool {
	return os.Getenv("GEMINI_API_KEY") != ""
}

// checkChoice rejects a model that is not a bounded choice. The model is passed
// as an argument, so a value such as "--flag" must never reach Gemini.
func (r Runner) checkChoice() error {
	if r.Model == "" || !harness.ValidChoice(r.Model) {
		return errors.New("invalid Gemini model")
	}
	if r.SystemSettings == "" {
		return errors.New("Gemini system settings are not configured")
	}
	return checkSystemSettings(r.SystemSettings, r.settingsOwner)
}

// checkSystemSettings requires path to be a regular file, not a symlink, owned by
// owner and not writable by group or others. Gemini CLI applies the same rule to
// the file and its parent directories and skips the file with a warning, but a
// missing file is silent, so this runs before the CLI does.
func checkSystemSettings(path string, owner int) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errSystemSettingsUntrusted
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != owner || info.Mode().Perm()&0o022 != 0 {
		return errSystemSettingsUntrusted
	}
	return nil
}

// environment passes Gemini only what it needs: its switches, the key, and the
// base URL, which is always set so that no environment file can choose it.
// Telemetry, update checks and usage statistics are off, the workspace is
// trusted so headless mode can run, and the system settings file is the one the
// CLI reads last. The routing variables are blank, except those ExtraEnv sets;
// ExtraEnv comes first, so the rest take precedence. The caller adds the
// private HOME and Gemini config directory.
func (r Runner) environment() ([]string, error) {
	if r.key() == "" {
		return nil, errors.New("Gemini API key is not configured")
	}
	base := OfficialBaseURL
	if r.BaseURL != "" {
		if err := checkBaseURL(r.BaseURL); err != nil {
			return nil, err
		}
		base = r.BaseURL
	}
	env := append(slices.Clone(r.ExtraEnv),
		"PATH="+os.Getenv("PATH"),
		"GEMINI_CLI_TRUST_WORKSPACE=true",
		"GEMINI_CLI_SYSTEM_SETTINGS_PATH="+r.SystemSettings,
		"GEMINI_TELEMETRY_ENABLED=false",
		"GEMINI_API_KEY="+r.key(),
		"GOOGLE_GEMINI_BASE_URL="+base,
	)
	for _, name := range routingVariables {
		if !slices.ContainsFunc(r.ExtraEnv, func(entry string) bool { return strings.HasPrefix(entry, name+"=") }) {
			env = append(env, name+"=")
		}
	}
	return env, nil
}

// checkBaseURL accepts only an http or https origin with no characters that
// could break out of the environment value.
func checkBaseURL(base string) error {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.ContainsAny(base, "\"\\ \t\r\n") {
		return errors.New("invalid Gemini base URL")
	}
	return nil
}

func (r Runner) key() string {
	if r.APIKey != "" {
		return r.APIKey
	}
	return os.Getenv("GEMINI_API_KEY")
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

// newSessionID returns a random version 4 UUID, which Gemini CLI accepts with --session-id.
func newSessionID() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func storedSession(stateDir string) (string, error) {
	data, err := harness.ReadAgentFile(stateDir, sessionFile, 1<<10)
	id := strings.TrimSpace(string(data))
	if err != nil || !sessionIDPattern.MatchString(id) {
		return "", errors.New("retained Gemini session is unavailable")
	}
	return id, nil
}

// output is the single JSON object `gemini --output-format json` prints.
type output struct {
	SessionID string `json:"session_id"`
	Response  string `json:"response"`
	Error     *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func parseOutput(text string) (output, error) {
	var out output
	err := json.Unmarshal([]byte(text), &out)
	return out, err
}

// runError returns the error that ended a run. Gemini CLI prints it as the same JSON, on stdout or as the last error on
// stderr, where messages with a tool's output can come before it. It reports a tool's own failure the same way.
func runError(result output, stderr, session string) string {
	if result.Error == nil {
		const mark = "[ERROR] {"
		start := strings.LastIndex(stderr, mark)
		if start < 0 {
			return ""
		}
		result = output{}
		err := json.NewDecoder(strings.NewReader(stderr[start+len(mark)-1:])).Decode(&result)
		if err != nil || result.Error == nil || result.SessionID != session {
			return ""
		}
	}
	if strings.HasPrefix(result.Error.Message, "Error executing tool ") {
		return ""
	}
	return result.Error.Type + " " + result.Error.Message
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
	authRejected = regexp.MustCompile(`\b40[13]\b`)
	modelMissing = regexp.MustCompile(`\b404\b`)
	spendingCap  = regexp.MustCompile(`\b(spending|spend)\s+cap\b`)
)

// classifyFailure maps Gemini diagnostics to the shared fixed reasons.
func classifyFailure(text string, timedOut bool) string {
	text = strings.ToLower(text)
	switch {
	case timedOut:
		return harness.ReasonTimeout
	case isQuotaExhausted(text):
		return harness.ReasonQuotaExhausted
	case containsAny(text, "must specify the gemini_api_key", "api key is missing", "no api key"):
		return harness.ReasonCredentialsUnavailable
	case containsAny(text, "api key not valid", "unauthenticated", "permission_denied", "permission denied") || authRejected.MatchString(text):
		return harness.ReasonAuthenticationRejected
	case containsAny(text, "not_found", "is not found", "model not found") || modelMissing.MatchString(text):
		return harness.ReasonModelUnavailable
	case containsAny(text, "econnrefused", "enotfound", "fetch failed", "unable to connect", "network error", "connection refused"):
		return harness.ReasonProviderUnreachable
	}
	return harness.ReasonUnknown
}

func isQuotaExhausted(text string) bool {
	text = strings.ToLower(text)
	if containsAny(text, "model_capacity_exhausted", "model_capacity_exceeded") || harness.ZeroLimit(text) {
		return false
	}
	return containsAny(text,
		"you have exhausted your daily quota",
		"quota_exhausted",
		"insufficient_g1_credits_balance",
	) || spendingCap.MatchString(text) || containsAny(text, "exhausted your capacity", "terminalquotaerror") && !harness.ShortLimit(text)
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
