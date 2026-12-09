package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestRequestAgentIsValidatedAndStored(t *testing.T) {
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)

	bad := postJob(handler, `{"repository":"widget","task":"Fix it.","agent":"has space"}`, "agent-bad")
	assertError(t, bad, http.StatusBadRequest, "invalid_request")

	good := postJob(handler, `{"repository":"widget","task":"Fix it.","agent":"codex"}`, "agent-good")
	if good.Code != http.StatusAccepted {
		t.Fatalf("job with agent status=%d body=%s", good.Code, good.Body.String())
	}
	var created struct {
		Job restjobs.Snapshot `json:"job"`
	}
	if err := json.Unmarshal(good.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Job.Request.Agent != "codex" {
		t.Fatalf("created job agent = %q, want codex", created.Job.Request.Agent)
	}
}

func TestRequestAgentNameRules(t *testing.T) {
	for _, name := range []string{"", "claude", "pi-2", "a_b"} {
		if !restjobs.ValidAgentName(name) {
			t.Errorf("ValidAgentName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"-x", "has space", "../escape", "a/b", strings.Repeat("a", 65)} {
		if restjobs.ValidAgentName(name) {
			t.Errorf("ValidAgentName(%q) = true, want false", name)
		}
	}
}

func TestFollowUpInheritsTheThreadsAgent(t *testing.T) {
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	named, _, err := manager.AdmitThreadAs("thread-named", "alice", restjobs.Request{Repository: "widget", Task: "first", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if got := inheritedAgent(manager, named.Thread.ID, "alice"); got != "codex" {
		t.Fatalf("follow-up inherited %q, want codex", got)
	}
	automatic, _, err := manager.AdmitThreadAs("thread-automatic", "alice", restjobs.Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if got := inheritedAgent(manager, automatic.Thread.ID, "alice"); got != "" {
		t.Fatalf("automatic thread inherited %q, want no agent", got)
	}
	if got := inheritedAgent(manager, named.Thread.ID, "bob"); got != "" {
		t.Fatalf("another principal inherited %q from a Thread it does not own", got)
	}
}

func TestQueuedRequestSaysWhichAgentItWaitsFor(t *testing.T) {
	queued := restjobs.Snapshot{Status: restjobs.StatusQueued, Request: restjobs.Request{Repository: "widget", Task: "x", Agent: "codex"}}
	notReady := map[string]agentStatus{"codex": {Label: "Codex", Ready: false}}
	if got := projectSubmitterDashboardJob(queued, notReady).Waiting; got != "Waiting for a Worker with Codex ready" {
		t.Fatalf("waiting reason = %q", got)
	}
	if got := projectSubmitterDashboardJob(queued, nil).Waiting; got != "Waiting for a Worker with codex ready" {
		t.Fatalf("unknown agent reason = %q", got)
	}
	ready := map[string]agentStatus{"codex": {Label: "Codex", Ready: true}}
	if got := projectSubmitterDashboardJob(queued, ready).Waiting; got != "" {
		t.Fatalf("ready agent still reports waiting: %q", got)
	}
	running := queued
	running.Status = restjobs.StatusRunning
	running.ClaimedAgent = "codex"
	if got := projectSubmitterDashboardJob(running, notReady); got.Waiting != "" || got.Agent != "Codex" || got.AgentName != "codex" {
		t.Fatalf("running Job projection = %+v", got)
	}
}

func TestOwnerSeesWhichAgentRanTheJob(t *testing.T) {
	ran := restjobs.Snapshot{Status: restjobs.StatusSucceeded, ClaimedAgent: "claude", Request: restjobs.Request{Repository: "widget", Task: "x"}}
	statuses := map[string]agentStatus{"claude": {Label: "Claude Code", Ready: true}}
	got := projectSubmitterThreadJob(ran, statuses)
	if got.Agent != "Claude Code" || got.AgentName != "claude" {
		t.Fatalf("done-by projection = agent %q name %q", got.Agent, got.AgentName)
	}
	redacted := projectDashboardOperatorThreadJobs([]restjobs.Snapshot{ran}, "someone-else", statuses)
	encoded, err := json.Marshal(redacted)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "claude") || strings.Contains(string(encoded), "Claude Code") {
		t.Fatalf("another operator saw the agent: %s", encoded)
	}
}

func TestAgentChoicesCarryNoModelsKeysOrWorkers(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	ready := HarnessSettings{Revision: 1, Validation: 1, Provider: "secret-provider", Model: "secret-model", Status: "passed", Confirmed: true}
	h.harness.agents = map[string]*agentHarness{
		"codex":  {present: true, adapter: "codex", settings: ready, models: []HarnessModel{{Provider: "p", Model: "m"}}, keyProviders: []string{"openai"}},
		"claude": {present: true, adapter: "claude", settings: HarnessSettings{Revision: 1, Validation: 1, Status: "failed"}},
	}
	h.harness.worker = "worker-secret"
	h.harness.seen = h.now()
	choices := h.AgentChoices()
	if len(choices) != 2 || choices[0].Name != "claude" || choices[1].Name != "codex" || choices[0].Ready || !choices[1].Ready {
		t.Fatalf("choices = %+v", choices)
	}
	if choices[0].Label != "Claude Code" || choices[1].Label != "Codex" {
		t.Fatalf("labels = %+v", choices)
	}
	encoded, err := json.Marshal(choices)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"secret", "model", "provider", "openai", "worker-secret", "validation", "revision"} {
		if strings.Contains(string(encoded), leaked) {
			t.Fatalf("agent choices leaked %q: %s", leaked, encoded)
		}
	}
	if string(encoded) != `[{"name":"claude","label":"Claude Code","ready":false},{"name":"codex","label":"Codex","ready":true}]` {
		t.Fatalf("choices JSON = %s", encoded)
	}
}
