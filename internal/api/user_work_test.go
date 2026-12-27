package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type workGroupView struct {
	Tickets []json.RawMessage `json:"tickets"`
	More    bool              `json:"more"`
}

type workView struct {
	User     map[string]any `json:"user"`
	Working  workGroupView  `json:"working"`
	Next     workGroupView  `json:"next"`
	Waiting  workGroupView  `json:"waiting"`
	Finished workGroupView  `json:"finished"`
}

func (w *leakWorld) work(caller leakCaller, user string) (view workView) {
	w.t.Helper()
	w.check(json.Unmarshal(w.must(caller, "GET", "/v1/users/"+user+"/work", "").Body.Bytes(), &view))
	return view
}

func (w *leakWorld) ticket(maker, owner, project, task string) string {
	w.t.Helper()
	made, _, err := w.store.CreateTicketAs(w.key(), maker, restjobs.Ticket{Repository: project, Task: task, Owner: owner})
	w.check(err)
	return made.Thread.ID
}

// rows are the caller's rows of the board, by ticket.
func (w *leakWorld) rows(caller leakCaller) map[string]string {
	w.t.Helper()
	rows := map[string]string{}
	paths := []string{"/v1/threads?scope=project&limit=50", "/v1/threads?limit=50"}
	if caller.id == "admin" {
		paths = paths[1:] // An administrator's one list has every ticket, without its project.
	}
	for _, path := range paths {
		var page struct{ Threads []json.RawMessage }
		w.check(json.Unmarshal(w.must(caller, "GET", path, "").Body.Bytes(), &page))
		for _, raw := range page.Threads {
			var row struct{ ID string }
			w.check(json.Unmarshal(raw, &row))
			rows[row.ID] = string(raw)
		}
	}
	return rows
}

func TestUserWorkShowsRowsOfTheBoard(t *testing.T) {
	w := newLeakWorld(t)
	doing, waiting := w.ticket("alice", "dana", "widget", "Paint"), w.ticket("dana", "dana", "widget", "Review")
	_, _, _, err := w.store.AdmitThreadJobAs(waiting, w.key(), "dana", restjobs.Request{Repository: "widget", Task: "Review"})
	w.check(err)
	w.finish(restjobs.StatusSucceeded, "open")
	_, _, _, err = w.store.AdmitThreadJobAs(doing, w.key(), "dana", restjobs.Request{Repository: "widget", Task: "Paint"})
	w.check(err)
	next, done := w.ticket("dana", "dana", "widget", "Later"), w.ticket("dana", "dana", "widget", "Over")
	w.must(danaHere, "POST", "/v1/threads/"+done+"/complete", "")
	w.ticket("dana", "alice", "widget", "Only made by dana")

	for _, caller := range []leakCaller{danaHere, aliceHere, adminHere} {
		rows, got := w.rows(caller), w.work(caller, "person/dana")
		if me := caller.id == "dana"; got.User["me"] != me || got.User["kind"] != "person" || got.User["id"] != "dana" || got.User["name"] != "Dana" || len(got.User) != 4 {
			t.Errorf("%s: user = %v", caller, got.User)
		}
		for id, group := range map[string]workGroupView{doing: got.Working, waiting: got.Waiting, next: got.Next, done: got.Finished} {
			if caller.id == "admin" && len(group.Tickets) == 1 {
				group.Tickets[0] = json.RawMessage(strings.Replace(string(group.Tickets[0]), `"project":"widget",`, "", 1))
			}
			if rows[id] == "" || group.More || len(group.Tickets) != 1 || string(group.Tickets[0]) != rows[id] {
				t.Errorf("%s: group = %s\n  want the row of the board %s", caller, group.Tickets, rows[id])
			}
		}
	}

	// An API token of a teammate reads their own tickets only, as everywhere.
	if got := w.work(leakCaller{"bob", false}, "person/dana"); len(got.Working.Tickets)+len(got.Waiting.Tickets)+len(got.Next.Tickets)+len(got.Finished.Tickets) != 0 {
		t.Errorf("bob's token reads %+v", got)
	}
	// Somebody without tickets has four empty lists.
	if body := strings.TrimSpace(w.must(aliceHere, "GET", "/v1/users/agent/codex/work", "").Body.String()); body != `{"user":{"kind":"agent","id":"codex","name":"Codex","me":false},"working":{"tickets":[],"more":false},"next":{"tickets":[],"more":false},"waiting":{"tickets":[],"more":false},"finished":{"tickets":[],"more":false}}` {
		t.Errorf("an unused agent = %s", body)
	}
}

func TestUserWorkHasLimits(t *testing.T) {
	w := newLeakWorld(t)
	add := func(done bool) {
		id := w.ticket("dana", "dana", "widget", "Paint")
		if done {
			w.must(danaHere, "POST", "/v1/threads/"+id+"/complete", "")
		}
	}
	for i := range 25 {
		add(i < 5)
	}
	if got := w.work(danaHere, "person/dana"); len(got.Next.Tickets) != 20 || got.Next.More || len(got.Finished.Tickets) != 5 || got.Finished.More {
		t.Errorf("full groups = %d %v, %d %v", len(got.Next.Tickets), got.Next.More, len(got.Finished.Tickets), got.Finished.More)
	}
	add(true)
	add(false)
	if got := w.work(danaHere, "person/dana"); len(got.Next.Tickets) != 20 || !got.Next.More || len(got.Finished.Tickets) != 5 || !got.Finished.More {
		t.Errorf("one more = %d %v, %d %v", len(got.Next.Tickets), got.Next.More, len(got.Finished.Tickets), got.Finished.More)
	}
}

func TestUserWorkOfUnknownUsers(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.config.People = append(w.handler.config.People, Person{ID: "erin", Name: "Erin", Role: "submitter"}, Person{ID: "robot", Name: "Robot", Role: "reader", Enabled: true})
	for _, user := range []string{"person/nobody", "person/erin", "person/robot", "person/codex", "agent/dana", "agent/nobody", "team/dana", "Person/dana"} {
		for _, caller := range []leakCaller{danaHere, adminHere, {"dana", false}} {
			assertError(t, w.ask(caller, "GET", "/v1/users/"+user+"/work", ""), http.StatusNotFound, "user_not_found")
		}
	}
	w.must(danaHere, "GET", "/v1/users/person/admin/work", "")
}

func TestUserWorkOfARenamedAndARemovedAgent(t *testing.T) {
	f, _ := agentMaker(t, map[string]string{"claude": "passed"})
	id := f.admin(200, "create", map[string]any{"name": "Writer", "worker": "worker-a", "harness": "claude", "role": "Release notes"})["name"].(string)
	path := "/v1/users/agent/" + id + "/work"
	user := func() map[string]any {
		t.Helper()
		var got workView
		if w := asMember(f.h, "GET", path, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("work = %d %s", w.Code, w.Body)
		}
		return got.User
	}
	if got := user(); got["name"] != "Writer" || got["role"] != "Release notes" || got["id"] != id || got["me"] != false {
		t.Errorf("user = %v", got)
	}
	mustNameAgent(t, f.h, id, "Editor", "")
	if got := user(); got["name"] != "Editor" || got["id"] != id {
		t.Errorf("after a new name: %v", got)
	}
	f.admin(200, "remove", map[string]any{"agent": id})
	assertError(t, asMember(f.h, "GET", path, ""), http.StatusNotFound, "user_not_found")
}

// noThreads is a store without tickets.
type noThreads struct {
	restjobs.Manager
	restjobs.ProjectAccessStore
}

func TestUserWorkWithoutAStoreOfTickets(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.manager = noThreads{w.store, w.store}
	r := httptest.NewRequest("GET", "/v1/users/person/dana/work", nil)
	response := httptest.NewRecorder()
	w.handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: "dana", Role: "submitter"})
	assertError(t, response, http.StatusServiceUnavailable, "thread_unavailable")
}

// What an outsider reads of a person or an agent is what it was before the limited project held anything.
func TestUserWorkOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	fill := func(project, text string, count int) {
		t.Helper()
		for i := range count {
			for _, owner := range []string{"dana", "bob"} {
				id := w.ticket("alice", owner, project, fmt.Sprintf("%s %d", text, i))
				w.must(adminHere, "PUT", "/v1/threads/"+id+"/due-date", `{"due_date":"`+leakDay(1)+`"}`)
				done := w.ticket("alice", owner, project, text+" done")
				w.must(adminHere, "POST", "/v1/threads/"+done+"/complete", "")
			}
		}
	}
	fill("widget", "Open", 4)
	users := []string{"person/dana", "person/bob", "person/alice", "agent/codex"}
	paths := func(leakCaller) (paths []string) {
		for _, user := range users {
			paths = append(paths, "/v1/users/"+user+"/work")
		}
		return paths
	}
	before := w.read(outsiders, paths)
	if own := before[danaHere.String()+" /v1/users/person/dana/work"]; strings.Count(own, "Open") < 8 || strings.Contains(own, `"more":true`) {
		t.Fatalf("dana's page shows too little, so this test shows nothing: %s", own)
	}
	w.addLimitedNotebook()
	w.addLimitedWork()
	fill(limitedProject, leakMarker, 21)
	for range 2 {
		_, _, err := w.store.AdmitThreadAs(w.key(), "bob", restjobs.Request{Repository: limitedProject, Task: leakMarker, Agent: "codex"})
		w.check(err)
	}
	w.limit("alice")
	w.same(w.read(outsiders, paths), before)
	for _, caller := range []leakCaller{aliceHere, adminHere, {"admin", false}} {
		dana, codex := w.work(caller, "person/dana"), w.work(caller, "agent/codex")
		if len(dana.Next.Tickets) != 20 || !dana.Next.More || len(dana.Finished.Tickets) != 5 || !dana.Finished.More || len(codex.Working.Tickets) < 2 {
			t.Errorf("%s does not read the limited project: %d %v, %d %v, %d", caller, len(dana.Next.Tickets), dana.Next.More, len(dana.Finished.Tickets), dana.Finished.More, len(codex.Working.Tickets))
		}
		if !slices.ContainsFunc(dana.Next.Tickets, func(row json.RawMessage) bool { return strings.Contains(string(row), leakMarker) }) {
			t.Errorf("%s reads no limited ticket of dana", caller)
		}
	}
	w.background()
	w.same(w.read(outsiders, paths), before)
}
