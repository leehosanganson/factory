package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// testChoosableAgents registers agents the Controller knows, so a request may name them.
func testChoosableAgents(h *Handler, names ...string) {
	h.harness.agents = map[string]*agentHarness{}
	for _, name := range names {
		h.harness.agents[name] = &agentHarness{present: true, adapter: name}
	}
}

func newAgentChoiceManager(t *testing.T) *restjobs.LocalManager {
	t.Helper()
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 1, MaxRecords: 16, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

// postFollowup sends a follow-up as the submitter who owns the test Threads.
func postFollowup(handler *Handler, threadID, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/threads/"+threadID+"/jobs", strings.NewReader(body))
	r.Header.Set("Idempotency-Key", key)
	r.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: "alice", Role: "submitter"})
	return response
}

// followupAgent posts one follow-up and returns the agent its stored Job asked for.
func followupAgent(t *testing.T, handler *Handler, manager *restjobs.LocalManager, threadID, body, key string) string {
	t.Helper()
	response := postFollowup(handler, threadID, body, key)
	if response.Code != http.StatusAccepted {
		t.Fatalf("follow-up %s status=%d body=%s", body, response.Code, response.Body.String())
	}
	var created struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	stored, err := manager.Get(created.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return stored.Request.Agent
}

func TestUnknownAgentIsRefusedWithTheChoices(t *testing.T) {
	handler := newTestHandler(t, newAgentChoiceManager(t), nil)
	testChoosableAgents(handler, "claude", "codex")
	response := postJob(handler, `{"repository":"widget","task":"Fix it.","agent":"codx"}`, "agent-typo")
	assertError(t, response, http.StatusBadRequest, "invalid_request")
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if want := `Unknown agent "codx". Choose one of: claude, codex.`; envelope.Error.Message != want {
		t.Fatalf("refusal message = %q, want %q", envelope.Error.Message, want)
	}
}

func TestAgentIsRefusedWhenTheServerHasNoAgents(t *testing.T) {
	handler := newTestHandler(t, newAgentChoiceManager(t), nil)
	response := postJob(handler, `{"repository":"widget","task":"Fix it.","agent":"codex"}`, "agent-none")
	assertError(t, response, http.StatusBadRequest, "invalid_request")
	if !strings.Contains(response.Body.String(), "This server can't choose an agent; leave it as Any agent.") {
		t.Fatalf("refusal = %s", response.Body.String())
	}
}

func TestUnknownAgentIsRefusedOnFollowUp(t *testing.T) {
	manager := newAgentChoiceManager(t)
	handler := newTestHandler(t, manager, nil)
	testChoosableAgents(handler, "claude", "codex")
	thread, _, err := manager.AdmitThreadAs("thread-typo", "alice", restjobs.Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	response := postFollowup(handler, thread.Thread.ID, `{"repository":"widget","task":"more","agent":"codx"}`, "followup-typo")
	assertError(t, response, http.StatusBadRequest, "invalid_request")
}

func TestFollowUpAgentStateIsExplicitAndCanBeCleared(t *testing.T) {
	manager := newAgentChoiceManager(t)
	handler := newTestHandler(t, manager, nil)
	testChoosableAgents(handler, "claude", "codex")

	named, _, err := manager.AdmitThreadAs("thread-named", "alice", restjobs.Request{Repository: "widget", Task: "first", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if got := followupAgent(t, handler, manager, named.Thread.ID, `{"repository":"widget","task":"absent inherits"}`, "named-absent"); got != "codex" {
		t.Fatalf("absent agent inherited %q, want codex", got)
	}
	if got := followupAgent(t, handler, manager, named.Thread.ID, `{"repository":"widget","task":"automatic clears","agent":""}`, "named-clear"); got != "" {
		t.Fatalf("explicit Automatic stored %q, want none", got)
	}
	if got := followupAgent(t, handler, manager, named.Thread.ID, `{"repository":"widget","task":"after clearing"}`, "named-after-clear"); got != "" {
		t.Fatalf("absent agent after clearing stored %q, want Automatic", got)
	}
}

func TestAutomaticFirstRunDoesNotPinLaterFollowUps(t *testing.T) {
	manager := newAgentChoiceManager(t)
	handler := newTestHandler(t, manager, nil)
	testChoosableAgents(handler, "claude", "codex")
	automatic, _, err := manager.AdmitThreadAs("thread-auto", "alice", restjobs.Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if got := followupAgent(t, handler, manager, automatic.Thread.ID, `{"repository":"widget","task":"absent"}`, "auto-absent"); got != "" {
		t.Fatalf("follow-up of an Automatic run stored %q, want Automatic", got)
	}
	if got := followupAgent(t, handler, manager, automatic.Thread.ID, `{"repository":"widget","task":"explicit","agent":"claude"}`, "auto-explicit"); got != "claude" {
		t.Fatalf("explicit follow-up stored %q, want claude", got)
	}
}

func TestRemovedInheritedAgentFallsBackToAutomatic(t *testing.T) {
	manager := newAgentChoiceManager(t)
	handler := newTestHandler(t, manager, nil)
	testChoosableAgents(handler, "claude", "codex")
	retired, _, err := manager.AdmitThreadAs("thread-retired", "alice", restjobs.Request{Repository: "widget", Task: "first", Agent: "retired"})
	if err != nil {
		t.Fatal(err)
	}
	if got := followupAgent(t, handler, manager, retired.Thread.ID, `{"repository":"widget","task":"absent"}`, "retired-absent"); got != "" {
		t.Fatalf("removed inherited agent stored %q, want Automatic", got)
	}
}

func TestOperatorFollowUpInheritsFromAnotherSubmittersThread(t *testing.T) {
	manager := newAgentChoiceManager(t)
	handler := newTestHandler(t, manager, nil)
	testChoosableAgents(handler, "claude", "codex")
	named, _, err := manager.AdmitThreadAs("thread-operator", "alice", restjobs.Request{Repository: "widget", Task: "first", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if got := handler.inheritedAgent(named.Thread.ID, handler.viewerOf(restserver.Principal{ID: "operator", Role: "operator"})); got != "codex" {
		t.Fatalf("operator inherited %q from another submitter's Thread, want codex", got)
	}
	if got := handler.inheritedAgent(named.Thread.ID, handler.viewerOf(restserver.Principal{ID: "bob", Role: "submitter"})); got != "" {
		t.Fatalf("another submitter inherited %q from a Thread it does not own", got)
	}
}

func TestUnknownAgentIsRefusedOnThreadCreate(t *testing.T) {
	handler := newTestHandler(t, newAgentChoiceManager(t), nil)
	testChoosableAgents(handler, "claude", "codex")
	r := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(`{"repository":"widget","task":"Fix it.","agent":"codx"}`))
	r.Header.Set("Authorization", "Bearer "+testAPIKey)
	r.Header.Set("Idempotency-Key", "thread-typo")
	r.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, r)
	assertError(t, response, http.StatusBadRequest, "invalid_request")
	if !strings.Contains(response.Body.String(), `Unknown agent \"codx\". Choose one of: claude, codex.`) {
		t.Fatalf("refusal = %s", response.Body.String())
	}
}

func TestRequestedAgentIsOwnerOnly(t *testing.T) {
	asked := restjobs.Snapshot{Status: restjobs.StatusQueued, Request: restjobs.Request{Repository: "widget", Task: "x", Agent: "codex"}}
	statuses := map[string]agentStatus{"codex": {Label: "Codex", Ready: true}}
	if got := projectSubmitterThreadJob(asked, statuses); got.RequestedAgent != "codex" {
		t.Fatalf("owner requested_agent = %q", got.RequestedAgent)
	}
	encoded, err := json.Marshal((&Handler{}).projectThreadJobs(context.Background(), restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{asked}}, restserver.Principal{ID: "someone-else", Role: "operator"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "codex") || strings.Contains(string(encoded), "requested_agent") {
		t.Fatalf("another operator saw the requested agent: %s", encoded)
	}
}
