package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const testModelKey = "sk-ant-test-0123456789abcdef"

func withModelKeys(t *testing.T, h *Handler, secret byte) string {
	t.Helper()
	dir := t.TempDir()
	h.config.DashboardOperatorID = "operator"
	h.config.HarnessSettingsFile = filepath.Join(dir, "harness.json")
	path := filepath.Join(dir, "model-keys.json")
	store, err := newModelKeyStore(path, [32]byte{secret})
	if err != nil {
		t.Fatal(err)
	}
	h.harness.keyStore, h.harness.keys = store, map[string]modelKey{}
	return path
}

func TestSavedModelKeyReachesOnlyTheWorker(t *testing.T) {
	store := &blockingHarnessStore{entered: make(chan struct{}), release: make(chan struct{})}
	close(store.release)
	store.claim = restjobs.AttemptClaim{Job: restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "work"}}, Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"}}
	h := newRemoteWorkerHandler(t, store).(*Handler)
	path := withModelKeys(t, h, 7)

	if code := postHarness(t, h, fmt.Sprintf(`{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":%q}`, testModelKey)); code != 200 {
		t.Fatalf("save with key: %d", code)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), testModelKey) || strings.Contains(string(data), "sk-ant") {
		t.Fatalf("key file is missing or holds the key in clear: %v %s", err, data)
	}
	snapshot := harnessSnapshot(t, h)
	if raw, _ := json.Marshal(snapshot); strings.Contains(string(raw), testModelKey) {
		t.Fatalf("browser sees the key: %s", raw)
	}
	saved := snapshot["saved_keys"].([]any)
	if len(saved) != 1 || saved[0].(map[string]any)["provider"] != "anthropic" {
		t.Fatalf("saved keys %+v", saved)
	}

	report := remoteRequest(h, "/v1/worker/harness", `{"worker_id":"worker-1","boot_id":"boot-1","result":"idle","api_key_providers":["anthropic"]}`, remoteTestSecret)
	if report.Code != 200 || !strings.Contains(report.Body.String(), `"api_key":"`+testModelKey+`"`) {
		t.Fatalf("Worker report reply: %d %s", report.Code, report.Body.String())
	}
	if providers := harnessSnapshot(t, h)["api_key_providers"].([]any); len(providers) != 1 || providers[0] != "anthropic" {
		t.Fatalf("key providers %+v", providers)
	}
	testAgentFor(h).settings.Status, testAgentFor(h).settings.Confirmed = "passed", true
	passOnTestWorker(h, "worker-1")
	claim := remoteRequest(h, "/v1/worker/claims", `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"]}`, remoteTestSecret)
	if claim.Code != 200 || !strings.Contains(claim.Body.String(), `"api_key":"`+testModelKey+`"`) {
		t.Fatalf("claim: %d %s", claim.Code, claim.Body.String())
	}
}

func TestSavedModelKeySurvivesRestartOnlyWithItsSecret(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	path := withModelKeys(t, h, 7)
	if code := postHarness(t, h, fmt.Sprintf(`{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":%q}`, testModelKey)); code != 200 {
		t.Fatalf("save with key: %d", code)
	}
	same, _ := newModelKeyStore(path, [32]byte{7})
	keys, err := same.load()
	if err != nil || keys["anthropic"].value != testModelKey {
		t.Fatalf("reload with the same secret: %v %+v", err, keys)
	}
	other, _ := newModelKeyStore(path, [32]byte{8})
	if _, err := other.load(); err == nil {
		t.Fatal("another secret opened the saved key")
	}
	// A sealed key moved to another provider must not open.
	var file modelKeysFile
	data, _ := os.ReadFile(path)
	_ = json.Unmarshal(data, &file)
	file.Keys["openai"] = file.Keys["anthropic"]
	delete(file.Keys, "anthropic")
	data, _ = json.Marshal(file)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := same.load(); err == nil {
		t.Fatal("a key moved to another provider opened")
	}
}

func TestModelKeyChangesAreChecked(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	withModelKeys(t, h, 7)
	if code := postHarness(t, h, `{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":"has space in it"}`); code != 400 {
		t.Fatalf("malformed key status %d", code)
	}
	if code := postHarness(t, h, `{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":"short"}`); code != 400 {
		t.Fatalf("short key status %d", code)
	}
	if code := postHarness(t, h, fmt.Sprintf(`{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":%q,"remove_key":true}`, testModelKey)); code != 400 {
		t.Fatalf("save and remove status %d", code)
	}
	if code := postHarness(t, h, fmt.Sprintf(`{"action":"validate","revision":0,"api_key":%q}`, testModelKey)); code != 400 {
		t.Fatalf("key on validate status %d", code)
	}
	if code := postHarness(t, h, fmt.Sprintf(`{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":%q}`, testModelKey)); code != 200 {
		t.Fatalf("save with key: %d", code)
	}
	// Saving without a key keeps it; a changed key starts a new check.
	if code := postHarness(t, h, `{"action":"save","revision":1,"provider":"anthropic","model":"opus"}`); code != 200 || h.harness.keys["anthropic"].value != testModelKey {
		t.Fatalf("save without key: %d %+v", code, h.harness.keys)
	}
	if code := postHarness(t, h, `{"action":"save","revision":2,"provider":"anthropic","model":"opus","remove_key":true}`); code != 200 || len(h.harness.keys) != 0 || testAgentFor(h).settings.Revision != 3 || testAgentFor(h).settings.Status != "unvalidated" {
		t.Fatalf("remove key: %d %+v %+v", code, h.harness.keys, testAgentFor(h).settings)
	}
	if saved := harnessSnapshot(t, h)["saved_keys"].([]any); len(saved) != 0 {
		t.Fatalf("removed key still listed: %+v", saved)
	}
}

func TestServerWithoutKeyStoreRefusesKeys(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "harness.json")
	if code := postHarness(t, h, fmt.Sprintf(`{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":%q}`, testModelKey)); code != 400 {
		t.Fatalf("key without store status %d", code)
	}
	report := remoteRequest(h, "/v1/worker/harness", `{"worker_id":"worker-1","boot_id":"boot-1","result":"idle","api_key_providers":["anthropic"]}`, remoteTestSecret)
	if report.Code != 200 {
		t.Fatalf("report %d", report.Code)
	}
	if providers := harnessSnapshot(t, h)["api_key_providers"].([]any); len(providers) != 0 {
		t.Fatalf("server without a store offers keys: %+v", providers)
	}
}

func TestFailedKeyWriteSaysTheModelChoiceWasSaved(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	withModelKeys(t, h, 7)
	h.harness.keyStore.path = filepath.Join(t.TempDir(), "missing-dir", "model-keys.json")
	r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(fmt.Sprintf(`{"action":"save","revision":0,"provider":"anthropic","model":"sonnet","api_key":%q}`, testModelKey)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, r)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "model choice was saved") || strings.Contains(w.Body.String(), testModelKey) {
		t.Fatalf("response %d %s", w.Code, w.Body.String())
	}
	if len(h.harness.keys) != 0 || testAgentFor(h).settings.Revision != 1 || testAgentFor(h).settings.Status != "unvalidated" {
		t.Fatalf("after failed key write: keys=%d settings=%+v", len(h.harness.keys), testAgentFor(h).settings)
	}
}
