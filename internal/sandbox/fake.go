package sandbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// HarnessFunc stands in for an agent inside a Fake sandbox. It reads the
// snapshot in workDir and writes its result under resultDir, one directory per
// ResultKind.
type HarnessFunc func(ctx context.Context, job Job, workDir, resultDir string) error

// Fake is an in-process Sandbox for tests. It isolates nothing: it gives each
// run its own directory under Root and runs Harness in a goroutine, using the
// same frames a real backend would.
type Fake struct {
	Root    string
	Harness HarnessFunc
}

func (f *Fake) Start(ctx context.Context, job Job, snapshot io.Reader) (Handle, error) {
	if f.Harness == nil || !filepath.IsAbs(f.Root) {
		return nil, errors.New("fake sandbox needs an absolute Root and a Harness")
	}
	dir, err := os.MkdirTemp(f.Root, "sandbox-")
	if err != nil {
		return nil, err
	}
	input, err := ReadBundle(snapshot, Header{Kind: FrameSnapshot, JobID: job.ID, Generation: job.Generation}, SnapshotLimits(), dir)
	resultDir := filepath.Join(dir, "result")
	if err == nil {
		err = os.Mkdir(resultDir, 0o700)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	// Stop ends the harness's context and keeps its result; Cancel does not.
	runCtx, stop := context.WithCancel(context.Background())
	handle := &fakeHandle{dir: dir, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(handle.done)
		err := f.Harness(runCtx, job, input.Dir, resultDir)
		if err == nil && !handle.canceled.Load() {
			var frame bytes.Buffer
			err = WriteBundle(&frame, Header{Kind: FrameResult, JobID: job.ID, Generation: job.Generation}, resultDir, ResultLimits())
			handle.result = frame.Bytes()
		}
		if handle.canceled.Load() {
			err = ErrCanceled
		}
		handle.err = err
	}()
	return handle, nil
}

type fakeHandle struct {
	dir      string
	stop     context.CancelFunc
	canceled atomic.Bool
	done     chan struct{}
	result   []byte
	err      error
	cleanup  sync.Mutex
}

func (h *fakeHandle) Wait(ctx context.Context) (io.ReadCloser, error) {
	select {
	case <-h.done:
	case <-ctx.Done():
		h.Cancel()
		<-h.done
		return nil, ctx.Err()
	}
	if h.err != nil {
		return nil, h.err
	}
	return io.NopCloser(bytes.NewReader(h.result)), nil
}

func (h *fakeHandle) Stop() { h.stop() }

func (h *fakeHandle) Cancel() {
	h.canceled.Store(true)
	h.stop()
}

func (h *fakeHandle) Cleanup() error {
	h.Cancel()
	<-h.done
	h.cleanup.Lock()
	defer h.cleanup.Unlock()
	return os.RemoveAll(h.dir)
}
