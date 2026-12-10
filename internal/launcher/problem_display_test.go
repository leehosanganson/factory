package launcher

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestLogPathOmitsTheUserFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	inHome := filepath.Join(home, ".config", "Factory", logFileName)
	if got, want := displayPath(inHome), filepath.Join("~", ".config", "Factory", logFileName); got != want {
		t.Fatalf("displayPath(%q) = %q, want %q", inHome, got, want)
	}
	outside := filepath.Join(t.TempDir(), "Factory", logFileName)
	if got := displayPath(outside); got != outside {
		t.Fatalf("displayPath(%q) = %q, want the path unchanged", outside, got)
	}
}

func TestSettingsProblemLeavesEveryStepPending(t *testing.T) {
	view := screenFor(t, &startError{kind: problemSettings, err: errors.New("bad setting")})
	for _, step := range view.Steps {
		if step.State != "pending" {
			t.Fatalf("step %s = %s, want pending: no step ran before the setting was refused", step.ID, step.State)
		}
	}
	view = screenFor(t, &startError{kind: problemDockerNotRunning, err: errors.New("down")})
	if view.Steps[0].State != "failed" || view.Steps[0].Label != "Docker needs attention" {
		t.Fatalf("Docker step = %+v, want it to need attention", view.Steps[0])
	}
}
