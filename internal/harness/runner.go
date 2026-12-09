package harness

import (
	"context"
	"errors"
	"sync"
)

// ErrSessionUnavailable reports that a resumed Task found no usable retained
// session. Adapters wrap it; callers test it with errors.Is.
var ErrSessionUnavailable = errors.New("session is unavailable")

// Runner executes a task in its assigned workspace, with optional retained state.
type Runner interface {
	Run(context.Context, Task) (Reply, error)
}

type Task struct {
	WorkDir    string
	StateDir   string
	Prompt     string
	ReplyLimit int
	Resume     bool
}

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
	ReasonTimeout                = "timeout"
	ReasonUnknown                = "unknown"
)

// ValidationError carries only a fixed reason. Harness output is never retained.
type ValidationError struct{ Reason string }

func (ValidationError) Error() string { return "model connection validation failed" }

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
