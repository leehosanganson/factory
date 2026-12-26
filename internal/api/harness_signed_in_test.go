package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The settings say that an agent is signed in only when a connected Worker's own login is the one explanation.
func TestHarnessSettingsSayWhichAgentIsSignedInOnAWorker(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ready   string
		keys    []string
		saved   string
		silence time.Duration
		want    bool
	}{
		{name: "the Worker has a login", ready: `["claude"]`, keys: []string{"anthropic"}, want: true},
		{name: "the Worker has no login", ready: `[]`, keys: []string{"anthropic"}},
		{name: "another agent has a login", ready: `["codex"]`, keys: []string{"anthropic"}},
		{name: "an old Worker does not say", ready: `null`, keys: []string{"anthropic"}},
		{name: "a saved key may be the reason", ready: `["claude"]`, keys: []string{"anthropic"}, saved: "anthropic"},
		{name: "the Worker does not check logins", ready: `["claude"]`},
		{name: "the Worker went away", ready: `["claude"]`, keys: []string{"anthropic"}, silence: workerIsolationLifetime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRemoteWorkerHandler(t, &blockingHarnessStore{}).(*Handler)
			h.harness.agents = map[string]*agentHarness{"claude": {present: true, adapter: "claude", keyProviders: tc.keys}}
			h.harness.keys = map[string]modelKey{}
			if tc.saved != "" {
				h.harness.keys[tc.saved] = modelKey{value: testModelKey}
			}
			now := h.now()
			h.now = func() time.Time { return now }
			// No model is chosen, so the Worker gets no work; what it says still counts.
			claim := remoteRequest(h, "/v1/worker/claims", `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"execution_ready":false,"ready_agents":`+tc.ready+`}`, remoteTestSecret)
			if claim.Code != http.StatusNoContent {
				t.Fatalf("claim: %d %s", claim.Code, claim.Body.String())
			}
			now = now.Add(tc.silence)
			response := httptest.NewRecorder()
			h.serveHarnessSettings(response, httptest.NewRequest(http.MethodGet, "/ui/api/v1/harness", nil))
			var view struct {
				Agents []harnessAgentView `json:"agents"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || len(view.Agents) != 1 {
				t.Fatalf("settings: %v %s", err, response.Body.String())
			}
			if view.Agents[0].SignedIn != tc.want {
				t.Fatalf("signed_in = %v, want %v", view.Agents[0].SignedIn, tc.want)
			}
		})
	}
}
