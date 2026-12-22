package harness

import (
	"os/exec"
	"testing"
)

func TestRunStartedCallsTheHookOnceTheProcessStarts(t *testing.T) {
	calls := 0
	if err := RunStarted(exec.Command("true"), func() { calls++ }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("hook calls=%d, want 1", calls)
	}
}

func TestRunStartedSkipsTheHookWhenTheProcessDoesNotStart(t *testing.T) {
	calls := 0
	err := RunStarted(exec.Command("/nonexistent/factory-agent"), func() { calls++ })
	if err == nil || calls != 0 {
		t.Fatalf("err=%v calls=%d, want a start error and no hook", err, calls)
	}
}
