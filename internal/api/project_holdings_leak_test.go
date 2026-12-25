package restapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// read is every answer of a caller to the paths, by caller and path.
func (w *leakWorld) read(callers []leakCaller, paths func(leakCaller) []string) map[string]string {
	w.t.Helper()
	answers := map[string]string{}
	for _, caller := range callers {
		for _, path := range paths(caller) {
			answers[caller.String()+" "+path] = w.must(caller, "GET", path, "").Body.String()
		}
	}
	return answers
}

func (w *leakWorld) same(got, want map[string]string) {
	w.t.Helper()
	for name, answer := range want {
		if got[name] != answer {
			w.t.Errorf("%s =\n  %s\n  want %s", name, got[name], answer)
		}
	}
}

// addMixedTicket puts a ticket of the open project on each person's open goal, with a run in the limited one. No other
// run may be queued.
func (w *leakWorld) addMixedTicket() {
	w.t.Helper()
	for _, person := range []string{"dana", "bob"} {
		thread, _ := w.run(person, "widget", "Mixed")
		w.finish(restjobs.StatusSucceeded, leakMarker)
		_, _, _, err := w.store.AdmitThreadJobAs(thread, w.key(), person, restjobs.Request{Repository: limitedProject, Task: leakMarker})
		w.check(err)
		w.finish(restjobs.StatusFailed, leakMarker)
		w.must(leakCaller{person, true}, "PUT", "/v1/threads/"+thread+"/goal", `{"goal_id":"`+w.open[person].goal+`"}`)
	}
}

// What an outsider reads is what it was before the limited project held anything: rows, progress and order.
func TestHoldingsOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	paths := func(caller leakCaller) []string {
		open := w.open[caller.id]
		paths := []string{"/v1/goals", "/v1/goals?project=widget", "/v1/goals/" + open.goal, "/v1/templates", "/v1/templates?project=widget", "/v1/templates/" + open.template}
		if !caller.dashboard { // The dashboard shows schedules to the admin only.
			paths = append(paths, "/v1/schedules", "/v1/schedules/"+open.schedule, "/v1/schedules/"+open.schedule+"/runs", "/v1/schedules/"+open.schedule+"/history", "/v1/digest")
		}
		return paths
	}
	before := w.read(outsiders, paths)
	w.addMixedTicket()
	w.addLimitedWork()
	for name, answer := range w.read(outsiders, paths) {
		if answer == before[name] && strings.HasSuffix(name, "/goals") {
			t.Fatalf("%s did not change with the limited project, so this test shows nothing", name)
		}
	}
	w.limit("alice")
	w.background()
	w.same(w.read(outsiders, paths), before)
}

// The digest leaves out limited tickets, goals and notebooks before it cuts anything: it asks 20 notebooks and shows 50
// lines, and here the limited project fills both.
func TestDigestOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	const openNotebook = "zz-plan"
	notebooks := []FolderProject{}
	for i := range digestMaxReminderNotebooks + 5 {
		notebooks = append(notebooks, FolderProject{Name: fmt.Sprintf("%s-%02d", leakMarker, i), Title: leakMarker})
	}
	hold := func(notebooks ...FolderProject) {
		for i := range notebooks {
			notebooks[i].State, notebooks[i].Versioned, notebooks[i].Kind = "ready", true, projectsfolder.NotebookKind
		}
		w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: notebooks})
	}
	t.Cleanup(serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind != "reminders" {
			return nil, false
		}
		lines := []map[string]any{reminderLine("plan.md", 1, "Pay deposit", leakDay(0)), reminderLine("plan.md", 2, "Order tiles", leakDay(0))}
		if op.Notebook != openNotebook {
			lines = nil
			for i := range digestMaxReminders {
				lines = append(lines, reminderLine(leakMarker+".md", i+1, leakMarker, leakDay(0)))
			}
		}
		return map[string]any{"reminders": lines, "truncated": op.Notebook != openNotebook}, true
	}))
	digest := func(leakCaller) []string { return []string{"/v1/digest?tz=UTC", "/v1/digest?tz=UTC&notebooks=skip"} }

	hold()
	withoutNotebooks := w.read(outsiders, digest)
	plan := FolderProject{Name: openNotebook, Title: "Plan"}
	hold(plan)
	before := w.read(outsiders, digest)
	if body := before["dana by dashboard /v1/digest?tz=UTC"]; !strings.Contains(body, "Pay deposit") || !strings.Contains(body, "Open goal") || !strings.Contains(body, "Open work") {
		t.Fatalf("the digest shows no open work, so this test shows nothing: %s", body)
	}
	hold(append(notebooks, plan)...)
	w.addMixedTicket()
	w.addLimitedWork()
	member := leakCaller{"alice", true}
	for _, caller := range []leakCaller{{"bob", true}, {"bob", false}} {
		if body := w.must(caller, "GET", "/v1/digest?tz=UTC", "").Body.String(); !strings.Contains(body, leakMarker) {
			t.Fatalf("%s: the digest shows no limited work, so this test shows nothing", caller)
		}
	}
	_, err := w.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{
		Alias: limitedProject, Limited: true, Members: []string{"alice"}, KnownAliases: []string{"widget", limitedProject, openNotebook}, ChangedBy: "admin",
	})
	w.check(err)
	for _, notebook := range notebooks {
		state, err := w.store.leakDatabase.ProjectAccess(t.Context())
		w.check(err)
		_, err = w.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{
			Alias: notebook.Name, Limited: true, Members: []string{"alice"}, Revision: state.Projects[notebook.Name].Revision, KnownAliases: []string{notebook.Name}, ChangedBy: "admin",
		})
		w.check(err)
	}
	w.same(w.read(outsiders, digest), before)
	// notebooks_skipped says that there are notebooks to ask, so it is not said when a person may open none of them.
	hold(notebooks...)
	w.same(w.read(outsiders, digest), withoutNotebooks)
	if body := w.must(member, "GET", "/v1/digest?tz=UTC&notebooks=skip", "").Body.String(); !strings.Contains(body, `"notebooks_skipped":true`) {
		t.Errorf("a member is not told of the limited notebooks, so this test shows nothing: %s", body)
	}
	hold(append(notebooks, plan)...)
	for _, caller := range []leakCaller{member, {"admin", true}} {
		if body := w.must(caller, "GET", "/v1/digest?tz=UTC", "").Body.String(); !strings.Contains(body, `"notebook":"`+leakMarker) {
			t.Errorf("%s: the digest shows no line of the limited notebooks: %s", caller, body)
		}
	}
	// Without the project access the digest is an error, not an empty week.
	w.store.fail.Store(true)
	assertError(t, w.ask(leakCaller{"dana", true}, "GET", "/v1/digest?tz=UTC", ""), http.StatusServiceUnavailable, "projects_unavailable")
}

// scheduleOf creates a schedule by token and returns a call that edits it from its latest revision.
func (w *leakWorld) scheduleOf(caller leakCaller, repository, assignee string) (id string, edit func(repository, assignee string) *httptest.ResponseRecorder) {
	w.t.Helper()
	body := func(repository, assignee string) string {
		if assignee != "" {
			assignee = `,"assignee":` + assignee
		}
		return `"repository":"` + repository + `","task":"` + repository + ` work","cron":"0 0 1 1 *"` + assignee + `}`
	}
	id = w.created(caller, "/v1/schedules", "{"+body(repository, assignee))
	return id, func(repository, assignee string) *httptest.ResponseRecorder {
		w.t.Helper()
		schedule, err := w.store.GetSchedule(id)
		w.check(err)
		return w.askWith(caller, "PATCH", "/v1/schedules/"+id, `{"action":"edit",`+body(repository, assignee), w.key(), int(schedule.Revision))
	}
}

// A schedule can have run in another project before it moved. Those runs leave its list, and the page stays full.
func TestScheduleRunsOfALimitedProject(t *testing.T) {
	for name, assignee := range map[string]string{"agent": `{"kind":"agent","agent":"codex"}`, "person": `{"kind":"person","owner":"alice"}`} {
		t.Run(name, func(t *testing.T) {
			w := newLeakWorld(t)
			bob := leakCaller{"bob", false}
			id, edit := w.scheduleOf(bob, "widget", assignee)
			path := "/v1/schedules/" + id
			twice := func() {
				w.must(bob, "POST", path+"/run", "")
				w.must(bob, "POST", path+"/run", "")
			}
			twice()
			before := w.must(bob, "GET", path+"/runs?limit=2", "").Body.String()
			for _, repository := range []string{limitedProject, "widget"} {
				if response := edit(repository, ""); response.Code != http.StatusOK {
					t.Fatalf("edit = %d %s", response.Code, response.Body)
				}
				if repository == limitedProject {
					twice()
				}
			}
			if body := w.must(bob, "GET", path+"/runs?limit=2", "").Body.String(); body == before || !strings.Contains(body, `"has_more":true`) {
				t.Fatalf("the newest runs are not those of the limited project, so this test shows nothing: %s", body)
			}
			w.limit("alice")
			if body := w.must(bob, "GET", path+"/runs?limit=2", "").Body.String(); body != before {
				t.Errorf("runs = %s\n  want %s", body, before)
			}
			for _, admin := range []leakCaller{{"admin", true}, {"admin", false}} {
				if body := w.must(admin, "GET", path+"/runs?limit=5", "").Body.String(); strings.Count(body, `"occurrence_at"`) != 4 {
					t.Errorf("%s reads %s, want all four runs", admin, body)
				}
			}
		})
	}
}

// The answers about a change to a schedule are the same for a hidden and a missing one in the rarer cases too.
func TestScheduleChangesInALimitedProject(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	bob, admin := leakCaller{"bob", false}, leakCaller{"admin", false}
	const agent, alice, dana = `{"kind":"agent","agent":"codex"}`, `{"kind":"person","owner":"alice"}`, `{"kind":"person","owner":"dana"}`
	const input = `{"repository":"widget","task":"Paint","cron":"0 9 * * 1"}`
	moved := w.askWith(bob, "POST", "/v1/schedules", input, "same-key", 1)
	var created struct {
		Schedule struct {
			ID string `json:"id"`
		} `json:"schedule"`
	}
	w.check(json.Unmarshal(moved.Body.Bytes(), &created))
	w.must(bob, "PATCH", "/v1/schedules/"+created.Schedule.ID, `{"action":"edit","repository":"`+limitedProject+`","task":"`+leakMarker+`","cron":"0 9 * * 1"}`)
	held, editHeld := w.scheduleOf(bob, limitedProject, alice)
	_, editDana := w.scheduleOf(admin, "widget", dana)
	_, editAlice := w.scheduleOf(admin, "widget", alice)
	w.limit("alice")

	// The key of the schedule answers with the schedule, so it is hidden too.
	assertError(t, w.askWith(bob, "POST", "/v1/schedules", input, "same-key", 1), http.StatusNotFound, "not_found")
	assertError(t, editHeld(limitedProject, ""), http.StatusBadRequest, "invalid_request")
	assertError(t, editHeld("widget", agent), http.StatusNotFound, "not_found")

	// A teammate chosen for a schedule must open its project: chosen now, or kept while the schedule moves there.
	assertError(t, w.ask(admin, "POST", "/v1/schedules", `{"repository":"`+limitedProject+`","task":"Paint","cron":"0 9 * * 1","assignee":`+dana+`}`), http.StatusBadRequest, "invalid_request")
	w.must(admin, "POST", "/v1/schedules", `{"repository":" widget ","task":"Paint","cron":"0 9 * * 1","assignee":`+dana+`}`)
	assertError(t, editDana(limitedProject, dana), http.StatusBadRequest, "invalid_request")
	assertError(t, editDana(limitedProject, ""), http.StatusBadRequest, "invalid_request")
	for name, response := range map[string]*httptest.ResponseRecorder{
		"another edit": editDana("widget", ""), "a move with a new assignee": editDana(limitedProject, agent), "a move with a member": editAlice(limitedProject, ""),
	} {
		if response.Code != http.StatusOK {
			t.Errorf("%s = %d %s", name, response.Code, response.Body)
		}
	}

	// The same for the owner of a goal.
	goal := w.created(leakCaller{"alice", true}, "/v1/goals", `{"project":"`+limitedProject+`","name":"Ship","owner":"alice"}`)
	assertError(t, w.ask(admin, "PUT", "/v1/goals/"+goal, `{"owner":"dana"}`), http.StatusBadRequest, "invalid_owner")
	assertError(t, w.ask(admin, "POST", "/v1/goals", `{"project":"`+limitedProject+`","name":"Ship","owner":"dana"}`), http.StatusBadRequest, "invalid_owner")

	// While no work is accepted, a teammate's schedule still runs. That must not tell that it exists.
	w.handler.config.ExecutionReady = func() bool { return false }
	hidden, missing := w.ask(bob, "POST", "/v1/schedules/"+held+"/run", ""), w.ask(bob, "POST", "/v1/schedules/"+unknownID+"/run", "")
	if hidden.Code != missing.Code || hidden.Body.String() != missing.Body.String() || !reflect.DeepEqual(hidden.Header(), missing.Header()) {
		t.Errorf("a hidden schedule answers %d %s, a missing one %d %s", hidden.Code, hidden.Body, missing.Code, missing.Body)
	}
}

// Members and the admin read and change what the project holds as before.
func TestMembersAndAdminUseWhatLimitedProjectsHold(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedWork()
	mine := w.holdings[0]
	all := []leakCaller{{"alice", true}, {"alice", false}, {"bob", true}, {"bob", false}, {"admin", true}, {"admin", false}}
	paths := func(caller leakCaller) []string {
		paths := []string{"/v1/goals", "/v1/goals?project=" + limitedProject, "/v1/goals/" + mine.goal, "/v1/templates", "/v1/templates/" + mine.template}
		if !caller.dashboard || caller.id == "admin" {
			paths = append(paths, "/v1/schedules", "/v1/digest")
		}
		if caller == (leakCaller{"admin", true}) {
			return append(paths[:len(paths)-1], "/v1/schedules/"+mine.schedule+"/runs?limit=5")
		}
		if caller.id != "alice" && !caller.dashboard { // A schedule is its creator's.
			paths = append(paths, "/v1/schedules/"+mine.schedule, "/v1/schedules/"+mine.schedule+"/runs", "/v1/schedules/"+mine.schedule+"/history")
		}
		return paths
	}
	w.handler.recordSandboxedLocked("worker", true, false, nil) // Without the sandbox, a queued run says that it waits for it.
	before := w.read(all, paths)
	w.limit("alice", "bob")
	after := w.read(all, paths)
	w.same(after, before)
	shown := slices.Collect(maps.Values(after))
	if shown = slices.DeleteFunc(shown, func(answer string) bool { return !strings.Contains(answer, leakMarker) }); len(shown) < 30 {
		t.Errorf("only %d answers show the project", len(shown))
	}

	for _, caller := range []leakCaller{{"bob", false}, {"admin", false}} {
		goal := w.created(caller, "/v1/goals", `{"project":"`+limitedProject+`","name":"Ship","owner":"alice"}`)
		w.must(caller, "PUT", "/v1/goals/"+goal, `{"name":"Launch","owner":"bob"}`)
		w.must(caller, "DELETE", "/v1/goals/"+goal, "")
		template := w.created(caller, "/v1/templates", `{"project":"`+limitedProject+`","name":"Paint","task":"Paint"}`)
		w.must(caller, "PUT", "/v1/templates/"+template, `{"project":"`+limitedProject+`","name":"Tile","task":"Tile"}`)
		w.must(caller, "DELETE", "/v1/templates/"+template, "")
		schedule, edit := w.scheduleOf(caller, limitedProject, `{"kind":"person","owner":"alice"}`)
		w.must(caller, "POST", "/v1/schedules/"+schedule+"/run", "")
		if response := edit("widget", ""); response.Code != http.StatusOK {
			t.Errorf("%s edits a schedule: %d %s", caller, response.Code, response.Body)
		}
		if response := w.askWith(caller, "DELETE", "/v1/schedules/"+schedule, "", w.key(), 2); response.Code != http.StatusOK {
			t.Errorf("%s removes a schedule: %d %s", caller, response.Code, response.Body)
		}
	}
	// A former member's work stays, and a member who may edit it still does.
	w.limit("alice")
	w.must(leakCaller{"alice", true}, "PUT", "/v1/goals/"+w.holdings[1].goal, `{"name":"Still here"}`)
}

// The gate of a schedule for a person who may open nothing, like TestAPersonWhoMayOpenNoProjectReadsNothing.
func TestAPersonWhoMayOpenNoProjectReadsNoSchedule(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	id := w.open["bob"].schedule
	for role, want := range map[string]bool{"submitter": true, "nobody": false} {
		person := w.handler.viewer(httptest.NewRequest("GET", "/", nil), restserver.Principal{ID: "bob", Role: role})
		_, one := person.Schedule(id)
		_, runs := person.ScheduleRuns(id, 0, 5)
		_, history := person.ScheduleHistory(id, 0, 5)
		for name, err := range map[string]error{"Schedule": one, "ScheduleRuns": runs, "ScheduleHistory": history} {
			if (err == nil) != want || err != nil && !errors.Is(err, restjobs.ErrNotFound) {
				t.Errorf("%s as %s: %v", name, role, err)
			}
		}
		if schedules, err := person.Schedules(); err != nil || (len(schedules) > 0) != want {
			t.Errorf("Schedules as %s: %d, %v", role, len(schedules), err)
		}
		if schedules, err := person.RecentSchedules(5); err != nil || len(schedules) != 0 {
			t.Errorf("RecentSchedules as %s: %d, %v; only the admin reads them", role, len(schedules), err)
		}
	}
}

// The names the page starts with are those the person may open, and an error when that cannot be read.
func TestProjectNamesOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}, {Name: leakMarker + "-site", State: "ready", Versioned: true}}})
	closed := map[string]string{}
	names := func(id, role string) string {
		t.Helper()
		w.store.reads.Store(0)
		all, folder, limited, err := w.handler.ProjectNames(restserver.Principal{ID: id, Role: role})
		closed[id] = fmt.Sprint(limited)
		if err != nil || role == "submitter" && w.store.reads.Load() != 1 {
			t.Errorf("%s: %v after %d reads, want one", id, err, w.store.reads.Load())
		}
		return fmt.Sprint(all, folder)
	}
	everything := names("dana", "submitter")
	if closed["dana"] != "[]" {
		t.Errorf("before any limit the limited names are %s", closed["dana"])
	}
	for _, name := range []string{"widget", "site", limitedProject, leakMarker + "-site"} {
		if !strings.Contains(everything, name) {
			t.Fatalf("names = %s, want %s", everything, name)
		}
	}
	_, err := w.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{
		Alias: limitedProject, Limited: true, Members: []string{"alice"}, KnownAliases: []string{"widget", "site", limitedProject}, ChangedBy: "admin",
	})
	w.check(err)
	_, err = w.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{
		Alias: leakMarker + "-site", Limited: true, Members: []string{"alice"}, ChangedBy: "admin",
	})
	w.check(err)
	for _, id := range []string{"dana", "bob"} {
		if got := names(id, "submitter"); strings.Contains(got, leakMarker) || !strings.Contains(got, "widget") || strings.Count(got, "site") != 2 {
			t.Errorf("%s reads %s", id, got)
		}
		if closed[id] != "[]" {
			t.Errorf("%s reads the limited names %s", id, closed[id])
		}
	}
	if got := names("alice", "submitter"); got != everything {
		t.Errorf("a member reads %s, want %s", got, everything)
	}
	if got := names("admin", "operator"); got != everything {
		t.Errorf("the admin reads %s, want %s", got, everything)
	}
	if want := fmt.Sprint([]string{limitedProject, leakMarker + "-site"}); closed["alice"] != want || closed["admin"] != want {
		t.Errorf("a member reads the limited names %s and the admin %s, want %s", closed["alice"], closed["admin"], want)
	}
	w.store.fail.Store(true)
	if all, folder, limited, err := w.handler.ProjectNames(restserver.Principal{ID: "dana", Role: "submitter"}); err == nil || all != nil || folder != nil || limited != nil {
		t.Errorf("without the access the names are %v %v %v %v, want an error", all, folder, limited, err)
	}
	if got := names("admin", "operator"); got != everything {
		t.Errorf("without the access the admin reads %s", got)
	}
}
