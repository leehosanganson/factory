package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

var testAgent = ActingAgent{ID: "0123456789abcdef", Name: "Claude"}

// asAgent sends a request of the world from the person's connected agent.
func (w *leakWorld) asAgent(caller leakCaller, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	return w.asAgentAt(caller, method, path, body, 1)
}

// asAgentAt is asAgent for a change that starts from a revision.
func (w *leakWorld) asAgentAt(caller leakCaller, method, path, body string, revision int) *httptest.ResponseRecorder {
	w.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(WithAgent(r.Context(), testAgent))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		r.Header.Set("Idempotency-Key", w.key())
		r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, revision))
	}
	recorder := httptest.NewRecorder()
	switch {
	case !caller.dashboard:
		r.Header.Set("Authorization", "Bearer "+namedPrincipalToken(caller.id))
		w.handler.ServeHTTP(recorder, r)
	case caller.id == "admin":
		w.handler.ServeAsDashboardOperator(recorder, r)
	default:
		w.handler.ServeAsDashboardSubmitter(recorder, r, restserver.Principal{ID: caller.id, Role: "submitter"})
	}
	return recorder
}

// The list is written out so that opening a route to connected agents is always a decision someone reads.
func TestRoutesOpenToAgents(t *testing.T) {
	want := map[string]string{
		"/v1/notifications":                        "GET",
		"/v1/people":                               "GET",
		"/v1/digest":                               "GET",
		"/v1/project-groups":                       "GET, POST",
		"/v1/project-groups/{id}":                  "PUT",
		"/v1/project-folders/{alias}":              "PUT",
		"/v1/goals":                                "GET, POST",
		"/v1/goals/{id}":                           "GET, PUT",
		"/v1/calendar":                             "GET",
		"/v1/events":                               "POST",
		"/v1/events/{id}":                          "GET, PUT, DELETE",
		"/v1/events/{id}/occurrences/{date}":       "PUT, DELETE",
		"/v1/schedules":                            "GET, POST",
		"/v1/schedules/{id}":                       "GET, PATCH, DELETE",
		"/v1/schedules/{id}/runs":                  "GET",
		"/v1/schedules/{id}/run":                   "POST",
		"/v1/threads":                              "GET, POST",
		"/v1/threads/{id}":                         "GET",
		"/v1/threads/{id}/proof/{key}":             "GET",
		"/v1/threads/{id}/entries":                 "GET",
		"/v1/threads/{id}/comments":                "POST",
		"/v1/threads/{id}/complete":                "POST",
		"/v1/threads/{id}/goal":                    "PUT",
		"/v1/threads/{id}/owner":                   "PUT",
		"/v1/threads/{id}/blockers":                "GET",
		"/v1/threads/{id}/blockers/{blocker_id}":   "PUT, DELETE",
		"/v1/threads/{id}/agent":                   "PUT",
		"/v1/threads/{id}/due-date":                "PUT",
		"/v1/threads/{id}/position":                "PUT",
		"/v1/threads/{id}/priority":                "PUT",
		"/v1/threads/{id}/labels":                  "PUT",
		"/v1/threads/{id}/criteria":                "POST",
		"/v1/threads/{id}/criteria/{cid}":          "PUT, DELETE",
		"/v1/threads/{id}/criteria/{cid}/position": "PUT",
		"/v1/threads/{id}/tasks/start":             "POST",
		"/v1/threads/{id}/tasks/stop":              "POST",
		"/v1/threads/{id}/tasks/{task}/retry":      "POST",
		"/v1/threads/{id}/tasks":                   "GET, POST",
		"/v1/threads/{id}/assets/{asset_id}":       "PUT, DELETE",
		"/v1/jobs/{id}":                            "GET",
		"/v1/jobs/{id}/cancel":                     "POST",
		"/v1/folder/notebooks":                     "GET, POST",
		"/v1/folder/notebooks/search":              "GET",
		"/v1/folder/notebooks/{name}/pages":        "GET",
		"/v1/folder/notebooks/{name}/pages/{file}": "GET, PUT",
	}
	got := map[string]string{}
	for _, route := range routes {
		if route.agents == "" {
			continue
		}
		got[route.path] = route.agents
		for _, method := range strings.Split(route.agents, ", ") {
			if !slices.Contains(strings.Split(route.methods, ", "), method) {
				t.Errorf("%s is open to agents for %s, which it does not take", route.path, method)
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("open to agents:\n%v\nwant\n%v", got, want)
	}
}

// Every other route and method answers a connected agent with one refusal, also when an admin connected it.
func TestAgentsAreRefusedEveryOtherRoute(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	for _, route := range routes {
		if route.callers&(dashboardAdmin|dashboardSubmitter) == 0 {
			continue
		}
		path := strings.NewReplacer("{id}", "x", "{name}", openNotebook, "{file}", "p.md", "{alias}", "widget", "{path...}", "x/y").Replace(route.path)
		if strings.Contains(path, "{") {
			path = path[:strings.Index(path, "{")] + "x"
		}
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			if found, _, ok := findRoute(path); ok && found.agentTakes(method) {
				continue
			}
			for _, caller := range []leakCaller{adminHere, aliceHere} {
				if code := w.asAgent(caller, method, path, "{}").Code; code != http.StatusForbidden && code != http.StatusNotFound {
					t.Errorf("%s's agent: %s %s answered %d", caller, method, path, code)
				}
			}
		}
	}
}

func TestBacklogPlacement(t *testing.T) {
	w := newLeakWorld(t)
	id := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Later","start":false,"backlog":true}`)
	path := "/v1/threads/" + id
	if !strings.Contains(w.must(aliceHere, "GET", path, "").Body.String(), `"backlog":true`) {
		t.Fatal("missing backlog")
	}
	assertError(t, w.ask(bobHere, "PUT", path+"/position", `{"backlog":false}`), 404, "not_found")
	if answer := w.asAgent(aliceHere, "PUT", path+"/position", `{"backlog":false}`); answer.Code != 200 || !strings.Contains(answer.Body.String(), `"backlog":false`) {
		t.Fatalf("move %d %s", answer.Code, answer.Body)
	}
	w.must(aliceHere, "PUT", path+"/working", `{"working":true}`)
	if answer := w.ask(aliceHere, "PUT", path+"/position", `{"backlog":true}`); answer.Code != 409 {
		t.Fatalf("stale move %d", answer.Code)
	}
}

func TestBacklogHandoff(t *testing.T) {
	w := newLeakWorld(t)
	id := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Later","start":false}`)
	path := "/v1/threads/" + id
	give := func() int { return w.asAgent(aliceHere, "PUT", path+"/owner", `{"owner":"bob","backlog":true}`).Code }
	w.must(aliceHere, "PUT", path+"/working", `{"working":true}`)
	if code := give(); code != 409 {
		t.Fatalf("handoff while working: %d", code)
	}
	if body := w.must(aliceHere, "GET", path, "").Body.String(); !strings.Contains(body, `"owner":"alice"`) || strings.Contains(body, `"backlog":true`) {
		t.Fatal("refused handoff changed ticket")
	}
	w.must(aliceHere, "PUT", path+"/working", `{"working":false}`)
	if code := give(); code != 200 {
		t.Fatalf("handoff: %d", code)
	}
	if body := w.must(bobHere, "GET", path, "").Body.String(); !strings.Contains(body, `"owner":"bob"`) || !strings.Contains(body, `"backlog":true`) {
		t.Fatal("incomplete handoff")
	}
}

func TestAgentTicketNamesTheAgent(t *testing.T) {
	w := newLeakWorld(t)
	filed := w.asAgent(aliceHere, "POST", "/v1/threads", `{"repository":"widget","task":"Tidy the shed","start":false}`)
	var made struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if filed.Code != http.StatusCreated && filed.Code != http.StatusAccepted || json.Unmarshal(filed.Body.Bytes(), &made) != nil || made.Thread.ID == "" {
		t.Fatalf("file %d %s", filed.Code, filed.Body)
	}
	path := "/v1/threads/" + made.Thread.ID
	if answer := w.asAgent(aliceHere, "POST", path+"/comments", `{"body":"I looked at it."}`); answer.Code >= 300 {
		t.Fatalf("comment %d %s", answer.Code, answer.Body)
	}
	if body := w.must(aliceHere, "GET", path, "").Body.String(); !strings.Contains(body, `"via":"Claude","via_for":"Alice`) {
		t.Errorf("ticket does not name the agent: %s", body)
	}
	if body := w.must(aliceHere, "GET", path+"/entries", "").Body.String(); !strings.Contains(body, `"via":"Claude"`) {
		t.Errorf("comment does not name the agent: %s", body)
	}
	if body := w.must(bobHere, "GET", path, "").Body.String(); !strings.Contains(body, `"via":"Claude","via_for":"Alice`) {
		t.Errorf("a teammate does not see the agent: %s", body)
	}
	// A person's own ticket and comment name none.
	own := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Mine","start":false}`)
	w.must(aliceHere, "POST", "/v1/threads/"+own+"/comments", `{"body":"Mine too."}`)
	for _, path := range []string{"/v1/threads/" + own, "/v1/threads/" + own + "/entries"} {
		if body := w.must(aliceHere, "GET", path, "").Body.String(); strings.Contains(body, `"via"`) {
			t.Errorf("%s names an agent: %s", path, body)
		}
	}
	if answer := w.asAgent(aliceHere, "POST", path+"/complete", ""); answer.Code >= 300 {
		t.Errorf("an agent may close a ticket without work: %d %s", answer.Code, answer.Body)
	}
}

func TestConnectedAgentStartsForItsUser(t *testing.T) {
	w := newLeakWorld(t)
	id := w.ticket("alice", "", "widget", "Paint")
	answer := w.asAgent(aliceHere, "PUT", "/v1/threads/"+id+"/agent", `{"agent":"automatic"}`)
	if answer.Code != http.StatusOK || !strings.Contains(answer.Body.String(), `"owner":"alice"`) {
		t.Fatalf("connected agent start: %d %s", answer.Code, answer.Body)
	}
}

func TestAgentStartsWorkOnlyThroughATicket(t *testing.T) {
	w := newLeakWorld(t)
	thread, _ := w.run("alice", "widget", "Paint")
	assertError(t, w.asAgent(aliceHere, "PUT", "/v1/threads/"+thread+"/agent", `{"agent":"automatic","start":false}`), http.StatusForbidden, "agent_not_allowed")
	assertError(t, w.asAgent(aliceHere, "POST", "/v1/threads", `{"repository":"widget","task":"Go"}`), http.StatusForbidden, "agent_not_allowed")
	assertError(t, w.asAgent(aliceHere, "POST", "/v1/threads", `{"repository":"widget","task":"Go","start":true}`), http.StatusForbidden, "agent_not_allowed")
}

// A remark on a finished result must not send the ticket back to work unless the agent says so.
func TestAgentCommentStartsWorkOnlyWhenItSaysSo(t *testing.T) {
	w := newLeakWorld(t)
	thread, _ := w.run("alice", "widget", "Paint the fence")
	path := "/v1/threads/" + thread + "/comments"
	comment := func(body string) (started bool) {
		t.Helper()
		answer := w.asAgent(aliceHere, "POST", path, body)
		if answer.Code != http.StatusOK {
			t.Fatalf("comment %d %s", answer.Code, answer.Body)
		}
		return strings.Contains(answer.Body.String(), `"started_job_id"`)
	}
	w.finish(restjobs.StatusSucceeded, "fence")
	for _, body := range []string{`{"body":"Looks good, thanks"}`, `{"body":"Thanks @codex"}`, `{"body":"Fine","start":false}`} {
		if comment(body) {
			t.Errorf("%s started work", body)
		}
	}
	snapshot, err := w.store.GetThread(thread)
	w.check(err)
	replies, err := w.store.ThreadReplies(context.Background(), thread)
	w.check(err)
	if len(snapshot.Jobs) != 1 || len(replies) != 0 {
		t.Errorf("%d runs and %d replies, want the first run only", len(snapshot.Jobs), len(replies))
	}
	if !comment(`{"body":"Use blue","start":true}`) {
		t.Error("the agent asked for work and none started")
	}
	w.finish(restjobs.StatusFailed, "fence")
	if comment(`{"body":"Never mind"}`) {
		t.Error("a remark on failed work started it again")
	}
	// A person can ask for the same, and starts work when they do not.
	if answer := w.must(aliceHere, "POST", path, `{"body":"Later","start":false}`); strings.Contains(answer.Body.String(), "started_job_id") {
		t.Errorf("a person's note started work: %s", answer.Body)
	}
	if answer := w.must(aliceHere, "POST", path, `{"body":"Again"}`); !strings.Contains(answer.Body.String(), "started_job_id") {
		t.Errorf("a person's comment started nothing: %s", answer.Body)
	}
}

func TestAgentCannotAcceptAResultOrSteer(t *testing.T) {
	w := newLeakWorld(t)
	thread, job := w.run("alice", "widget", "Paint the fence")
	path := "/v1/threads/" + thread
	assertError(t, w.asAgent(aliceHere, "POST", path+"/complete", ""), http.StatusForbidden, "agent_not_allowed") // Still running.
	for _, body := range []string{
		`{"body":"Stop that","steer_job_id":"` + job + `"}`,
		`{"body":"Stop that","steer_job_id":"` + job + `","stop":true}`,
	} {
		assertError(t, w.asAgent(aliceHere, "POST", path+"/comments", body), http.StatusForbidden, "agent_not_allowed")
	}
	w.finish(restjobs.StatusSucceeded, "fence")
	for _, caller := range []leakCaller{aliceHere, adminHere} {
		assertError(t, w.asAgent(caller, "POST", path+"/complete", ""), http.StatusForbidden, "agent_not_allowed")
	}
	if answer := w.ask(bobHere, "GET", path, ""); strings.Contains(answer.Body.String(), "completed_at") {
		t.Errorf("the ticket was closed: %s", answer.Body)
	}
	// A ticket the person may not change says nothing about its work.
	assertError(t, w.asAgent(bobHere, "POST", path+"/complete", ""), http.StatusNotFound, "not_found")
}

// Work that starts while an agent closes a ticket keeps it open, or nobody would look at the result.
func TestAgentCannotCloseATicketWhoseWorkJustStarted(t *testing.T) {
	w := newLeakWorld(t)
	fresh := w.created(aliceHere, "/v1/threads", `{"repository":"widget","task":"Tidy the shed","start":false}`)
	failed, _ := w.run("alice", "widget", "Paint the fence")
	w.finish(restjobs.StatusFailed, "fence")
	for name, thread := range map[string]string{"first run": fresh, "next run": failed} {
		w.store.beforeClose = func() {
			_, _, _, err := w.store.AdmitThreadJobAs(thread, w.key(), "alice", restjobs.Request{Repository: "widget", Task: "Go on"})
			w.check(err)
		}
		assertError(t, w.asAgent(aliceHere, "POST", "/v1/threads/"+thread+"/complete", ""), http.StatusConflict, "thread_changed")
		snapshot, err := w.store.GetThread(thread)
		w.check(err)
		if snapshot.Thread.CompletedAt != nil {
			t.Errorf("%s: the ticket was closed", name)
		}
	}
}

// The main folder decides who sees a project, so an agent can neither choose it nor move it away.
func TestAgentCannotChangeWhoSeesAProject(t *testing.T) {
	w := newLeakWorld(t)
	assertError(t, w.asAgent(aliceHere, "POST", groupsPath, `{"name":"Plan","folder":"widget"}`), http.StatusForbidden, "agent_not_allowed")
	w.wantSees(aliceHere)
	id := w.group(aliceHere, "Plan", "widget", openNotebook)
	assertError(t, w.asAgent(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"Plan","main":"`+openNotebook+`","revision":1}`), http.StatusForbidden, "agent_not_allowed")
	assertError(t, w.asAgent(aliceHere, "PUT", "/v1/project-folders/widget", moveBody("", id)), http.StatusForbidden, "agent_not_allowed")
	w.wantSees(aliceHere, "Plan*: widget(main) "+openNotebook)
	// It may rename the project and move other folders.
	if answer := w.asAgent(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"Plans","revision":1}`); answer.Code != http.StatusOK {
		t.Fatalf("rename %d %s", answer.Code, answer.Body)
	}
	if answer := w.asAgent(aliceHere, "PUT", "/v1/project-folders/"+openNotebook, moveBody("", id)); answer.Code != http.StatusOK {
		t.Fatalf("move %d %s", answer.Code, answer.Body)
	}
	w.wantSees(aliceHere, "Plans*: widget(main)")
}

// An agent sees what its person sees. A limited project is a missing one, whatever the agent asks.
func TestAgentSeesNoMoreThanItsPerson(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedWork()
	w.limit("alice")
	for _, path := range []string{"/v1/threads?scope=project", "/v1/digest", "/v1/goals", groupsPath, "/v1/notifications", "/v1/folder/notebooks", "/v1/people"} {
		if body := w.asAgent(bobHere, "GET", path, "").Body.String(); strings.Contains(body, leakMarker) {
			t.Errorf("%s tells bob's agent about the limited project: %s", path, body)
		}
	}
	answer := w.asAgent(bobHere, "POST", "/v1/threads", `{"repository":"`+limitedProject+`","task":"Look","start":false}`)
	missing := w.asAgent(bobHere, "POST", "/v1/threads", `{"repository":"no-such","task":"Look","start":false}`)
	if answer.Code != missing.Code || answer.Body.String() != missing.Body.String() {
		t.Errorf("a limited project answers %d %s, a missing one %d %s", answer.Code, answer.Body, missing.Code, missing.Body)
	}
}

// scheduleCalls is every way to read or change one schedule.
func scheduleCalls(id string) []struct{ method, path, body string } {
	path := "/v1/schedules/" + id
	return []struct{ method, path, body string }{
		{"GET", path, ""}, {"GET", path + "/runs?limit=5", ""}, {"POST", path + "/run", ""}, {"PATCH", path, `{"action":"pause"}`},
		{"PATCH", path, `{"action":"edit","repository":"widget","task":"Mine","cron":"0 9 * * 1"}`}, {"DELETE", path, ""},
	}
}

func readSchedule(t *testing.T, answer *httptest.ResponseRecorder, code int) scheduleResponse {
	t.Helper()
	var schedule scheduleResponse
	if err := json.Unmarshal(answer.Body.Bytes(), &schedule); answer.Code != code || err != nil {
		t.Fatalf("schedule %d %s, want %d", answer.Code, answer.Body, code)
	}
	return schedule
}

func TestAdminsAgentManagesSchedules(t *testing.T) {
	w := newLeakWorld(t)
	made := w.asAgent(adminHere, "POST", "/v1/schedules", `{"repository":"widget","task":"Water the plants\nAll of them","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`)
	var created struct {
		Schedule scheduleResponse `json:"schedule"`
	}
	if err := json.Unmarshal(made.Body.Bytes(), &created); made.Code != http.StatusCreated || err != nil || created.Schedule.Task != "Water the plants\nAll of them" || created.Schedule.Owner != "admin" {
		t.Fatalf("create %d %s", made.Code, made.Body)
	}
	path := "/v1/schedules/" + created.Schedule.ID
	// The dashboard's own list says neither what a schedule does nor where.
	if body := w.asAgent(adminHere, "GET", "/v1/schedules", "").Body.String(); !strings.Contains(body, `"repository":"widget","task":"Water the plants\n`) {
		t.Errorf("the agent's list: %s", body)
	}
	if body := w.must(adminHere, "GET", "/v1/schedules", "").Body.String(); strings.Contains(body, "Water") {
		t.Errorf("the dashboard's list changed: %s", body)
	}

	edit := `{"action":"edit","repository":"widget","task":"Water the plants","cron":"30 8 * * 1-5"}`
	edited := readSchedule(t, w.asAgentAt(adminHere, "PATCH", path, edit, 1), http.StatusOK)
	if edited.Revision != 2 || edited.Cron != "30 8 * * 1-5" || edited.Assignee != created.Schedule.Assignee {
		t.Errorf("edited %+v", edited)
	}
	// An old revision changes nothing, whatever the change is.
	for _, call := range scheduleCalls(created.Schedule.ID) {
		if call.method == "PATCH" || call.method == "DELETE" {
			assertError(t, w.asAgentAt(adminHere, call.method, path, call.body, 1), http.StatusConflict, "revision_conflict")
		}
	}
	if now := readSchedule(t, w.asAgent(adminHere, "GET", path, ""), http.StatusOK); now.Revision != 2 || now.Status != restjobs.ScheduleActive || now.Task != edited.Task {
		t.Errorf("an old revision left %+v", now)
	}

	if paused := readSchedule(t, w.asAgentAt(adminHere, "PATCH", path, `{"action":"pause"}`, 2), http.StatusOK); paused.Status != restjobs.SchedulePaused || paused.NextRunAt != nil {
		t.Errorf("paused %+v", paused)
	}
	if ran := w.asAgent(adminHere, "POST", path+"/run", ""); ran.Code != http.StatusCreated {
		t.Errorf("run now %d %s", ran.Code, ran.Body)
	}
	if runs := w.asAgent(adminHere, "GET", path+"/runs?limit=5", "").Body.String(); strings.Count(runs, `"status":"ticket"`) != 1 {
		t.Errorf("runs %s", runs)
	}
	if removed := readSchedule(t, w.asAgentAt(adminHere, "DELETE", path, "", 3), http.StatusOK); removed.Status != restjobs.ScheduleRemoved {
		t.Errorf("removed %+v", removed)
	}
}

// Only the admin has schedules in the dashboard, so a member's agent has none either, not even its person's own.
func TestMembersAgentHasNoSchedules(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	own := w.open["bob"].schedule
	assertError(t, w.asAgent(bobHere, "GET", "/v1/schedules", ""), http.StatusNotFound, "not_found")
	assertError(t, w.asAgent(bobHere, "POST", "/v1/schedules", `{"repository":"widget","task":"Mine","cron":"0 9 * * 1"}`), http.StatusNotFound, "not_found")
	for _, call := range scheduleCalls(own) {
		assertError(t, w.asAgent(bobHere, call.method, call.path, call.body), http.StatusNotFound, "not_found")
	}
	if now := readSchedule(t, w.asAgent(adminHere, "GET", "/v1/schedules/"+own, ""), http.StatusOK); now.Revision != 1 || now.Status != restjobs.ScheduleActive {
		t.Errorf("bob's agent changed it: %+v", now)
	}
}

// The schedule routes also take tokens, whose people see only some projects. An agent mark must not open a hidden one:
// a schedule there answers like one that does not exist.
func TestAgentSeesNoScheduleOfAHiddenProject(t *testing.T) {
	w := newLeakWorld(t)
	bob := leakCaller{"bob", false}
	id, _ := w.scheduleOf(bob, limitedProject, `{"kind":"automatic"}`)
	if answer := w.asAgent(bob, "GET", "/v1/schedules/"+id, ""); answer.Code != http.StatusOK {
		t.Fatalf("before the project is limited: %d %s", answer.Code, answer.Body)
	}
	w.limit("alice")
	const unknown = "00000000-0000-0000-0000-000000000000"
	missing := scheduleCalls(unknown)
	for i, call := range scheduleCalls(id) {
		hidden, none := w.asAgent(bob, call.method, call.path, call.body), w.asAgent(bob, missing[i].method, missing[i].path, missing[i].body)
		if hidden.Code != http.StatusNotFound || hidden.Body.String() != none.Body.String() {
			t.Errorf("%s %s: hidden %d %s, missing %d %s", call.method, call.path, hidden.Code, hidden.Body, none.Code, none.Body)
		}
	}
	if body := w.asAgent(bob, "GET", "/v1/schedules", "").Body.String(); body != "{\"schedules\":[]}\n" {
		t.Errorf("the list names it: %s", body)
	}
}

// sendAgent is send from admin's connected agent.
func (x *liveHarness) sendAgent(method, path, body string) (int, []byte) {
	x.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(WithAgent(r.Context(), testAgent))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	x.handler.ServeAsDashboardOperator(w, r)
	return w.Code, w.Body.Bytes()
}

const agentPagePath = "/v1/folder/notebooks/plan/pages/welcome.md"

func pageBody(content, base string) string {
	data, _ := json.Marshal(map[string]string{"content": content, "base_hash": base})
	return string(data)
}

func TestAgentPageChangeWaitsForAPerson(t *testing.T) {
	const before, after = "# Shed\n\nBuy nails.\n\nPaint it.\n", "# Shed\n\nBuy screws.\n\nPaint it.\n"
	x := newFolderLiveHarness(t, before)
	status, data := x.sendAgent("PUT", agentPagePath, pageBody(after, textHash(before)))
	if status != http.StatusOK || string(data) != "{\"suggested\":1}\n" {
		t.Fatalf("propose %d %s", status, data)
	}
	if x.pages.disk() != before || x.pages.saveCount() != 0 {
		t.Fatalf("the page changed without a person: %q", x.pages.disk())
	}
	snapshot := x.open("admin")
	if snapshot.Text != before || len(snapshot.Suggestions) != 1 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	suggestion := snapshot.Suggestions[0]
	if suggestion.Author.Kind != livepage.KindAgent || !strings.HasPrefix(suggestion.Author.Name, "Claude") || suggestion.Status != livepage.SuggestionOpen {
		t.Fatalf("suggestion %+v", suggestion)
	}
	status, _, data = x.send("admin", http.MethodPost, livePath+"/suggestions/"+suggestion.ID+"/keep", "k1", `{"epoch":"`+snapshot.Epoch+`"}`)
	if status != http.StatusOK || x.open("admin").Text != after {
		t.Fatalf("keep %d %s, text %q", status, data, x.open("admin").Text)
	}
	x.save("admin", snapshot, "s1")
	credits := projectsfolder.DecodeContributors(x.pages.credits[len(x.pages.credits)-1])
	if x.pages.disk() != after || len(credits) != 1 || credits[0].Person != "admin" || !strings.HasPrefix(credits[0].Label, "Claude") || credits[0].Direct {
		t.Fatalf("saved %q by %+v", x.pages.disk(), credits)
	}
}

// The history refuses a name with @, < or >, and would then lose who made the change.
func TestAgentPageCreditKeepsAPersonsUnusualName(t *testing.T) {
	x := newFolderLiveHarness(t, "One\n")
	x.handler.config.People = []Person{{ID: "admin", Name: "Mira <the> @boss"}}
	if status, data := x.sendAgent("PUT", agentPagePath, pageBody("Two\n", textHash("One\n"))); status != http.StatusOK {
		t.Fatalf("propose %d %s", status, data)
	}
	snapshot := x.open("admin")
	x.send("admin", http.MethodPost, livePath+"/suggestions/"+snapshot.Suggestions[0].ID+"/keep", "k1", `{"epoch":"`+snapshot.Epoch+`"}`)
	x.save("admin", snapshot, "s1")
	credits := projectsfolder.DecodeContributors(x.pages.credits[len(x.pages.credits)-1])
	if len(credits) != 1 || credits[0].Label != "Claude, for Mira the boss" {
		t.Fatalf("saved by %+v", credits)
	}
}

func TestAgentPageChangeNeedsTheNewestText(t *testing.T) {
	const before = "One\n"
	x := newFolderLiveHarness(t, before)
	status, data := x.sendAgent("PUT", agentPagePath, pageBody("Two\n", textHash("Older\n")))
	if status != http.StatusConflict || !strings.Contains(string(data), "page_changed") {
		t.Fatalf("old text %d %s", status, data)
	}
	// What a person typed and has not saved counts too, and is not lost.
	snapshot := x.open("admin")
	x.mustStep("admin", snapshot, 0, "s1", `[4,[0,"Mine",""]]`)
	status, data = x.sendAgent("PUT", agentPagePath, pageBody("Two\n", textHash(before)))
	if status != http.StatusConflict || !strings.Contains(string(data), "page_changed") {
		t.Fatalf("unsaved text %d %s", status, data)
	}
	if !strings.Contains(x.pages.disk(), "Mine") || strings.Contains(x.open("admin").Text, "Two") {
		t.Fatalf("disk %q, page %q", x.pages.disk(), x.open("admin").Text)
	}
}

func TestAgentCreatesAPageInItsOwnName(t *testing.T) {
	x := newLiveHarness(t, "One\n")
	status, data := x.sendAgent("PUT", "/v1/folder/notebooks/plan/pages/tools.md", pageBody("# Tools\n", ""))
	if status != http.StatusOK && status != http.StatusCreated {
		t.Fatalf("create %d %s", status, data)
	}
	credits := projectsfolder.DecodeContributors(x.pages.credits[0])
	if len(credits) != 1 || !credits[0].Direct || credits[0].Label != "Claude" || credits[0].Person != "admin" {
		t.Fatalf("credits %+v", credits)
	}
	version := x.handler.pageVersion(projectsfolder.Version{Credits: x.pages.credits[0]}, "someone-else", false)
	if !strings.HasPrefix(version.Who, "Claude, for ") || strings.Contains(version.Who, "approved") || len(version.Makers) != 1 || version.Makers[0] != (pageMaker{Name: version.Who, Direct: true}) {
		t.Fatalf("the history says %q %+v", version.Who, version.Makers)
	}
}
