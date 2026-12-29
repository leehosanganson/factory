package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func asMember(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
	return w
}

// profile is what a member reads about an agent.
func (f *harnessFixture) profile(agent string) agentProfile {
	f.t.Helper()
	w := asMember(f.h, "GET", "/v1/agents/"+agent, "")
	var got agentProfile
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		f.t.Fatalf("agent %s: %d %s", agent, w.Code, w.Body)
	}
	return got
}

func TestEveryoneReadsWhatAnAgentIsFor(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	made := f.admin(200, "create", map[string]any{"name": "Writer", "worker": "worker-a", "harness": "claude", "role": "  Release notes ", "instructions": "\nBe brief.\r\n\tAsk first.\n"})
	id := made["name"].(string)
	got := f.profile(id)
	if got.Label != "Writer" || got.Program != "Claude Code" || got.Role != "Release notes" || got.Instructions != "Be brief.\n\tAsk first." || got.ProfileRevision != made["profile_revision"] || made["role"] != "Release notes" {
		t.Fatalf("profile = %+v, made %v", got, made)
	}
	// The session has the responsibility only, because it is read all the time.
	session, _ := json.Marshal(f.h.AgentChoices())
	if !strings.Contains(string(session), `"role":"Release notes"`) || strings.Contains(string(session), "Be brief") {
		t.Fatalf("session = %s", session)
	}

	// Both are there after a restart, before the computer is back.
	f = f.restart(w)
	again := f.profile(id)
	if again.Capabilities == nil || !again.Capabilities.Stale {
		t.Fatal("expected unknown tools after restart")
	}
	again.Capabilities = nil
	if again != got {
		t.Fatalf("after a restart: %+v, want %+v", again, got)
	}
	f.admin(200, "remove", map[string]any{"agent": id})
	if w := asMember(f.h, "GET", "/v1/agents/"+id, ""); w.Code != 404 {
		t.Fatalf("a removed agent: %d", w.Code)
	}
	if data, _ := os.ReadFile(f.file); strings.Contains(string(data), "Be brief") {
		t.Fatal("the instructions of a removed agent are still stored")
	}
}

func TestLimitsOfAnAgentsTexts(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	make := map[string]any{"name": "Writer", "worker": "worker-a", "harness": "claude"}
	for name, fields := range map[string]map[string]any{
		"long role":            {"role": strings.Repeat("é", 81)},
		"role of two lines":    {"role": "one\ntwo"},
		"role that turns":      {"role": "one\u202etwo"},
		"long instructions":    {"instructions": strings.Repeat("é", 4001)},
		"control instructions": {"instructions": "one\x1b[2Jtwo"},
	} {
		for key, value := range make {
			fields[key] = value
		}
		if answer := fmt.Sprint(f.admin(400, "create", fields)); !strings.Contains(answer, "invalid_request") {
			t.Errorf("%s: %s", name, answer)
		}
		delete(fields, "worker")
		delete(fields, "harness")
		fields["agent"], fields["profile_revision"] = "claude", f.profile("claude").ProfileRevision
		f.admin(400, "name", fields)
	}
	// The longest texts fit into the request, the file and its next reading, whatever they are written in.
	role, text := strings.Repeat("🎉", 80), strings.Repeat("🎉", 4000)
	id := f.admin(200, "create", map[string]any{"name": "Writer", "worker": "worker-a", "harness": "claude", "role": role, "instructions": text})["name"].(string)
	if got := f.restart().profile(id); got.Role != role || got.Instructions != text {
		t.Fatalf("%d and %d bytes after a restart", len(got.Role), len(got.Instructions))
	}
	escaped := `{"action":"name","agent":"` + id + `","name":"Writer","profile_revision":"` + f.profile(id).ProfileRevision + `","instructions":"` + strings.Repeat(`🎉`, 4000) + `"}`
	f.operator(escaped)
}

func TestEveryAgentCanHaveTheLongestTexts(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	text := strings.Repeat("<", maxAgentInstructionsRunes)
	names := map[string]agentName{}
	for i := range maxAgentNames {
		names[fmt.Sprintf("agent-%d", i)] = agentName{Name: fmt.Sprint("Agent ", i), Role: text[:maxAgentRoleRunes], Instructions: text}
	}
	f.h.harness.names = names
	if err := f.h.saveHarnessLocked(); err != nil {
		t.Fatal(err)
	}
	if next := f.restart(); len(next.h.harness.names) != maxAgentNames || next.h.harness.names["agent-7"].Instructions != text {
		t.Fatalf("%d agents after a restart", len(next.h.harness.names))
	}
}

func TestTwoAdminsChangeAnAgentAtOnce(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.create("Writer", "worker-a", "claude")
	read := f.profile(id).ProfileRevision
	f.admin(400, "name", map[string]any{"agent": id, "name": "Writer", "role": "Notes"})
	first := f.admin(200, "name", map[string]any{"agent": id, "name": "Writer", "initials": "wr", "role": "Notes", "instructions": "Be brief.", "profile_revision": read})
	if first["role"] != "Notes" || first["instructions"] != "Be brief." || first["initials"] != "WR" || first["profile_revision"] == read {
		t.Fatalf("answer = %v", first)
	}
	f.admin(409, "name", map[string]any{"agent": id, "name": "Author", "role": "Letters", "profile_revision": read})
	if got := f.profile(id); got.Label != "Writer" || got.Role != "Notes" {
		t.Fatalf("the late save won: %+v", got)
	}
	// A restart does not end the guard: the revision that was read before is still good.
	f = f.restart(w)
	// What is left out stays. An empty text is gone.
	f.admin(200, "name", map[string]any{"agent": id, "name": "Writer", "initials": "WR", "role": "", "profile_revision": first["profile_revision"]})
	if got := f.profile(id); got.Role != "" || got.Instructions != "Be brief." {
		t.Fatalf("after a change of the role: %+v", got)
	}
	// The screen from before the texts sends a name alone, and loses none of them.
	mustNameAgent(t, f.h, id, "Author", "")
	if got := f.profile(id); got.Label != "Author" || got.Instructions != "Be brief." {
		t.Fatalf("after a new name: %+v", got)
	}
}

func TestOnlyAnAdminChangesAnAgentsTexts(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	body := `{"action":"name","agent":"claude","name":"","role":"Mine","profile_revision":"` + f.profile("claude").ProfileRevision + `"}`
	if w := asMember(f.h, "POST", "/v1/harness", body); w.Code != 404 {
		t.Fatalf("a member's change: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/v1/agents/claude", nil)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 401 || f.profile("claude").Role != "" {
		t.Fatalf("signed out: %d %s", w.Code, w.Body)
	}
	if w := asMember(f.h, "GET", "/v1/agents/nobody", ""); w.Code != 404 {
		t.Fatalf("an unknown agent: %d", w.Code)
	}
}

func TestStoredTextsThatCannotBeUsedDoNotTakeTheNameAlong(t *testing.T) {
	names := readAgentNames(json.RawMessage(`{"claude":{"name":"Writer","role":"one\ntwo","instructions":"Be brief."}}`))
	if names["claude"] != (agentName{Name: "Writer"}) {
		t.Fatalf("names = %+v", names)
	}
}

// Only a Worker that says it knows briefs gets one. Another gets the run as before.
func TestAClaimCarriesWhatTheAgentIsTold(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.create("Writer", "worker-a", "claude")
	rounds(2, w)
	f.h.config.RemoteWorkerAPI.Store = &oneJobStore{}
	claim := func(more string) map[string]any {
		t.Helper()
		response := remoteRequest(f.h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"c","worker_id":"worker-a","boot_id":"boot-a","repositories":["widget"],"ready_agents":[%q]%s}`, id, more), remoteTestSecret)
		var got struct{ Harness map[string]any }
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil {
			t.Fatalf("claim: %d %s", response.Code, response.Body)
		}
		return got.Harness
	}
	if got := claim(`,"agent_briefs":true`); got["brief"] != nil {
		t.Fatalf("an agent without texts: %v", got)
	}
	f.admin(200, "name", map[string]any{"agent": id, "name": "Writer", "role": "Notes", "instructions": "Be brief.", "profile_revision": f.profile(id).ProfileRevision})
	if got := claim(""); got["brief"] != nil || got["agent"] != id {
		t.Fatalf("an older Worker: %v", got)
	}
	if got := fmt.Sprint(claim(`,"agent_briefs":true`)["brief"]); got != "map[instructions:Be brief. name:Writer role:Notes]" {
		t.Fatalf("brief = %s", got)
	}
}

// A run, here one that a schedule made, keeps the texts it started with, also when the answer to its claim got lost.
func TestPostgresARunKeepsTheTextsItStartedWith(t *testing.T) {
	f := newFilesTicket(t)
	f.h.harness.names = map[string]agentName{"codex": {Name: "Writer", Instructions: "Be brief."}}
	schedule, _, err := f.store.CreateSchedule("alice", "notes", restjobs.ScheduleInput{Cron: "0 9 * * 1", Repository: "widget", Task: "Write the notes", Assignee: &restjobs.ScheduleAssignee{Kind: "agent", Agent: "codex"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.RunScheduleNow(schedule.ID, "alice", false); err != nil {
		t.Fatal(err)
	}
	for _, now := range []string{"Be brief.", "Be long."} {
		f.h.harness.names["codex"] = agentName{Name: "Writer", Instructions: now}
		response := remoteRequest(f.h, "/v1/worker/claims", `{"claim_id":"notes","worker_id":"one","boot_id":"boot","repositories":[`+bothProjects+`],"thread_sessions":true,"agent_briefs":true`+bothAgents+`}`, remoteTestSecret)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"brief":{"name":"Writer","instructions":"Be brief."}`) {
			t.Fatalf("claim with %q now: %d %s", now, response.Code, response.Body)
		}
	}
}
