package sandbox_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/sandbox"
)

var testJob = sandbox.Job{ID: testJobID, Generation: 3}

func TestRunRoundTripsFakeJob(t *testing.T) {
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "question.txt"), "what is 6*7?", 0o644)
	fake := &sandbox.Fake{Root: t.TempDir(), Harness: func(ctx context.Context, job sandbox.Job, workDir, resultDir string) error {
		if !reflect.DeepEqual(job, testJob) {
			t.Errorf("harness got job %+v, want %+v", job, testJob)
		}
		if workDir == project {
			t.Errorf("harness ran in the project folder instead of its own snapshot")
		}
		question, err := os.ReadFile(filepath.Join(workDir, "question.txt"))
		if err != nil {
			return err
		}
		mustWrite(t, filepath.Join(resultDir, "patch", "changes.diff"), "+42\n", 0o644)
		mustWrite(t, filepath.Join(resultDir, "logs", "run.log"), "read: "+string(question), 0o644)
		return nil
	}}
	staging := t.TempDir()
	bundle, err := sandbox.Run(context.Background(), fake, testJob, treeFiles(t, project), staging)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(bundle.Files) != 2 || bundle.Files[0].Path != "logs/run.log" || bundle.Files[1].Path != "patch/changes.diff" {
		t.Fatalf("result files = %+v", bundle.Files)
	}
	if got, err := os.ReadFile(filepath.Join(bundle.Dir, "logs", "run.log")); err != nil || string(got) != "read: what is 6*7?" {
		t.Fatalf("returned log = %q, %v", got, err)
	}
	assertEmptyDir(t, fake.Root)
}

func TestRunReturnsHarnessFailureAndCleansUp(t *testing.T) {
	failure := errors.New("harness failed")
	fake := &sandbox.Fake{Root: t.TempDir(), Harness: func(context.Context, sandbox.Job, string, string) error { return failure }}
	staging := t.TempDir()
	if _, err := sandbox.Run(context.Background(), fake, testJob, nil, staging); !errors.Is(err, failure) {
		t.Fatalf("Run error = %v, want %v", err, failure)
	}
	assertEmptyDir(t, fake.Root)
	assertEmptyDir(t, staging)
}

func TestRunRejectsSymlinkResultAndCleansUp(t *testing.T) {
	fake := &sandbox.Fake{Root: t.TempDir(), Harness: func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		if err := os.MkdirAll(filepath.Join(resultDir, "logs"), 0o700); err != nil {
			return err
		}
		return os.Symlink("/etc/passwd", filepath.Join(resultDir, "logs", "run.log"))
	}}
	staging := t.TempDir()
	if _, err := sandbox.Run(context.Background(), fake, testJob, nil, staging); !errors.Is(err, sandbox.ErrUnsafe) {
		t.Fatalf("Run error = %v, want %v", err, sandbox.ErrUnsafe)
	}
	assertEmptyDir(t, fake.Root)
	assertEmptyDir(t, staging)
}

func TestRunRefusesUnsafeSnapshotBeforeStarting(t *testing.T) {
	project := t.TempDir()
	if err := os.Symlink("/etc/passwd", filepath.Join(project, "secret")); err != nil {
		t.Fatal(err)
	}
	fake := &sandbox.Fake{Root: t.TempDir(), Harness: func(context.Context, sandbox.Job, string, string) error {
		t.Error("harness ran with an unsafe snapshot")
		return nil
	}}
	snapshot := []sandbox.SourceFile{{Name: "secret", Path: filepath.Join(project, "secret")}}
	if _, err := sandbox.Run(context.Background(), fake, testJob, snapshot, t.TempDir()); !errors.Is(err, sandbox.ErrUnsafe) {
		t.Fatalf("Run error = %v, want %v", err, sandbox.ErrUnsafe)
	}
	assertEmptyDir(t, fake.Root)
}

func TestValidationReasonAcceptsQuotaExhausted(t *testing.T) {
	if got := sandbox.ValidationReason(harness.ValidationError{Reason: harness.ReasonQuotaExhausted}); got != harness.ReasonQuotaExhausted {
		t.Fatalf("ValidationReason = %q, want %q", got, harness.ReasonQuotaExhausted)
	}
}

func treeFiles(t *testing.T, root string) []sandbox.SourceFile {
	t.Helper()
	files, err := sandbox.TreeFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func blockingFake(t *testing.T, started chan<- struct{}, stopped chan<- error) *sandbox.Fake {
	return &sandbox.Fake{Root: t.TempDir(), Harness: func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
		mustWrite(t, filepath.Join(resultDir, "logs", "partial.log"), "half", 0o644)
		close(started)
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}}
}

func snapshotFrame(t *testing.T) *bytes.Buffer {
	t.Helper()
	var frame bytes.Buffer
	header := sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: testJob.ID, Generation: testJob.Generation}
	if err := sandbox.WriteBundle(&frame, header, t.TempDir(), sandbox.SnapshotLimits()); err != nil {
		t.Fatal(err)
	}
	return &frame
}

func TestCancelStopsRunAndCleanupRemovesSandbox(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan error, 1)
	fake := blockingFake(t, started, stopped)
	handle, err := fake.Start(context.Background(), testJob, snapshotFrame(t))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-started
	handle.Cancel()
	handle.Cancel()
	select {
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("harness context ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Cancel did not stop the harness")
	}
	if stream, err := handle.Wait(context.Background()); !errors.Is(err, sandbox.ErrCanceled) || stream != nil {
		t.Fatalf("Wait after Cancel = %v, %v; want no result and %v", stream, err, sandbox.ErrCanceled)
	}
	if err := handle.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if err := handle.Cleanup(); err != nil {
		t.Fatalf("second Cleanup: %v", err)
	}
	assertEmptyDir(t, fake.Root)
}

func TestCleanupStopsARunningSandbox(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan error, 1)
	fake := blockingFake(t, started, stopped)
	handle, err := fake.Start(context.Background(), testJob, snapshotFrame(t))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-started
	if err := handle.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatalf("harness context ended with %v", err)
	}
	assertEmptyDir(t, fake.Root)
}

func TestRunStopsAndCleansUpWhenContextEnds(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan error, 1)
	fake := blockingFake(t, started, stopped)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	staging := t.TempDir()
	if _, err := sandbox.Run(ctx, fake, testJob, nil, staging); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want %v", err, context.Canceled)
	}
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatalf("harness context ended with %v", err)
	}
	assertEmptyDir(t, fake.Root)
	assertEmptyDir(t, staging)
}

type startOnly func(io.Reader) (sandbox.Handle, error)

func (s startOnly) Start(_ context.Context, _ sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	return s(snapshot)
}

func TestRunReportsStartFailureWithoutWaitingForTheSnapshot(t *testing.T) {
	refused := errors.New("no capacity")
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "big.bin"), string(bytes.Repeat([]byte("x"), 1<<20)), 0o644)
	sb := startOnly(func(io.Reader) (sandbox.Handle, error) { return nil, refused })
	if _, err := sandbox.Run(context.Background(), sb, testJob, treeFiles(t, project), t.TempDir()); !errors.Is(err, refused) {
		t.Fatalf("Run error = %v, want %v", err, refused)
	}
}

func TestRunFailsWhenStartLeavesSnapshotUnread(t *testing.T) {
	fake := &sandbox.Fake{Root: t.TempDir(), Harness: func(context.Context, sandbox.Job, string, string) error { return nil }}
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "big.bin"), string(bytes.Repeat([]byte("x"), 1<<20)), 0o644)
	var started sandbox.Handle
	sb := startOnly(func(snapshot io.Reader) (sandbox.Handle, error) {
		var err error
		started, err = fake.Start(context.Background(), testJob, snapshotFrame(t))
		return started, err
	})
	if _, err := sandbox.Run(context.Background(), sb, testJob, treeFiles(t, project), t.TempDir()); err == nil || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Run error = %v, want an unread-snapshot failure", err)
	}
	assertEmptyDir(t, fake.Root)
}

func TestStopDuringTheStartEndsItWithoutLostWork(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	_, err := sandbox.RunStoppable(context.Background(), stop, time.Minute, slowStart{}, testJob, nil, t.TempDir())
	if !errors.Is(err, context.Canceled) || errors.Is(err, sandbox.ErrWorkLost) {
		t.Fatalf("error = %v, want a canceled start and no lost work", err)
	}
}

// slowStart is a sandbox whose start ends only with its context.
type slowStart struct{}

func (slowStart) Start(ctx context.Context, _ sandbox.Job, _ io.Reader) (sandbox.Handle, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
