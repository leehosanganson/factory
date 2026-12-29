package harness

import (
	"context"
	"errors"
	"testing"
)

type runnerFunc func(Task) (Reply, error)

func (f runnerFunc) Run(_ context.Context, task Task) (Reply, error) { return f(task) }

func TestRunCountedKnowsWhatEachTryUsed(t *testing.T) {
	failed := errors.New("failed")
	reports := func(task Task) (Reply, error) {
		task.Started()
		task.Usage.Add(Usage{Model: "actual", Input: new(int64(5))})
		return Reply{Text: "done"}, nil
	}
	for name, test := range map[string]struct {
		first runnerFunc
		want  int64 // 0 is unknown
	}{
		"never started":       {func(Task) (Reply, error) { return Reply{}, failed }, 5},
		"started and silent":  {func(task Task) (Reply, error) { task.Started(); return Reply{}, failed }, 0},
		"session gone late":   {func(task Task) (Reply, error) { task.Started(); return Reply{}, ErrSessionUnavailable }, 0},
		"answered, no start":  {func(Task) (Reply, error) { return Reply{Text: "done"}, nil }, 0},
		"runner cannot tell":  {func(task Task) (Reply, error) { task.Usage.Add(Usage{}); return Reply{}, failed }, 0},
		"started and reports": {reports, 10},
	} {
		t.Run(name, func(t *testing.T) {
			starts := 0
			task := Task{Usage: &UsageLog{}, Started: func() { starts++ }}
			_, _ = RunCounted(t.Context(), test.first, task)
			before := starts
			if _, err := RunCounted(t.Context(), runnerFunc(reports), task); err != nil || starts != before+1 {
				t.Fatalf("err=%v starts=%d, want the caller told of the start", err, starts)
			}
			got := task.Usage.Report()
			if test.want == 0 && got != nil || test.want != 0 && (got == nil || got.Model != "actual" || *got.Input != test.want) {
				t.Fatalf("usage=%+v, want input %d", got, test.want)
			}
		})
	}
}

// A run can be given up while its agent still works.
func TestUsageIsUnknownWhileATryStillRuns(t *testing.T) {
	task := Task{Usage: &UsageLog{}}
	task.Usage.Add(Usage{Input: new(int64(5))})
	_, _ = RunCounted(t.Context(), runnerFunc(func(Task) (Reply, error) {
		if got := task.Usage.Report(); got != nil {
			t.Errorf("usage=%+v while an agent runs", got)
		}
		return Reply{}, errors.New("never started")
	}), task)
	if got := task.Usage.Report(); got == nil || *got.Input != 5 {
		t.Fatalf("usage=%+v, want the earlier counts back", got)
	}
}
