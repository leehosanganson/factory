package harness

import (
	"context"
	"errors"
	"io"
	"regexp"
	"sync"
)

// ErrSessionUnavailable reports that a resumed Task found no usable retained
// session. Adapters wrap it; callers test it with errors.Is.
var ErrSessionUnavailable = errors.New("session is unavailable")

// Runner executes a task in its assigned workspace, with optional retained state.
type Runner interface {
	Run(context.Context, Task) (Reply, error)
}

var ErrTextOnlyUnsupported = errors.New("agent cannot run without tools")

// OwnProvider is the one provider an adapter's program works with, or "" when it has a choice of several. The program
// then uses it also when no model is chosen.
func OwnProvider(adapter string) string {
	switch adapter {
	case "claude":
		return "anthropic"
	case "codex":
		return "openai"
	}
	return ""
}

func SupportsTextOnly(adapter string) bool { return adapter == "pi" || adapter == "claude" }

// SupportsLiveNotes reports whether an adapter can resume its session after a stop, so steer notes
// can interrupt a running turn and continue it. Gemini cannot resume, so its runs take no live notes.
func SupportsLiveNotes(adapter string) bool {
	switch adapter {
	case "pi", "a2a-pi", "claude", "codex", "opencode":
		return true
	}
	return false
}

type Task struct {
	OnStep func(code string)
	Usage  *UsageLog
	// TextOnly requires a fresh, unsaved session without tools.
	TextOnly bool
	WorkDir  string
	StateDir string
	// NotesDir, when set, is a folder outside WorkDir and StateDir that the agent may read. The host sandbox mounts it
	// read-only, and an adapter whose agent keeps to WorkDir by itself must name it.
	NotesDir string
	// HandInDir, when set, is a folder in StateDir that the agent may write to. An adapter whose agent keeps to WorkDir
	// by itself must name it.
	HandInDir string
	Prompt    string
	// FreshHistory is fitted ticket context for a new session only, never a resumed turn.
	FreshHistory string
	ReplyLimit   int
	Resume       bool
	// Started, when set, is called once the agent process has started with this task's prompt.
	// A live steer note is acknowledged only after it, and RunCounted takes a failed try without it as one that used nothing.
	Started func()
	// Log receives the agent's diagnostic output (its standard error). Nil
	// discards it.
	Log io.Writer
}

var choicePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

// ValidChoice reports whether id is a bounded provider or model ID, not a URL
// or command. Adapters check it before passing a choice as an argument.
func ValidChoice(id string) bool { return choicePattern.MatchString(id) }

type Reply struct {
	Text      string
	Truncated bool
}

// Failure reasons are the only model-check details that leave the Worker.
const (
	ReasonUnknownProvider        = "unknown_provider"
	ReasonCredentialsUnavailable = "credentials_unavailable"
	ReasonAuthenticationRejected = "authentication_rejected"
	ReasonModelUnavailable       = "model_unavailable"
	ReasonProviderUnreachable    = "provider_unreachable"
	ReasonQuotaExhausted         = "quota_exhausted"
	ReasonProgramMissing         = "program_missing"
	ReasonTimeout                = "timeout"
	ReasonUnknown                = "unknown"
)

// ValidationError carries only a fixed reason. Harness output is never retained.
type ValidationError struct{ Reason string }

func (ValidationError) Error() string { return "model connection validation failed" }

var shortLimit = regexp.MustCompile(`(?i)per[ _-]?(?:minute|second)|\b(?:retry|try again) (?:in|after) \d{1,2}(?:\.\d+)?\s*s`)

// ShortLimit reports whether a service's message is about a limit that passes within a minute or so, not a used-up plan.
func ShortLimit(text string) bool { return shortLimit.MatchString(text) }

var zeroLimit = regexp.MustCompile(`(?i)limit:\s*0(?:[^\d.]|$)`)

// ZeroLimit reports whether a service's message names a limit of zero: the plan never included the model.
func ZeroLimit(text string) bool { return zeroLimit.MatchString(text) }

// BoundedCapture keeps the first Max bytes written and discards the rest
// without failing the child process.
type BoundedCapture struct {
	Max int
	mu  sync.Mutex
	buf []byte
}

func (c *BoundedCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.Max - len(c.buf); room > 0 {
		c.buf = append(c.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (c *BoundedCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.buf)
}

// RunStarted runs cmd like its Run method and calls started once the process has started.
func RunStarted(cmd interface {
	Start() error
	Wait() error
}, started func()) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	if started != nil {
		started()
	}
	return cmd.Wait()
}
