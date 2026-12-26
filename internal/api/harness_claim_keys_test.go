package restapi

import (
	"fmt"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// A claim carries a saved key only when the agent it names reported that it can use the key's provider.
func TestClaimKeyGoesOnlyToAnAgentThatCanUseItsProvider(t *testing.T) {
	for _, tc := range []struct {
		name     string
		agent    string
		provider string
		keys     []string
		wantKey  bool
	}{
		{name: "agent that reports the provider gets the key", agent: "claude", provider: "anthropic", keys: []string{"anthropic"}, wantKey: true},
		{name: "agent that does not report the provider gets none", agent: "codex", provider: "anthropic", keys: []string{"openai"}, wantKey: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &blockingHarnessStore{entered: make(chan struct{}), release: make(chan struct{})}
			close(store.release)
			store.claim = restjobs.AttemptClaim{Job: restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "work"}}, Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"}}
			h := newRemoteWorkerHandler(t, store).(*Handler)
			h.harness.keys = map[string]modelKey{"anthropic": {value: testModelKey}}
			ready := HarnessSettings{Revision: 1, Validation: 1, Provider: tc.provider, Model: "m", Status: "passed", Confirmed: true}
			h.harness.agents = map[string]*agentHarness{
				tc.agent: {present: true, adapter: tc.agent, keyProviders: tc.keys, settings: ready},
			}
			passOnTestWorker(h, "worker-1")
			claim := remoteRequest(h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"ready_agents":[%q]}`, tc.agent), remoteTestSecret)
			if claim.Code != 200 {
				t.Fatalf("claim: %d %s", claim.Code, claim.Body.String())
			}
			if got := strings.Contains(claim.Body.String(), testModelKey); got != tc.wantKey {
				t.Fatalf("key in claim = %v, want %v: %s", got, tc.wantKey, claim.Body.String())
			}
		})
	}
}
