package runtime

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

// scriptedRunner returns its outcomes in order and records each task it was given.
type scriptedRunner struct {
	outcomes []error
	tasks    []harness.Task
}

func (r *scriptedRunner) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	r.tasks = append(r.tasks, task)
	index := len(r.tasks) - 1
	if index >= len(r.outcomes) {
		return harness.Reply{}, fmt.Errorf("unexpected run %d", index)
	}
	if r.outcomes[index] != nil {
		return harness.Reply{}, r.outcomes[index]
	}
	return harness.Reply{Text: "done"}, nil
}

func TestRunHarnessTaskStartsFreshInRetainedWorktreeWhenSessionIsGone(t *testing.T) {
	missing := fmt.Errorf("retained Claude %w", harness.ErrSessionUnavailable)
	runner := &scriptedRunner{outcomes: []error{missing, nil}}
	task := harness.Task{WorkDir: "/work/tree", StateDir: "/state", Prompt: "next", Resume: true}

	reply, err := runHarnessTask(context.Background(), runner, task)
	if err != nil || reply.Text != "done" {
		t.Fatalf("fallback reply=%+v err=%v, want the fresh run's reply", reply, err)
	}
	if len(runner.tasks) != 2 {
		t.Fatalf("runs=%d, want one failed resume and one fresh run", len(runner.tasks))
	}
	fresh := runner.tasks[1]
	if fresh.Resume || fresh.WorkDir != task.WorkDir || fresh.StateDir != task.StateDir || fresh.Prompt != task.Prompt {
		t.Fatalf("fresh run task=%+v, want the same worktree and prompt without resume", fresh)
	}
}

func TestRunHarnessTaskRetriesOnlyOnceAndOnlyForMissingSessions(t *testing.T) {
	missing := fmt.Errorf("retained Pi %w", harness.ErrSessionUnavailable)
	failed := errors.New("provider failed")

	twice := &scriptedRunner{outcomes: []error{missing, missing, nil}}
	if _, err := runHarnessTask(context.Background(), twice, harness.Task{Resume: true}); !errors.Is(err, harness.ErrSessionUnavailable) || len(twice.tasks) != 2 {
		t.Fatalf("second missing session err=%v runs=%d, want error after one retry", err, len(twice.tasks))
	}

	other := &scriptedRunner{outcomes: []error{failed}}
	if _, err := runHarnessTask(context.Background(), other, harness.Task{Resume: true}); !errors.Is(err, failed) || len(other.tasks) != 1 {
		t.Fatalf("unrelated failure err=%v runs=%d, want no retry", err, len(other.tasks))
	}

	fresh := &scriptedRunner{outcomes: []error{missing}}
	if _, err := runHarnessTask(context.Background(), fresh, harness.Task{Resume: false}); !errors.Is(err, harness.ErrSessionUnavailable) || len(fresh.tasks) != 1 {
		t.Fatalf("non-resume session error err=%v runs=%d, want no retry", err, len(fresh.tasks))
	}
}
