package restapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// admin sends one action and wants the given status. It returns the answer.
func (f *harnessFixture) admin(status int, action string, fields map[string]any) map[string]any {
	f.t.Helper()
	body := map[string]any{"action": action}
	for name, value := range fields {
		body[name] = value
	}
	data, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(string(data)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeAsDashboardOperator(w, r)
	var answer map[string]any
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &answer) != nil {
		f.t.Fatalf("%s %v: %d %s, want %d", action, fields, w.Code, w.Body, status)
	}
	return answer
}

func (f *harnessFixture) create(name, worker, setup string) string {
	f.t.Helper()
	id, _ := f.admin(200, "create", map[string]any{"name": name, "worker": worker, "harness": setup})["name"].(string)
	return id
}

func agentMaker(t *testing.T, agents map[string]string) (*harnessFixture, *testWorker) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness.json"))
	w := f.join("worker-a", "boot-a", agents)
	w.makes = true
	w.report()
	return f, w
}

// restart is the same settings file in a new Controller.
func (f *harnessFixture) restart(workers ...*testWorker) *harnessFixture {
	f.t.Helper()
	next := newHarnessFixture(f.t, f.file)
	for _, w := range workers {
		w.f = next
	}
	return next
}

func TestAnAdminMakesTwoAgentsOfOneHarness(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	first, second := f.create("Writer", "worker-a", "claude"), f.create("Critic", "worker-a", "claude")
	if first == second || !strings.HasPrefix(first, "agent-") {
		t.Fatalf("IDs %q and %q", first, second)
	}
	w.wantOffered()
	rounds(2, w)
	want := []string{first, second}
	slices.Sort(want)
	w.wantOffered(want...)
	if w.checks != 2 {
		t.Fatalf("%d checks, want one for each agent and none for the setup, which nobody uses", w.checks)
	}
	got := agentCalled(t, f.h, first)
	if got.Label != "Writer" || got.Program != "Claude Code" || got.Model != "" || !got.Ready {
		t.Fatalf("agent = %+v", got)
	}
	// The label of the setup's own agent does not change because of them.
	if own := agentCalled(t, f.h, "claude"); own.Label != "Claude Code" {
		t.Fatalf("claude = %+v", own)
	}
	// A new name leaves the ID and the check alone.
	mustNameAgent(t, f.h, first, "Author", "AU")
	if w := nameAgent(f.h, first, "", ""); w.Code != 400 {
		t.Fatalf("an agent without a name: %d", w.Code)
	}
	w.wantOffered(want...)

	f = f.restart(w)
	if got := agentCalled(t, f.h, first); got.Label != "Author" || got.Ready {
		t.Fatalf("after a restart: %+v", got)
	}
	rounds(2, w)
	w.wantOffered(want...)
}

func TestTheClaimNamesTheSetupOfAMadeAgent(t *testing.T) {
	store := &blockingHarnessStore{entered: make(chan struct{}), release: make(chan struct{})}
	close(store.release)
	h := newRemoteWorkerHandler(t, store).(*Handler)
	h.harness.agents = map[string]*agentHarness{
		"agent-1": {present: true, adapter: "claude", created: createdAgent{"worker-1", "claude"}, settings: HarnessSettings{Revision: 1, Validation: 1, Status: "passed", Confirmed: true}},
	}
	passOnTestWorker(h, "worker-1")
	store.claim = restjobs.AttemptClaim{Job: restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: "widget", Task: "work"}}, Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"}}
	response := remoteRequest(h, "/v1/worker/claims", `{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"ready_agents":["agent-1"]}`, remoteTestSecret)
	var claim struct{ Harness *WorkerHarnessReply }
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &claim) != nil || claim.Harness == nil || claim.Harness.Agent != "agent-1" || claim.Harness.Harness != "claude" {
		t.Fatalf("claim: %d %s", response.Code, response.Body)
	}
}

func TestWhoCannotMakeAnAgent(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	old := f.join("worker-old", "boot", map[string]string{"claude": "passed"})
	fixed := f.join("worker-fixed", "boot", map[string]string{"gemini": "passed"})
	fixed.makes, fixed.needsModel = true, true
	rounds(1, old, fixed)
	for _, tc := range []struct {
		name, worker, setup string
		status              int
	}{
		{"", "worker-a", "claude", 400},
		{"Claude Code", "worker-a", "claude", 409},
		{"Helper", "worker-a", "codex", 409},
		{"Helper", "worker-x", "claude", 409},
		{"Helper", "worker-old", "claude", 409},
		{"Helper", "worker-fixed", "gemini", 409},
	} {
		f.admin(tc.status, "create", map[string]any{"name": tc.name, "worker": tc.worker, "harness": tc.setup})
	}
	reasons := map[string]string{}
	for _, setup := range f.h.harnessSetupsLocked() {
		reasons[setup.Worker+"/"+setup.Harness] = setup.Reason
	}
	if want := map[string]string{"worker-a/claude": "", "worker-old/claude": "update_worker", "worker-fixed/gemini": "needs_model"}; fmt.Sprint(reasons) != fmt.Sprint(want) {
		t.Fatalf("setups %v, want %v", reasons, want)
	}
	f.create("Helper", "worker-a", "claude")
	f.admin(409, "create", map[string]any{"name": "helper", "worker": "worker-a", "harness": "claude"})
	for i := range maxCreatedAgents - 1 {
		f.create(fmt.Sprintf("Helper %d", i), "worker-a", "claude")
	}
	f.admin(409, "create", map[string]any{"name": "One more", "worker": "worker-a", "harness": "claude"})
	// The largest set still fits in the file and in one report.
	rounds(2, w)
	if f = f.restart(w); len(f.h.AgentChoices()) != maxCreatedAgents {
		t.Fatalf("%d agents after a restart", len(f.h.AgentChoices()))
	}
	rounds(2, w)
	if got := len(w.offered()); got != maxCreatedAgents {
		t.Fatalf("%d agents offered, want %d", got, maxCreatedAgents)
	}
}

func TestARemovedAgentStaysRemovedAndKeepsItsNameInHistory(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	writer := f.create("Writer", "worker-a", "claude")
	f.operator(`{"action":"save","agent":"claude","revision":0,"provider":"anthropic","model":"opus"}`)
	f.operator(`{"action":"validate","agent":"claude","revision":1,"use":true}`)
	rounds(2, w)
	w.wantOffered("claude", writer)

	f.admin(200, "remove", map[string]any{"agent": writer})
	f.admin(200, "remove", map[string]any{"agent": "claude"})
	f.admin(400, "remove", map[string]any{"agent": writer})
	f.admin(400, "remove", map[string]any{"agent": "nobody"})
	for range 2 {
		rounds(2, w)
		w.wantOffered()
		if len(w.reports) != 1 || len(f.h.AgentChoices()) != 0 {
			t.Fatalf("the Worker still has %v, the choices are %+v", w.reports, f.h.AgentChoices())
		}
		statuses := f.h.agentStatuses()
		if got := waitingFor(writer, agentLabel(writer, statuses), statuses); got != "Writer was removed. Choose another agent." {
			t.Fatalf("its waiting ticket says %q", got)
		}
		if got := f.h.agentChoiceError("claude"); got != "Claude Code was removed. Choose another agent." {
			t.Fatalf("a new ticket for it says %q", got)
		}
		f = f.restart(w)
	}
	// The setup is still there, and the name is free.
	w.report()
	f.create("Writer", "worker-a", "claude")
	rounds(2, w)
	if len(w.offered()) != 1 {
		t.Fatalf("offered %v", w.offered())
	}
}

func TestOnlyTheLastRemovedAgentsAreKept(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	f.admin(200, "remove", map[string]any{"agent": "claude"})
	for i := range maxRemovedAgents + 3 {
		f.admin(200, "remove", map[string]any{"agent": f.create(fmt.Sprintf("Agent number %d", i), "worker-a", "claude")})
	}
	w.report()
	statuses := f.h.agentStatuses()
	if len(statuses) != maxRemovedAgents || !statuses["claude"].Removed {
		t.Fatalf("%d removed agents, claude %+v", len(statuses), statuses["claude"])
	}
}

func TestAMadeAgentWaitsForItsComputer(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.create("Writer", "worker-a", "claude")
	rounds(2, w)
	// Another computer with the same setup does not get the agent.
	other := f.join("worker-b", "boot-b", map[string]string{"claude": "passed"})
	other.makes = true
	rounds(2, other)
	other.wantOffered()
	// The setup leaves the computer, and comes back.
	body, _ := json.Marshal(harnessReport{WorkerID: "worker-a", BootID: "boot-a2", CreatedAgents: true, Agents: []harnessAgentReport{{Name: "codex", Adapter: "codex", Result: "idle"}}})
	if response := remoteRequest(f.h, "/v1/worker/harness", string(body), remoteTestSecret); response.Code != 200 {
		t.Fatal(response.Body)
	}
	w.wantOffered()
	if got := agentCalled(t, f.h, id); got.Ready || got.Label != "Writer" {
		t.Fatalf("while its setup is away: %+v", got)
	}
	w.reports, w.boot = map[string]*harnessAgentReport{}, "boot-a3"
	rounds(3, w)
	w.wantOffered(id)
	// The computer gets a new ID and names the old one, so its agents move with it.
	f = f.restart(w)
	renamed := f.join("worker-new", "boot-n", map[string]string{"claude": "passed"})
	renamed.makes = true
	f.h.harness.mu.Lock()
	f.h.recordSandboxedLocked("worker-new", false, true, nil, "worker-a")
	f.h.harness.mu.Unlock()
	rounds(3, renamed)
	renamed.wantOffered(id)
	if f = f.restart(); f.h.harness.agents[id].created.worker != "worker-new" {
		t.Fatal("the new computer was not saved")
	}
}

// An agent an admin made belongs to one computer, so a report from another one changes nothing.
func TestAWorkerCannotSpeakForAnothersAgent(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.create("Writer", "worker-a", "claude")
	rounds(2, w)
	for _, setup := range []string{"", "claude"} {
		body, _ := json.Marshal(harnessReport{WorkerID: "worker-b", BootID: "b", CreatedAgents: true, Agents: []harnessAgentReport{{Name: id, Harness: setup, Adapter: "claude", Revision: 1, Validation: 1, Result: "passed"}}})
		if response := remoteRequest(f.h, "/v1/worker/harness", string(body), remoteTestSecret); response.Code != 200 || strings.Contains(response.Body.String(), `"passed"`) {
			t.Fatalf("report: %d %s", response.Code, response.Body)
		}
		if got := f.join("worker-b", "b", nil).offered(); len(got) != 0 {
			t.Fatalf("worker-b may take jobs for %v", got)
		}
	}
	w.wantOffered(id)
}

// Every agent of today keeps its ID and its saved model, until the admin takes the model away.
func TestASavedModelGoesOnlyWhenTheAdminRemovesIt(t *testing.T) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness.json"))
	w := f.join("worker-a", "boot-a", map[string]string{"claude": "passed"})
	w.report()
	f.operator(`{"action":"save","agent":"claude","revision":0,"provider":"anthropic","model":"opus"}`)
	f.operator(`{"action":"validate","agent":"claude","revision":1,"use":true}`)
	rounds(2, w)
	// An old Worker cannot run without one.
	f.admin(409, "save", map[string]any{"agent": "claude", "revision": 1})
	w.makes = true
	f = f.restart(w)
	rounds(2, w)
	w.wantOffered("claude")
	if got := agentCalled(t, f.h, "claude"); got.Model != "opus" {
		t.Fatalf("after the update: %+v", got)
	}
	f.admin(200, "save", map[string]any{"agent": "claude", "revision": 1})
	w.wantOffered("claude")
	if got := agentCalled(t, f.h, "claude"); got.Model != "opus" {
		t.Fatalf("before the program's own model is tested: %+v", got)
	}
	f.operator(`{"action":"validate","agent":"claude","revision":2,"use":true}`)
	rounds(2, w)
	w.wantOffered("claude")
	if got := agentCalled(t, f.h, "claude"); got.Model != "" {
		t.Fatalf("after its test: %+v", got)
	}

	f = f.restart(w)
	rounds(2, w)
	w.wantOffered("claude")
	// A Controller from before records reads only the agents that have a model.
	data, _ := os.ReadFile(f.file)
	var before struct{ Agents map[string]json.RawMessage }
	if json.Unmarshal(data, &before) != nil || len(before.Agents) != 0 {
		t.Fatalf("settings file = %s", data)
	}
}

func TestAnAgentWithoutAModelTakesTheKeyOfItsProgramsProvider(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed", "pi": "passed"})
	w.keys = []string{"anthropic"}
	w.reports = map[string]*harnessAgentReport{}
	w.report()
	store, err := newModelKeyStore(filepath.Join(t.TempDir(), "keys.json"), [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	f.h.harness.keyStore, f.h.harness.keys = store, map[string]modelKey{}
	claude, pi := f.create("Writer", "worker-a", "claude"), f.create("Helper", "worker-a", "pi")
	rounds(2, w)
	f.admin(400, "save", map[string]any{"agent": pi, "revision": 1, "api_key": "made-up-key-value"})
	f.admin(400, "save", map[string]any{"agent": claude, "revision": 1, "provider": "anthropic", "model": "opus"})
	f.admin(200, "save", map[string]any{"agent": claude, "revision": 1, "api_key": "made-up-key-value"})
	f.h.harness.mu.Lock()
	_, claudeKey := f.h.workerSettingsLocked("worker-a", claude)
	_, piKey := f.h.workerSettingsLocked("worker-a", pi)
	f.h.harness.mu.Unlock()
	if claudeKey != "made-up-key-value" || piKey != "" {
		t.Fatalf("keys: claude %q, pi %q", claudeKey, piKey)
	}
	rounds(2, w)
	if got := w.offered(); !slices.Contains(got, claude) {
		t.Fatalf("offered %v, want it back after its new key", got)
	}
}

// Nobody has to press anything after a failure: the agent is used when a later check passes.
func TestAMadeAgentThatFailedIsUsedOnceItPasses(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "authentication_rejected"})
	id := f.create("Writer", "worker-a", "claude")
	rounds(2, w)
	w.wantOffered()
	w.agents["claude"] = "passed"
	revision := f.h.harness.agents[id].settings.Revision
	f.admin(200, "validate", map[string]any{"agent": id, "revision": revision})
	rounds(2, w)
	w.wantOffered(id)
	// The owner changed the program on the computer and restarted the Worker.
	w.agents["claude"], w.boot = "model_unavailable", "boot-a2"
	rounds(3, w)
	w.wantOffered()
	w.agents["claude"], w.boot = "passed", "boot-a3"
	rounds(3, w)
	w.wantOffered(id)
	if fmt.Sprint(f.h.harness.agents[id].created) != "{worker-a claude}" {
		t.Fatal("the agent lost its computer")
	}
}

func TestTheLongestAgentsStillFitInTheSettingsFile(t *testing.T) {
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness.json"))
	setups := map[string]string{}
	for i := range maxHarnessAgents {
		setups[fmt.Sprintf("%s%02d", strings.Repeat("s", 62), i)] = "passed"
	}
	worker := strings.Repeat("w", 128)
	w := f.join(worker, "boot", setups)
	w.makes, w.adapter = true, "claude"
	w.report()
	named := 0
	name := func() string {
		named++
		return strings.Repeat("\U00020000", maxAgentNameRunes-2) + fmt.Sprintf("%02d", named)
	}
	setup := slices.Min(slices.Collect(maps.Keys(setups)))
	for range maxRemovedAgents {
		f.admin(200, "remove", map[string]any{"agent": f.create(name(), worker, setup)})
	}
	for own := range setups {
		mustNameAgent(t, f.h, own, name(), "")
	}
	for range maxCreatedAgents {
		f.create(name(), worker, setup)
	}
	want := maxHarnessAgents + maxCreatedAgents
	if f = f.restart(w); len(f.h.harness.names) != want {
		t.Fatalf("%d names after a restart, want %d", len(f.h.harness.names), want)
	}
}
