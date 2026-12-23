package a2api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
)

type runnerFunc func(context.Context, harness.Task) (harness.Reply, error)

func (f runnerFunc) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	return f(ctx, task)
}

func TestRunnerPreservesTaskAndBoundedReply(t *testing.T) {
	task := harness.Task{Prompt: "implement the specification", WorkDir: "/private/work", StateDir: "/private/state", Resume: true, ReplyLimit: 128}
	calls := 0
	native := runnerFunc(func(ctx context.Context, got harness.Task) (harness.Reply, error) {
		calls++
		if got.Prompt != task.Prompt || got.WorkDir != task.WorkDir || got.StateDir != task.StateDir || got.Resume != task.Resume || got.ReplyLimit != task.ReplyLimit {
			t.Errorf("task=%+v", got)
		}
		return harness.Reply{Text: "safe reply", Truncated: true}, nil
	})
	reply, err := (Runner{Native: native}).Run(context.Background(), task)
	if err != nil || reply.Text != "safe reply" || !reply.Truncated || calls != 1 {
		t.Fatalf("reply=%+v calls=%d err=%v", reply, calls, err)
	}
}

func TestRunnerRejectsOversizedReplyAndDoesNotReplay(t *testing.T) {
	calls := 0
	native := runnerFunc(func(context.Context, harness.Task) (harness.Reply, error) {
		calls++
		return harness.Reply{Text: "too large"}, nil
	})
	reply, err := (Runner{Native: native}).Run(context.Background(), harness.Task{Prompt: "task", ReplyLimit: 2})
	if err == nil || reply.Text != "" || calls != 1 {
		t.Fatalf("reply=%+v calls=%d err=%v", reply, calls, err)
	}
}

func TestRunnerSaysThatTheSessionIsGoneAndNothingElse(t *testing.T) {
	native := runnerFunc(func(context.Context, harness.Task) (harness.Reply, error) {
		return harness.Reply{}, fmt.Errorf("private/path: %w", harness.ErrSessionUnavailable)
	})
	_, err := (Runner{Native: native}).Run(context.Background(), harness.Task{Prompt: "task", Resume: true, ReplyLimit: 128})
	if !errors.Is(err, harness.ErrSessionUnavailable) || strings.Contains(err.Error(), "private") {
		t.Fatalf("error=%v, want only that the session is gone", err)
	}
}

func TestRunnerCancellationWaitsForNativeExit(t *testing.T) {
	started := make(chan struct{})
	exited := make(chan struct{})
	native := runnerFunc(func(ctx context.Context, task harness.Task) (harness.Reply, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(30 * time.Millisecond)
		close(exited)
		return harness.Reply{}, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := (Runner{Native: native}).Run(ctx, harness.Task{Prompt: "task", ReplyLimit: 128})
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("startup failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("native did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error=%v", err)
		}
		select {
		case <-exited:
		default:
			t.Fatal("cancellation returned before native exit")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not finish")
	}
}
