package restapi

import (
	"fmt"
	"path/filepath"
	"testing"
)

// harnessFixture drives one Controller handler through the operator API and
// the Worker report endpoint, the same paths the UI and Worker use.
type harnessFixture struct {
	t    *testing.T
	h    *Handler
	file string
}

func newHarnessFixture(t *testing.T, file string) *harnessFixture {
	t.Helper()
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	h.config.HarnessSettingsFile = file
	if err := h.loadHarnessSettings(); err != nil {
		t.Fatal(err)
	}
	return &harnessFixture{t: t, h: h, file: file}
}

func (f *harnessFixture) operator(body string) {
	f.t.Helper()
	if code := postHarness(f.t, f.h, body); code != 200 {
		f.t.Fatalf("%s: status %d", body, code)
	}
}

func (f *harnessFixture) worker(boot, result string) {
	f.t.Helper()
	s := testAgentFor(f.h).settings
	body := fmt.Sprintf(`{"worker_id":"worker-1","boot_id":%q,"revision":%d,"validation":%d,"result":%q}`, boot, s.Revision, s.Validation, result)
	if code := remoteRequest(f.h, "/v1/worker/harness", body, remoteTestSecret).Code; code != 200 {
		f.t.Fatalf("worker report: status %d", code)
	}
}

func (f *harnessFixture) confirmModel() {
	f.operator(`{"action":"save","revision":0,"provider":"fake","model":"scripted"}`)
	f.operator(`{"action":"validate","revision":1}`)
	f.worker("boot-1", "passed")
	f.operator(fmt.Sprintf(`{"action":"confirm","revision":1,"validation":%d}`, testAgentFor(f.h).settings.Validation))
	if !f.h.CanExecute() {
		f.t.Fatal("confirmed model is not ready")
	}
}

func TestConfirmedModelIsReadyAgainAfterControllerRestartOnceTheWorkerPasses(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness-settings.json")
	newHarnessFixture(t, file).confirmModel()

	restarted := newHarnessFixture(t, file)
	if restarted.h.CanExecute() || testAgentFor(restarted.h).settings.Status != "pending" {
		t.Fatalf("restarted Controller must re-check before running work: %+v", testAgentFor(restarted.h).settings)
	}
	restarted.worker("boot-1", "passed")
	if !restarted.h.CanExecute() {
		t.Fatalf("passing re-check did not restore readiness: %+v", testAgentFor(restarted.h).settings)
	}
}

func TestFailedRecheckAfterRestartKeepsWorkBlocked(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness-settings.json")
	newHarnessFixture(t, file).confirmModel()

	restarted := newHarnessFixture(t, file)
	restarted.worker("boot-1", "failed")
	if restarted.h.CanExecute() || testAgentFor(restarted.h).settings.Status != "failed" {
		t.Fatalf("failed re-check must block work: %+v", testAgentFor(restarted.h).settings)
	}
	restarted.operator(`{"action":"validate","revision":1}`)
	restarted.worker("boot-1", "passed")
	if restarted.h.CanExecute() {
		t.Fatal("a manual check after a failure must be confirmed again")
	}
}

func TestFailedRecheckWithdrawsTheSavedConfirmation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness-settings.json")
	newHarnessFixture(t, file).confirmModel()
	newHarnessFixture(t, file).worker("boot-1", "failed")

	again := newHarnessFixture(t, file)
	if testAgentFor(again.h).settings.Status != "unvalidated" {
		t.Fatalf("a model that failed its re-check must not be re-checked and confirmed automatically: %+v", testAgentFor(again.h).settings)
	}
}

func TestSavingANewModelDuringARecheckDoesNotConfirmIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness-settings.json")
	newHarnessFixture(t, file).confirmModel()

	restarted := newHarnessFixture(t, file)
	restarted.operator(`{"action":"save","revision":1,"provider":"fake","model":"other"}`)
	restarted.operator(`{"action":"validate","revision":2}`)
	restarted.worker("boot-1", "passed")
	if restarted.h.CanExecute() {
		t.Fatal("a newly saved model must be confirmed by the operator")
	}
}

func TestNewWorkerBootRechecksAndRestoresAConfirmedModel(t *testing.T) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness-settings.json"))
	f.confirmModel()

	f.worker("boot-2", "idle")
	if f.h.CanExecute() || testAgentFor(f.h).settings.Status != "pending" {
		t.Fatalf("new Worker boot must re-check: %+v", testAgentFor(f.h).settings)
	}
	f.worker("boot-2", "passed")
	if !f.h.CanExecute() {
		t.Fatalf("passing re-check on the new Worker did not restore readiness: %+v", testAgentFor(f.h).settings)
	}
}

func TestUnconfirmedModelStaysUnconfirmedAfterRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness-settings.json")
	f := newHarnessFixture(t, file)
	f.operator(`{"action":"save","revision":0,"provider":"fake","model":"scripted"}`)

	restarted := newHarnessFixture(t, file)
	if testAgentFor(restarted.h).settings.Status != "unvalidated" {
		t.Fatalf("unconfirmed choice must not be checked automatically: %+v", testAgentFor(restarted.h).settings)
	}
}
