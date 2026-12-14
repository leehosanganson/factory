// Package sandbox defines how a worker runs one job attempt in its own
// sandbox: the project goes in as a snapshot frame and the result comes back
// as a frame that the worker validates as untrusted input.
//
// The remote worker uses it when its sandbox is enabled. See
// docs/roadmap/docker-sandbox-execution.md.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// ErrCanceled reports a run stopped by Cancel, Cleanup, or its context.
var ErrCanceled = errors.New("sandbox run canceled")

// Job is the job context a sandbox receives. It never carries provider
// credentials: the most it holds is an attempt-scoped gateway token and the
// names of an operator login. The prompt is not here: it travels inside the
// snapshot, in JobDir, because a backend may expose a job's fields on a
// command line or in an environment.
type Job struct {
	ID         string
	Generation int64
	// Gateway is how the run reaches the model gateway. It is empty for a run
	// without model access.
	Gateway GatewayAccess
	// LoginEnv, when set, names the variables of the operator's own login,
	// which the backend copies by name from the worker's environment into the
	// sandbox. The run then reaches the gateway only as an HTTPS proxy whose
	// tunnels the gateway's grant for this attempt allows; see ValidateLogin.
	LoginEnv []string
}

// GatewayAccess is a run's way to the model gateway: the attempt's network,
// the gateway's URL on it, and a token issued for this one attempt. The token
// is not a provider key; it works only through the gateway, until the attempt
// ends, and within the attempt's budget.
type GatewayAccess struct {
	// Network is the attempt's own Docker network, from Docker.CreateNetwork:
	// internal, with no host address, and joined only by the gateway.
	Network string
	URL     string
	Token   string
}

// Sandbox starts isolated runs. Each Start creates a new sandbox for one
// attempt; nothing is shared between runs.
type Sandbox interface {
	// Start creates the sandbox and reads the whole snapshot frame from
	// snapshot before it returns, so the caller may close snapshot afterwards.
	// ctx bounds only the start; the run itself is stopped through the Handle.
	Start(ctx context.Context, job Job, snapshot io.Reader) (Handle, error)
}

// Handle controls one started run. Every Handle must be cleaned up.
type Handle interface {
	// Wait blocks until the run ends. On success it returns the run's result
	// frame, which is untrusted: pass it to ReadBundle. If ctx ends first, Wait
	// stops the run as Cancel does and returns ctx's error.
	Wait(ctx context.Context) (io.ReadCloser, error)
	// Cancel asks the run to stop. It is safe to call more than once and from
	// another goroutine. Wait then returns ErrCanceled.
	Cancel()
	// Cleanup stops the run if it is still going and removes everything the
	// sandbox created. It is safe to call more than once.
	Cleanup() error
}

// Run sends snapshot into a new sandbox for job, waits for the run, and
// extracts its validated result into a new directory under stagingParent.
// The sandbox is always cleaned up; a cleanup failure fails the run and
// removes the extracted result.
func Run(ctx context.Context, sb Sandbox, job Job, snapshot []SourceFile, stagingParent string) (bundle Bundle, err error) {
	frame, writer := io.Pipe()
	written := make(chan error, 1)
	go func() {
		err := WriteFiles(writer, Header{Kind: FrameSnapshot, JobID: job.ID, Generation: job.Generation}, snapshot, SnapshotLimits())
		writer.CloseWithError(err)
		written <- err
	}()
	handle, startErr := sb.Start(ctx, job, frame)
	// Start has read all it will read; closing ends a writer it left waiting.
	frame.Close()
	writeErr := <-written
	if handle != nil {
		defer func() {
			if cleanupErr := handle.Cleanup(); cleanupErr != nil && err == nil {
				_ = os.RemoveAll(bundle.Dir)
				bundle, err = Bundle{}, cleanupErr
			}
		}()
	}
	// A snapshot the writer refused explains a failed Start better than the
	// read error Start saw. A closed pipe only means Start stopped reading.
	if writeErr != nil && !errors.Is(writeErr, io.ErrClosedPipe) {
		return Bundle{}, writeErr
	}
	if startErr != nil {
		return Bundle{}, startErr
	}
	if handle == nil {
		return Bundle{}, errors.New("sandbox started without a handle")
	}
	if writeErr != nil {
		return Bundle{}, fmt.Errorf("sandbox did not read the whole snapshot: %w", writeErr)
	}
	result, err := handle.Wait(ctx)
	if err != nil {
		return Bundle{}, err
	}
	defer result.Close()
	return ReadBundle(result, Header{Kind: FrameResult, JobID: job.ID, Generation: job.Generation}, ResultLimits(), stagingParent)
}
