package restapi

import (
	"fmt"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// An empty ready_agents list is a named-agent Worker with nothing ready, so the unnamed legacy settings are not offered.
func TestEmptyReadyAgentsIsANamedWorkerNotLegacy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ready     string
		wantClaim bool
	}{
		{name: "old Worker without ready_agents still gets its unnamed settings", ready: `null`, wantClaim: true},
		{name: "named Worker with no ready agent gets no harness selection", ready: `[]`, wantClaim: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &blockingHarnessStore{entered: make(chan struct{}), release: make(chan struct{})}
			close(store.release)
			store.claim = restjobs.AttemptClaim{Job: restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "work"}}, Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"}}
			h := newRemoteWorkerHandler(t, store).(*Handler)
			ready := HarnessSettings{Revision: 1, Validation: 1, Provider: "local", Model: "safe", Status: "passed", Confirmed: true}
			h.harness.agents = map[string]*agentHarness{"": {present: true, settings: ready}}
			passOnTestWorker(h, "worker-1")
			body := fmt.Sprintf(`{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"ready_agents":%s}`, tc.ready)
			if claim := remoteRequest(h, "/v1/worker/claims", body, remoteTestSecret); claim.Code != 200 && claim.Code != 204 {
				t.Fatalf("claim: %d %s", claim.Code, claim.Body.String())
			}
			if got := store.saved != nil; got != tc.wantClaim {
				t.Fatalf("harness selection saved = %v, want %v", got, tc.wantClaim)
			}
		})
	}
}

// An agent the Worker no longer reports is dropped when it was never configured, and kept, marked absent, when it was.
func TestUnreportedAgentsArePrunedUnlessConfigured(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.harness.agents = map[string]*agentHarness{
		"ghost":      {present: true},
		"configured": {present: true, settings: HarnessSettings{Revision: 2, Validation: 1, Provider: "p", Model: "m"}},
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{
		{Name: "pi", Adapter: "a2a-pi", Revision: 1, Validation: 1, Result: "passed"},
	}})
	if _, ok := h.harness.agents["ghost"]; ok {
		t.Fatal("a never-configured agent the Worker stopped reporting was kept")
	}
	kept := h.harness.agents["configured"]
	if kept == nil || kept.present {
		t.Fatalf("a configured agent was not kept as absent: %+v", kept)
	}
}

// The unnamed legacy reply carries the saved key only for a provider the Worker reported it can use.
func TestLegacyReplyScopesTheKeyToReportedProviders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reports []string
		wantKey bool
	}{
		{name: "reported provider gets the key", reports: []string{"local"}, wantKey: true},
		{name: "unreported provider gets none", reports: []string{"other"}, wantKey: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
			h.harness.keys = map[string]modelKey{"local": {value: testModelKey}}
			h.harness.agents = map[string]*agentHarness{"": {present: true, keyProviders: tc.reports, settings: HarnessSettings{Revision: 1, Validation: 1, Provider: "local", Model: "safe", Status: "passed"}}}
			rec := remoteRequest(h, "/v1/worker/harness", `{"worker_id":"worker-1","boot_id":"boot-1","revision":1,"validation":1,"result":"passed","api_key_providers":`+fmt.Sprintf("%q", tc.reports)+`}`, remoteTestSecret)
			if got := strings.Contains(rec.Body.String(), testModelKey); got != tc.wantKey {
				t.Fatalf("key in legacy reply = %v, want %v: %s", got, tc.wantKey, rec.Body.String())
			}
		})
	}
}
