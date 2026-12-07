package pi

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Failure reasons are the only validation details that leave the Worker.
const (
	ReasonUnknownProvider        = "unknown_provider"
	ReasonCredentialsUnavailable = "credentials_unavailable"
	ReasonAuthenticationRejected = "authentication_rejected"
	ReasonModelUnavailable       = "model_unavailable"
	ReasonProviderUnreachable    = "provider_unreachable"
	ReasonTimeout                = "timeout"
	ReasonUnknown                = "unknown"
)

const (
	maxDiagnosticBytes = 16 << 10
	maxModelListBytes  = 64 << 10
)

// ValidationError carries only a fixed reason. Pi output is never retained.
type ValidationError struct{ Reason string }

func (ValidationError) Error() string { return "model connection validation failed" }

// Validate makes one tool-free, ephemeral model request. Diagnostics never leave
// the Worker; a failure is reported only as a fixed ValidationError reason.
func (r Runner) Validate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if r.Provider == "" || r.Model == "" {
		return errors.New("provider and model required")
	}
	output := &boundedCapture{max: maxDiagnosticBytes}
	err := runPi(ctx, r.Executable, output, "-p", "--no-session", "--no-tools", "--no-extensions", "--no-skills", "--no-mcp", "--no-prompt-templates", "--provider", r.Provider, "--model", r.Model, "--thinking", "off", "Reply only OK.")
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return ValidationError{Reason: classifyFailure(output.String(), errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// ListModels reads Pi's local model catalog and returns its raw table. It makes no provider request.
func ListModels(ctx context.Context, executable string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output := &boundedCapture{max: maxModelListBytes}
	if err := runPi(ctx, executable, output, "--list-models"); err != nil {
		return "", errors.New("model list unavailable")
	}
	return output.String(), nil
}

// runPi executes Pi from an empty scratch directory with a minimal environment.
func runPi(ctx context.Context, executable string, output io.Writer, args ...string) error {
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "PI_CODING_AGENT_DIR=" + os.Getenv("PI_CODING_AGENT_DIR")}
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

// boundedCapture keeps the first max bytes written and discards the rest without failing the child.
type boundedCapture struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (c *boundedCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - len(c.buf); room > 0 {
		c.buf = append(c.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (c *boundedCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.buf)
}

var (
	authRejectedStatus = regexp.MustCompile(`\b40[13]\b`)
	modelMissingStatus = regexp.MustCompile(`\b404\b`)
)

// classifyFailure maps Pi diagnostics to a fixed reason. Order favors the most specific cause.
func classifyFailure(output string, timedOut bool) string {
	text := strings.ToLower(output)
	switch {
	case timedOut || strings.Contains(text, "context deadline"):
		return ReasonTimeout
	case strings.Contains(text, "failed to resolve api key"):
		return ReasonCredentialsUnavailable
	case strings.Contains(text, "unknown provider"):
		return ReasonUnknownProvider
	case authRejectedStatus.MatchString(text) || containsAny(text, "unauthorized", "invalid api key", "invalid_api_key"):
		return ReasonAuthenticationRejected
	case containsAny(text, "model not found", "does not exist", "not found for provider") || modelMissingStatus.MatchString(text):
		return ReasonModelUnavailable
	case containsAny(text, "enotfound", "econnrefused", "etimedout", "fetch failed", "network"):
		return ReasonProviderUnreachable
	}
	return ReasonUnknown
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
