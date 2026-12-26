package restapi

import (
	"context"
	"encoding/json"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type blockingHarnessStore struct {
	remoteWorkerStoreFake
	entered, release chan struct{}
	saved            *restjobs.HarnessSelection
}

func (s *blockingHarnessStore) ClaimRemoteAttemptWithHarness(_ context.Context, _, _, _ string, _ []string, _ bool, _ []string, selections []restjobs.HarnessSelection) (restjobs.AttemptClaim, error) {
	if s.saved == nil {
		if len(selections) == 0 {
			return restjobs.AttemptClaim{}, restjobs.ErrNoQueuedJobs
		}
		value := selections[0]
		s.saved = &value
		close(s.entered)
		<-s.release
	}
	claim := s.claim
	claim.Harness = *s.saved
	return claim, nil
}
func TestClaimSelectionSerializesWithSaveAndReplaysOriginal(t *testing.T) {
	store := &blockingHarnessStore{entered: make(chan struct{}), release: make(chan struct{})}
	store.claim = restjobs.AttemptClaim{Job: restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "work"}}, Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"}}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.config.DashboardOperatorID = "operator"
	testAgentFor(h).settings = HarnessSettings{Revision: 1, Provider: "local", Model: "original", Status: "passed", Confirmed: true}
	passOnTestWorker(h, "worker-1")
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"]}`
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret) }()
	<-store.entered
	saved := make(chan int, 1)
	go func() {
		r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(`{"action":"save","revision":1,"provider":"local","model":"changed"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		saved <- w.Code
	}()
	close(store.release)
	first := <-done
	if first.Code != 200 || !strings.Contains(first.Body.String(), `"model":"original"`) {
		t.Fatalf("first claim: %d %s", first.Code, first.Body.String())
	}
	if code := <-saved; code != 200 {
		t.Fatalf("save status %d", code)
	}
	retry := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
	if retry.Code != 200 || !strings.Contains(retry.Body.String(), `"model":"original"`) {
		t.Fatalf("retry changed settings: %d %s", retry.Code, retry.Body.String())
	}
}

func TestFreshSetupRequiresHarnessValidationBeforeClaim(t *testing.T) {
	store := &blockingHarnessStore{entered: make(chan struct{}), release: make(chan struct{})}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "harness.json")
	h.config.RequireWorkerReadiness = true
	h.recordWorkerReadiness("worker", true)
	if h.CanExecute() {
		t.Fatal("fresh setup is ready without harness validation")
	}
	body := `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"execution_ready":true}`
	response := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret)
	if response.Code != http.StatusNoContent || store.saved != nil {
		t.Fatalf("fresh setup allocated: %d %+v", response.Code, store.saved)
	}
}

func TestHarnessValidationIDSurvivesBrowserNumberRoundTrip(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	testAgentFor(h).settings = HarnessSettings{Revision: 1, Provider: "local", Model: "model"}
	h.now = func() time.Time { return time.Unix(1800000000, 123456789) }
	r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(`{"action":"validate","revision":1}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, r)
	var browser map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &browser); err != nil {
		t.Fatal(err)
	}
	number, ok := browser["validation"].(float64)
	if w.Code != 200 || !ok || uint64(number) != testAgentFor(h).settings.Validation || number > 9007199254740991 {
		t.Fatalf("validation ID is not browser-safe: %s", w.Body.String())
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: uint64(number), Result: "passed"})
	data, _ := json.Marshal(map[string]any{"action": "confirm", "revision": float64(1), "validation": number})
	request := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(string(data)))
	request.Header.Set("Content-Type", "application/json")
	confirmed := httptest.NewRecorder()
	h.ServeAsDashboardOperator(confirmed, request)
	if confirmed.Code != 200 || !testAgentFor(h).settings.Confirmed {
		t.Fatalf("browser confirmation failed: %d %s", confirmed.Code, confirmed.Body.String())
	}
}

func TestHarnessOperatorWritesPersistButNeverPersistReadiness(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "harness.json")
	post := func(body string) int {
		r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		return w.Code
	}
	if got := post(`{"action":"save","revision":0,"provider":"local","model":"model"}`); got != 200 {
		t.Fatalf("save status %d", got)
	}
	if got := post(`{"action":"save","revision":0,"provider":"local","model":"model"}`); got != 409 {
		t.Fatalf("stale save status %d", got)
	}
	if got := post(`{"action":"save","revision":1,"provider":"https://evil.test","model":"model"}`); got != 400 {
		t.Fatalf("unsafe provider status %d", got)
	}
	if got := post(`{"action":"save","revision":1,"provider":"local","model":"model","api_key":"forbidden"}`); got != 400 {
		t.Fatalf("secret field status %d", got)
	}
	if got := post(`{"action":"confirm","revision":1,"validation":0}`); got != 409 {
		t.Fatalf("unvalidated confirmation status %d", got)
	}
	testAgentFor(h).settings = HarnessSettings{}
	if err := h.loadHarnessSettings(); err != nil {
		t.Fatal(err)
	}
	if testAgentFor(h).settings.Provider != "local" || testAgentFor(h).settings.Revision != 1 || testAgentFor(h).settings.Confirmed || testAgentFor(h).settings.Status != "unvalidated" {
		t.Fatalf("restart settings %+v", testAgentFor(h).settings)
	}
}

func TestHarnessSettingsRequireValidatedRevisionAndConfirmation(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.RequireWorkerReadiness = true
	h.recordWorkerReadiness("worker", true)
	put := func(body string) int { return remoteRequest(h, "/v1/harness", body, remoteTestSecret).Code }
	// Worker credentials do not authorize operator configuration.
	if got := put(`{"provider":"openai","model":"gpt-test"}`); got == http.StatusOK {
		t.Fatal("Worker secret changed operator settings")
	}
	testAgentFor(h).settings = HarnessSettings{Revision: 1, Provider: "openai", Model: "gpt-test", Validation: 1, Status: "pending"}
	if h.CanExecute() {
		t.Fatal("unvalidated settings permitted work")
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: 1, Result: "passed"})
	if h.CanExecute() {
		t.Fatal("validation bypassed confirmation")
	}
	if !h.confirmHarness("", 1, 1) {
		t.Fatal("valid revision cannot be confirmed")
	}
	if !h.CanExecute() {
		t.Fatal("confirmed configuration not ready")
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "new-boot", Revision: 1, Validation: 1, Result: "idle"})
	if h.CanExecute() {
		t.Fatal("Worker restart kept confirmation")
	}
}

func TestHarnessStaleValidationCannotRestoreReadiness(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.RequireWorkerReadiness = true
	h.recordWorkerReadiness("worker", true)
	testAgentFor(h).settings = HarnessSettings{Revision: 2, Provider: "openai", Model: "gpt-test", Validation: 2, Status: "pending"}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: 1, Result: "passed"})
	if h.confirmHarness("", 2, 2) || h.CanExecute() {
		t.Fatal("stale validation accepted")
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 2, Validation: 2, Result: "failed"})
	if h.confirmHarness("", 2, 2) {
		t.Fatal("failed validation accepted")
	}
	testAgentFor(h).settings.Status = "pending"
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 2, Validation: 2, Result: "passed"})
	h.confirmHarness("", 2, 2)
	h.now = func() time.Time { return time.Now().Add(time.Minute) }
	if h.CanExecute() {
		t.Fatal("stale Worker report accepted")
	}
}

func TestStaleForeignHarnessReportPreservesConfirmedReadiness(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	testAgentFor(h).settings = HarnessSettings{Revision: 2, Validation: 3, Status: "pending"}
	h.applyHarnessReport(harnessReport{WorkerID: "current", BootID: "current-boot", Revision: 2, Validation: 3, Result: "passed"})
	if !h.confirmHarness("", 2, 3) {
		t.Fatal("confirmation failed")
	}
	before := testAgentFor(h).settings
	h.applyHarnessReport(harnessReport{WorkerID: "old", BootID: "old-boot", Revision: 1, Validation: 1, Result: "failed"})
	if testAgentFor(h).settings != before || h.harness.isolation["current"].boot != "current-boot" || !h.harnessReady() {
		t.Fatal("stale foreign report changed current readiness")
	}
}

func TestExpiredPendingHarnessValidationCanRetry(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	now := time.Now()
	h.now = func() time.Time { return now }
	testAgentFor(h).settings = HarnessSettings{Revision: 1, Provider: "local", Model: "model"}
	validate := func() uint64 {
		r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(`{"action":"validate","revision":1}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		if w.Code != 200 {
			t.Fatalf("validate: %d %s", w.Code, w.Body.String())
		}
		return testAgentFor(h).settings.Validation
	}
	old := validate()
	if validate() != old {
		t.Fatal("active check duplicated")
	}
	now = now.Add(31 * time.Second)
	next := validate()
	if next == old {
		t.Fatal("expired pending validation cannot retry")
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: old, Result: "passed"})
	if testAgentFor(h).settings.Status != "pending" {
		t.Fatal("old result completed replacement")
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: next, Result: "passed"})
	if !h.confirmHarness("", 1, next) {
		t.Fatal("replacement could not complete")
	}
}

func TestHarnessSnapshotReportsWhenHelperLastCheckedIn(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	snapshot := func() map[string]any {
		r := httptest.NewRequest("GET", "/v1/harness", nil)
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		if w.Code != 200 {
			t.Fatalf("snapshot status %d %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	if got := snapshot(); got["helper_checked_at"] != nil {
		t.Fatalf("never-reported helper_checked_at = %v, want null", got["helper_checked_at"])
	}
	seen := h.now().UTC().Truncate(time.Microsecond)
	h.harness.contact = seen
	value, ok := snapshot()["helper_checked_at"].(string)
	if !ok {
		t.Fatal("helper_checked_at missing after a helper check-in")
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || !parsed.Equal(seen) {
		t.Fatalf("helper_checked_at = %q, want %s", value, seen.Format(time.RFC3339Nano))
	}
}

func TestHarnessSnapshotNamesInProcessHelperAndSeparateMode(t *testing.T) {
	get := func(h *Handler) map[string]any {
		r := httptest.NewRequest("GET", "/v1/harness", nil)
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		if w.Code != 200 {
			t.Fatalf("snapshot status %d %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	if got := get(h)["helper_mode"]; got != "separate" {
		t.Fatalf("default helper_mode = %v, want separate", got)
	}
	h.config.HelperInProcess = true
	if got := get(h)["helper_mode"]; got != "in_process" {
		t.Fatalf("in-process helper_mode = %v, want in_process", got)
	}
}

func TestHelperContactUpdatesWithoutSettingsAgreement(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	testAgentFor(h).settings = HarnessSettings{Revision: 2, Validation: 3, Status: "passed", Confirmed: true}
	readyBefore, seenBefore := h.CanExecute(), h.harness.isolation["worker"].agreed
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: 1, Result: "idle"})
	if h.harness.contact.IsZero() || h.now().Sub(h.harness.contact) >= 15*time.Second {
		t.Fatalf("mismatched authenticated report did not record contact: %v", h.harness.contact)
	}
	if !h.harness.isolation["worker"].agreed.Equal(seenBefore) || h.CanExecute() != readyBefore {
		t.Fatalf("mismatched report changed readiness: seen %v ready %v -> %v", h.harness.isolation["worker"].agreed, readyBefore, h.CanExecute())
	}
	if testAgentFor(h).settings.Revision != 2 || testAgentFor(h).settings.Status != "passed" {
		t.Fatalf("mismatched report changed settings: %+v", testAgentFor(h).settings)
	}
	if h.harness.isolation["worker"].boot != "" {
		t.Fatalf("mismatched report claimed boot: %q", h.harness.isolation["worker"].boot)
	}
	r := httptest.NewRequest("GET", "/v1/harness", nil)
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, r)
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["helper_checked_at"] == nil || body["worker_online"] != false || body["execution_ready"] != readyBefore {
		t.Fatalf("snapshot after mismatched report: checked_at=%v online=%v ready=%v", body["helper_checked_at"], body["worker_online"], body["execution_ready"])
	}
}
