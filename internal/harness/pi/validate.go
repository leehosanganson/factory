package pi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
)

const (
	maxDiagnosticBytes = 16 << 10
	maxModelListBytes  = 64 << 10
)

// Validate makes one tool-free, ephemeral model request. Diagnostics never leave
// the Worker; a failure is reported only as a fixed ValidationError reason. Without
// a provider and model it checks the model Pi uses by itself, with the extensions
// a run has too, because one of them can provide that model.
func (r Runner) Validate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"-p", "--no-session", "--no-tools", "--no-skills", "--no-mcp", "--no-prompt-templates"}
	switch {
	case r.Provider != "" && r.Model != "":
		args = append(args, "--no-extensions", "--provider", r.Provider, "--model", r.Model, "--thinking", "off")
	case r.Provider != "" || r.Model != "":
		return errors.New("a provider and model belong together")
	}
	output := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	err := runPi(ctx, r.Sandbox, r.Executable, r.ExtraEnv, io.Discard, output, append(args, "Reply only OK.")...)
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return harness.ValidationError{Reason: classifyFailure(output.String(), errors.Is(ctx.Err(), context.DeadlineExceeded))}
}

// ListModels reads Pi's local model catalog and returns its raw table. It makes no provider request.
func ListModels(ctx context.Context, sb *hostsandbox.Sandbox, executable string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output := &harness.BoundedCapture{Max: maxModelListBytes}
	if err := runPi(ctx, sb, executable, nil, output, output, "--list-models"); err != nil {
		return "", errors.New("model list unavailable")
	}
	return output.String(), nil
}

// environment passes Pi only its PATH, HOME, and agent directory, after any
// extra variables, so these take precedence.
func environment(extra []string) []string {
	return append(slices.Clone(extra), "PATH="+os.Getenv("PATH"), "HOME="+os.Getenv("HOME"), "PI_CODING_AGENT_DIR="+os.Getenv("PI_CODING_AGENT_DIR"))
}

// runPi executes Pi from an empty scratch directory with a minimal environment.
func runPi(ctx context.Context, sb *hostsandbox.Sandbox, executable string, extraEnv []string, stdout, stderr io.Writer, args ...string) error {
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	cmd := sb.Command(ctx, hostsandbox.Job{WorkDir: dir, StateDir: dir, ReadOnly: loginPaths(), Executable: executable}, executable, args...)
	cmd.Dir = dir
	cmd.Env = environment(extraEnv)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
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

var (
	authRejectedStatus = regexp.MustCompile(`\b40[13]\b`)
	modelMissingStatus = regexp.MustCompile(`\b404\b`)
	allowanceReached   = regexp.MustCompile(`reached (?:your monthly|today's) [^\n]*?(?:allowance|limit)`)
	quotaExceeded      = regexp.MustCompile(`(?:^|[^a-z0-9_])quota exceeded\b`)
)

// classifyFailure maps Pi diagnostics to a fixed reason. Order favors the most specific cause.
func classifyFailure(output string, timedOut bool) string {
	text := strings.ToLower(output)
	switch {
	case timedOut || strings.Contains(text, "context deadline"):
		return harness.ReasonTimeout
	case isQuotaExhausted(output):
		return harness.ReasonQuotaExhausted
	case strings.Contains(text, "failed to resolve api key"):
		return harness.ReasonCredentialsUnavailable
	case strings.Contains(text, "unknown provider"):
		return harness.ReasonUnknownProvider
	case authRejectedStatus.MatchString(text) || containsAny(text, "unauthorized", "invalid api key", "invalid_api_key"):
		return harness.ReasonAuthenticationRejected
	case containsAny(text, "model not found", "does not exist", "not found for provider") || modelMissingStatus.MatchString(text):
		return harness.ReasonModelUnavailable
	case containsAny(text, "enotfound", "econnrefused", "etimedout", "fetch failed", "network"):
		return harness.ReasonProviderUnreachable
	}
	return harness.ReasonUnknown
}

func isQuotaExhausted(text string) bool {
	text = strings.ToLower(text)
	if containsAny(text,
		"you have hit your chatgpt usage limit",
		"usage_limit_reached",
		"insufficient_quota",
		"out of budget",
		"gousagelimiterror",
		"freeusagelimiterror",
		"monthly usage limit reached",
		"subscription_sharing_usage_limit_exceeded",
		"subscription_sharing_workplace_individual_usage_limit_exceeded",
		"monthly google ai ultra allowance reached",
		"credit balance is too low",
		"credit balance too low",
	) {
		return true
	}
	return allowanceReached.MatchString(text) || quotaExceeded.MatchString(text) && !strings.Contains(text, "token_quota_exceeded") && !harness.ShortLimit(text) && !harness.ZeroLimit(text)
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// CredentialsReady reports whether Pi's private auth.json holds at least one
// credential. It checks shape only and never returns secret values.
func CredentialsReady() bool {
	path := filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "auth.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() <= 2 || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	var credentials map[string]json.RawMessage
	return err == nil && json.Unmarshal(data, &credentials) == nil && len(credentials) > 0
}
