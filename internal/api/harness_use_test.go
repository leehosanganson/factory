package restapi

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const saveModel, useModel = `{"action":"save","revision":0,"provider":"fake","model":"scripted"}`, `{"action":"validate","revision":1,"use":true}`

func TestModelIsUsedOnceItsCheckPassesWithoutThePage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness-settings.json")
	f := newHarnessFixture(t, file)
	f.operator(saveModel)
	f.operator(useModel)
	f.worker("boot-1", "idle")
	if f.h.CanExecute() {
		t.Fatal("the model is used before its check passed")
	}
	f.worker("boot-1", "passed")
	if s := testAgentFor(f.h).settings; !s.Confirmed || !f.h.CanExecute() {
		t.Fatalf("a passed check must put the model to use: %+v", s)
	}
	restarted := newHarnessFixture(t, file)
	restarted.worker("boot-1", "idle")
	restarted.worker("boot-1", "passed")
	if !restarted.h.CanExecute() {
		t.Fatal("the choice was not kept over a restart")
	}
}

func TestCheckWithoutTheWishDoesNotUseTheModel(t *testing.T) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness-settings.json"))
	f.operator(saveModel)
	f.operator(`{"action":"validate","revision":1}`)
	f.worker("boot-1", "passed")
	if s := testAgentFor(f.h).settings; s.Status != "passed" || s.Confirmed {
		t.Fatalf("a plain check must leave the choice to the operator: %+v", s)
	}
}

func TestWishToUseAModelJoinsTheRunningCheck(t *testing.T) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness-settings.json"))
	f.operator(saveModel)
	f.operator(`{"action":"validate","revision":1}`)
	running := testAgentFor(f.h).settings.Validation
	f.operator(useModel)
	f.operator(`{"action":"validate","revision":1}`)
	if got := testAgentFor(f.h).settings.Validation; got != running {
		t.Fatalf("validation = %d, want the running check %d", got, running)
	}
	f.worker("boot-1", "passed")
	if !f.h.CanExecute() {
		t.Fatal("the wish was lost")
	}
}

func TestWishToUseAModelEndsWithItsCheck(t *testing.T) {
	for name, end := range map[string]func(f *harnessFixture){
		"failed":         func(f *harnessFixture) { f.worker("boot-1", "failed") },
		"passing reason": func(f *harnessFixture) { f.report("failed", "timeout") },
		"new choice": func(f *harnessFixture) {
			f.operator(`{"action":"save","revision":2,"provider":"fake","model":"other"}`)
		},
		"new Worker": func(f *harnessFixture) { f.worker("boot-1", "idle"); f.worker("boot-2", "idle") },
	} {
		t.Run(name, func(t *testing.T) {
			f, now := newClockFixture(t)
			// The next check is of a choice that is not in use.
			f.operator(`{"action":"save","revision":1,"provider":"fake","model":"second"}`)
			f.operator(`{"action":"validate","revision":2,"use":true}`)
			end(f)
			agent := testAgentFor(f.h)
			if agent.useOncePassed || agent.reconfirm || !agent.recheck.next.IsZero() || agent.settings.Confirmed || agent.current().settings.Model != "scripted" {
				t.Fatalf("the wish outlived its check: %+v", agent)
			}
			*now = now.Add(time.Minute)
			f.operator(fmt.Sprintf(`{"action":"validate","revision":%d}`, agent.settings.Revision))
			f.report("passed", "")
			if testAgentFor(f.h).settings.Confirmed {
				t.Fatal("a later check used the model without being asked to")
			}
		})
	}
}

func TestModelThatCouldNotBeSavedAsUsedWaitsForTheOperator(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "settings")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := newHarnessFixture(t, filepath.Join(dir, "harness-settings.json"))
	f.operator(saveModel)
	f.operator(useModel)
	if err := os.Rename(dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	f.worker("boot-1", "passed")
	if s := testAgentFor(f.h).settings; s.Status != "passed" || s.Confirmed || f.h.CanExecute() {
		t.Fatalf("a choice that a restart would forget must not be used: %+v", s)
	}
	if err := os.Rename(dir+"-gone", dir); err != nil {
		t.Fatal(err)
	}
	f.operator(fmt.Sprintf(`{"action":"confirm","revision":1,"validation":%d}`, testAgentFor(f.h).settings.Validation))
	if !f.h.CanExecute() {
		t.Fatal("the operator could not use it by hand")
	}
}

func TestOnlyACheckTakesTheWishToUseAModel(t *testing.T) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness-settings.json"))
	if code := postHarness(t, f.h, `{"action":"save","revision":0,"provider":"fake","model":"scripted","use":true}`); code != 400 {
		t.Fatalf("status = %d, want 400", code)
	}
	if got := testAgentFor(f.h).settings.Revision; got != 0 {
		t.Fatalf("revision = %d, want nothing saved", got)
	}
}
