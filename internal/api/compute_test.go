package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func asAdmin(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, r)
	return w
}

func computeOf(t *testing.T, h *Handler) map[string]computeView {
	t.Helper()
	w := asAdmin(h, "GET", "/v1/compute", "")
	var list struct{ Compute []computeView }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("compute: %d %s", w.Code, w.Body)
	}
	views := map[string]computeView{}
	for _, view := range list.Compute {
		views[view.ID] = view
	}
	return views
}

func changeCompute(t *testing.T, h *Handler, status int, method, id, body, code string) {
	t.Helper()
	if w := asAdmin(h, method, "/v1/compute/"+id, body); w.Code != status || !strings.Contains(w.Body.String(), code) {
		t.Fatalf("%s %s %s: %d %s, want %d %s", method, id, body, w.Code, w.Body, status, code)
	}
}

func harnessReasons(view computeView) string {
	all := []string{}
	for _, harness := range view.Harnesses {
		all = append(all, fmt.Sprintf("%s=%v%s", harness.Name, harness.Ready, harness.Reason))
	}
	return strings.Join(all, " ")
}

func TestComputeShowsWhatAComputerCanDo(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed", "codex": "timeout", "pi": "passed"})
	now := time.Now()
	f.h.now = func() time.Time { return now }
	made := f.create("Writer", "worker-a", "claude")
	f.create("Critic", "worker-a", "codex")
	if got := harnessReasons(computeOf(t, f.h)["worker-a"]); got != "claude=falsechecking codex=falsechecking pi=true" {
		t.Fatalf("before the checks: %s", got)
	}
	rounds(2, w)
	got := computeOf(t, f.h)["worker-a"]
	if harnessReasons(got) != "claude=true codex=falsetimeout pi=true" || !got.Online || got.Paused || got.LastSeenAt == nil || !got.LastSeenAt.Equal(now) || got.Harnesses[0].Program != "Claude Code" {
		t.Fatalf("after them: %+v", got)
	}
	// The agents made for it, and those of its harnesses.
	if agents := fmt.Sprint(got.Agents); !strings.Contains(agents, "{"+made+" Writer}") || !strings.Contains(agents, "{pi Pi}") {
		t.Fatalf("agents = %s", agents)
	}
	claim := func(more string) {
		remoteRequest(f.h, "/v1/worker/claims", `{"claim_id":"c","worker_id":"worker-a","boot_id":"boot-a","repositories":["widget"]`+more+`}`, remoteTestSecret)
	}
	claim(`,"ready_agents":["claude","pi","` + made + `"],"sandboxed":true`)
	if got = computeOf(t, f.h)["worker-a"]; !got.NeedsUpdate || !got.Sandboxed {
		t.Fatalf("an older Worker: %+v", got)
	}
	claim(`,"ready_agents":["claude"],"agent_briefs":true`)
	if got = computeOf(t, f.h)["worker-a"]; got.NeedsUpdate || harnessReasons(got) != "claude=true codex=falsetimeout pi=falsecredentials_unavailable" {
		t.Fatalf("without the login of one: %+v", got)
	}
	claim(`,"ready_agents":[],"agent_briefs":true,"execution_ready":false`)
	f.h.recordWorkerReadiness("worker-a", false)
	if got = computeOf(t, f.h)["worker-a"]; harnessReasons(got) != "claude=falsenot_ready codex=falsenot_ready pi=falsenot_ready" {
		t.Fatalf("while it can run nothing: %+v", got)
	}
	seen := now
	now = now.Add(filesWorkerLifetime)
	got = computeOf(t, f.h)["worker-a"]
	if got.Online || harnessReasons(got) != "claude=falseoffline codex=falseoffline pi=falseoffline" || !got.LastSeenAt.Equal(seen) || len(got.Agents) != 2 {
		t.Fatalf("switched off: %+v", got)
	}
}

func TestAComputersNameAndPauseSurviveARestart(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	f.join("worker-b", "boot-b", map[string]string{"claude": "passed"}).report()
	changeCompute(t, f.h, 200, "PATCH", "worker-a", `{"name":"  Mac mini ","paused":true}`, `"name":"Mac mini"`)
	for _, tc := range []struct {
		status         int
		id, body, code string
	}{
		{409, "worker-b", `{"name":"mac MINI"}`, "name_taken"},
		{409, "worker-b", `{"name":"Worker-A"}`, "name_taken"},
		{400, "worker-b", `{"name":"a\nb"}`, "invalid_request"},
		{400, "worker-b", `{}`, "invalid_request"},
		{404, "worker-c", `{"paused":true}`, "not_found"},
	} {
		changeCompute(t, f.h, tc.status, "PATCH", tc.id, tc.body, tc.code)
	}
	f = f.restart(w)
	got := computeOf(t, f.h)
	if a := got["worker-a"]; len(got) != 1 || a.Name != "Mac mini" || !a.Paused || a.Online || a.LastSeenAt != nil {
		t.Fatalf("after a restart: %+v", got)
	}
	// It says who it was before, and keeps both.
	b := f.join("worker-new", "boot-n", map[string]string{"claude": "passed"})
	b.report()
	f.h.harness.mu.Lock()
	f.h.recordSandboxedLocked("worker-new", false, false, nil, "worker-a")
	f.h.harness.mu.Unlock()
	f = f.restart(b)
	if got = computeOf(t, f.h); len(got) != 1 || got["worker-new"].Name != "Mac mini" || !got["worker-new"].Paused {
		t.Fatalf("under its new ID: %+v", got)
	}
	changeCompute(t, f.h, 200, "PATCH", "worker-new", `{"name":"","paused":false}`, `"paused":false`)
	if data, _ := os.ReadFile(f.file); strings.Contains(string(data), "worker-new") {
		t.Fatalf("nothing is left to save, but: %s", data)
	}
}

// A pause that cannot be read must not turn into work.
func TestAStoredPauseThatCannotBeReadIsAnError(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	changeCompute(t, f.h, 200, "PATCH", "worker-a", `{"paused":true}`, "")
	data, _ := os.ReadFile(f.file)
	if err := os.WriteFile(f.file, []byte(strings.Replace(string(data), `"paused":true`, `"paused":"yes"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.h.loadHarnessSettings(); err == nil {
		t.Fatal("the file was taken")
	}
}

func TestForgettingAComputer(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed"})
	now := time.Now()
	f.h.now = func() time.Time { return now }
	w.report()
	id := f.create("Writer", "worker-a", "claude")
	changeCompute(t, f.h, 200, "PATCH", "worker-a", `{"name":"Mac mini","paused":true}`, "")
	changeCompute(t, f.h, 409, "DELETE", "worker-a", "", "online")
	now = now.Add(filesWorkerLifetime)
	changeCompute(t, f.h, 409, "DELETE", "worker-a", "", "has_agents")
	f.admin(200, "remove", map[string]any{"agent": id})
	changeCompute(t, f.h, 204, "DELETE", "worker-a", "", "")
	changeCompute(t, f.h, 404, "DELETE", "worker-a", "", "not_found")
	if got := computeOf(t, f.h); len(got) != 0 || len(computeOf(t, f.restart().h)) != 0 {
		t.Fatalf("still there: %+v", got)
	}
	w.report()
	if got := computeOf(t, f.h)["worker-a"]; !got.Online || got.Paused || got.Name != "" {
		t.Fatalf("back again: %+v", got)
	}
}

func TestOnlyAnAdminSeesCompute(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	for _, call := range [][3]string{{"GET", "", ""}, {"PATCH", "/worker-a", `{"paused":true}`}, {"DELETE", "/worker-a", ""}} {
		if w := asMember(f.h, call[0], "/v1/compute"+call[1], call[2]); w.Code != 404 || strings.Contains(w.Body.String(), "worker-a") {
			t.Errorf("a member's %s: %d %s", call[0], w.Code, w.Body)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, httptest.NewRequest(call[0], "/v1/compute"+call[1], strings.NewReader(call[2])))
		if w.Code != 401 {
			t.Errorf("signed out, %s: %d", call[0], w.Code)
		}
	}
	if f.h.harness.compute["worker-a"].paused {
		t.Fatal("a member paused a computer")
	}
}

func TestManyWorkerIDsKeepTheComputersOfAnAdmin(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	now := time.Now()
	f.h.now = func() time.Time { return now }
	changeCompute(t, f.h, 200, "PATCH", "worker-a", `{"paused":true}`, "")
	for i := range 5 * maxKeptWorkers {
		now = now.Add(workerIsolationLifetime)
		f.join(fmt.Sprintf("worker-%d", i), "boot", map[string]string{"claude": "passed"}).report()
	}
	if got := computeOf(t, f.h); len(got) > maxKeptWorkers || !got["worker-a"].Paused {
		t.Fatalf("%d computers, worker-a %+v", len(got), got["worker-a"])
	}
	for i := range maxKeptWorkers - 1 {
		f.h.setComputeLocked(fmt.Sprintf("kept-%d", i), computeRecord{paused: true})
	}
	changeCompute(t, f.h, 409, "PATCH", fmt.Sprintf("worker-%d", 5*maxKeptWorkers-1), `{"paused":true}`, "too_many")
	changeCompute(t, f.h, 200, "PATCH", "worker-a", `{"name":"Mac mini"}`, "")
}

// A paused computer ends the run it has, also when the answer that gave it the run got lost, and starts no other.
func TestPostgresAPausedComputerFinishesItsRunAndStartsNoOther(t *testing.T) {
	f := newFilesTicket(t)
	f.follow("widget", "codex")
	running := f.next
	ask := func(id string) postgresHTTPWorkerClaim {
		t.Helper()
		response := remoteRequest(f.h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":%q,"worker_id":"one","boot_id":"boot","repositories":[%s],"thread_sessions":true%s}`, id, bothProjects, bothAgents), remoteTestSecret)
		var got postgresHTTPWorkerClaim
		if response.Code == 200 && json.Unmarshal(response.Body.Bytes(), &got) != nil || response.Code != 200 && response.Code != 204 {
			t.Fatalf("claim: %d %s", response.Code, response.Body)
		}
		return got
	}
	run := ask("running")
	if run.Job.ID != running {
		t.Fatalf("claimed %q", run.Job.ID)
	}
	f.pause("one", true, `"running":1`)
	if again := ask("running"); again != run {
		t.Fatalf("the lost answer = %+v", again)
	}
	if response := remoteRequest(f.h, "/v1/worker/attempts/"+running+"/finish", postgresHTTPFinishBody(run), remoteTestSecret); response.Code != 200 && response.Code != 204 {
		t.Fatalf("finish: %d %s", response.Code, response.Body)
	}
	if got := computeOf(t, f.h)["one"]; got.Running != 0 || !got.Paused {
		t.Fatalf("after the run: %+v", got)
	}
	// The next run waits for the ticket's files, although another computer works.
	f.takes("one", bothProjects, bothAgents, "")
	f.follow("widget", "codex")
	f.takes("one", bothProjects, bothAgents, "")
	f.elsewhere()
	f.says("the computer with the files is paused", computePausedWait)
	f.pause("one", false, "")
	f.says("it goes on", "")
	f.takes("one", bothProjects, bothAgents, f.next)
}

// A new ticket can go anywhere. It waits only when every computer that could take it is paused.
func TestPostgresANewTicketSaysThatEveryComputerIsPaused(t *testing.T) {
	f := newFilesTicket(t)
	f.takes("one", bothProjects, bothAgents, "")
	f.takes("two", bothProjects, `,"ready_agents":["claude"]`, "")
	ticket, _, err := f.store.AdmitSessionThreadAs("new", "alice", restjobs.Request{Repository: "widget", Task: "new", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	f.thread, f.next = ticket.Thread.ID, ticket.Jobs[0].ID
	f.saysOne("nothing is paused", "")
	f.pause("one", true, "")
	f.saysOne("the only computer with the agent is paused", computePausedWait)
	f.takes("three", `"other"`, bothAgents, "")
	f.saysOne("another one lacks the project", computePausedWait)
	f.takes("two", `"other"`, bothAgents, "")
	// A limited project needs the sandbox, so an open computer without it does not count.
	f.takes("two", `"other"`, bothAgents+`,"sandboxed":true`, "")
	f.takes("one", bothProjects, bothAgents+`,"sandboxed":true`, "")
	if _, err := f.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"other"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	f.h.live.access.until = time.Time{}
	f.takes("three", bothProjects, bothAgents, "")
	f.saysOne("the open computer has no sandbox", computePausedWait)
	f.pause("one", false, "")
	f.saysOne("resumed", "")
	f.takes("one", bothProjects, bothAgents+`,"sandboxed":true`, f.next)
}

// saysOne reads the run alone.
func (f *filesTicket) saysOne(when, want string) {
	f.t.Helper()
	body := asMember(f.h, "GET", "/v1/jobs/"+f.next, "").Body.String()
	if !strings.Contains(body, f.next) || strings.Contains(body, `"waiting":`) != (want != "") || !strings.Contains(body, want) {
		f.t.Errorf("%s: %s, want %q", when, body, want)
	}
}

// pause also sees what the answer says. The agents of this fixture have no model to check, which is only possible without
// a settings file, so the file is there for the change alone.
func (f *filesTicket) pause(id string, paused bool, says string) {
	f.t.Helper()
	f.h.config.DashboardOperatorID, f.h.config.HarnessSettingsFile = "admin", f.t.TempDir()+"/harness.json"
	changeCompute(f.t, f.h, 200, "PATCH", id, fmt.Sprintf(`{"paused":%v}`, paused), says)
	f.h.config.HarnessSettingsFile = ""
}
