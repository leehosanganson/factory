package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func readTasks(t *testing.T, res *httptest.ResponseRecorder, status int) ticketTasks {
	t.Helper()
	var list ticketTasks
	if res.Code != status || json.Unmarshal(res.Body.Bytes(), &list) != nil {
		t.Fatalf("%d %s, want %d", res.Code, res.Body, status)
	}
	return list
}

// taskLines is each task as "text state by finisher".
func taskLines(list ticketTasks) string {
	var lines []string
	for _, task := range list.Tasks {
		line := task.Text + " " + task.State
		if task.FinishedBy != nil {
			line += " by " + task.FinishedBy.Name
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, ", ")
}

func TestTicketTasksOverHTTP(t *testing.T) {
	w := newListWorld(t)
	ticket := w.todo("bob", "widget", "Paint the shed")
	path := "/v1/threads/" + ticket
	base := path + "/tasks"
	list := func(want string) ticketTasks {
		t.Helper()
		got := readTasks(t, w.ask(danaHere, "GET", base, ""), 200)
		if taskLines(got) != want {
			t.Fatalf("tasks %q, want %q", taskLines(got), want)
		}
		return got
	}
	if body := w.must(bobHere, "GET", base, "").Body.String(); strings.TrimSpace(body) != `{"tasks":[]}` {
		t.Fatal(body)
	}

	key := w.key()
	const sand = `{"text":" Sand ","person":"dana"}`
	first := readTasks(t, w.askWith(bobToken, "POST", base, sand, key, 1), 201)
	again := readTasks(t, w.askWith(bobToken, "POST", base, sand, key, 1), 201)
	if first.Replayed || !again.Replayed || again.TaskID != first.TaskID || len(again.Tasks) != 1 {
		t.Fatal(first, again)
	}
	assertError(t, w.askWith(bobToken, "POST", base, `{"text":"Other"}`, key, 1), 409, "idempotency_conflict")
	second := readTasks(t, w.ask(adminHere, "POST", base, `{"text":"Paint"}`), 201)
	got := list("Sand ready, Paint waiting")
	if line := got.Tasks[0]; line.Person == nil || line.Person.ID != "dana" || line.Person.Name == "" || line.AddedBy.ID != "bob" || line.AddedBy.Kind != "person" {
		t.Fatal(line)
	}
	if line := got.Tasks[1]; line.Person != nil || line.AddedBy.ID != "admin" || len(line.OpenWaits) != 1 || line.OpenWaits[0] != first.TaskID {
		t.Fatal(line)
	}
	sandPath, paintPath := base+"/"+first.TaskID, base+"/"+second.TaskID

	// A teammate reads the list, and only who may change the ticket changes the list.
	assertError(t, w.ask(danaHere, "POST", base, `{"text":"No"}`), 404, "not_found")
	assertError(t, w.ask(danaHere, "POST", paintPath+"/complete", ""), 404, "not_found")

	for body, code := range map[string]string{
		`{}`:                                          "invalid_request",
		`{"text":""}`:                                 "invalid_request",
		`{"text":"a\nb"}`:                             "invalid_request",
		`{"text":null}`:                               "invalid_request",
		`{"text":"A","person":null}`:                  "invalid_request",
		`{"text":"A","state":"done"}`:                 "unknown_field",
		`{"text":"A","above":""}`:                     "invalid_request",
		`{"text":"A","waits_for":["elsewhere"]}`:      "unknown_task",
		`{"text":"A","person":"nobody"}`:              "invalid_person",
		`{"text":"` + strings.Repeat("a", 501) + `"}`: "invalid_request",
	} {
		assertError(t, w.ask(bobHere, "POST", base, body), 400, code)
	}
	if res := w.ask(bobHere, "POST", base, `{"text":"A","person":"automatic"}`); res.Code != 400 || !strings.Contains(res.Body.String(), "An agent cannot do a task yet") {
		t.Fatal(res.Code, res.Body)
	}
	for _, missing := range []struct {
		header string
		code   int
	}{{"If-Match", 428}, {"Idempotency-Key", 400}} {
		r := httptest.NewRequest("DELETE", paintPath, nil)
		r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("bob"))
		for name, value := range map[string]string{"If-Match": `"1"`, "Idempotency-Key": w.key()} {
			if name != missing.header {
				r.Header.Set(name, value)
			}
		}
		rec := httptest.NewRecorder()
		w.handler.ServeHTTP(rec, r)
		if rec.Code != missing.code {
			t.Fatal(missing.header, rec.Code, rec.Body)
		}
	}

	assertError(t, w.ask(bobHere, "PATCH", sandPath, `{"waits_for":["`+second.TaskID+`"]}`), 409, "task_cycle")
	assertError(t, w.ask(bobHere, "POST", paintPath+"/complete", ""), 409, "task_waiting")
	assertError(t, w.ask(bobHere, "POST", paintPath+"/reopen", ""), 409, "task_open")

	// Two people edit at once: the second is told, with the list as it is now.
	readTasks(t, w.ask(bobHere, "PATCH", sandPath, `{"text":"Sand it","person":""}`), 200)
	res := w.ask(adminHere, "PATCH", sandPath, `{"text":"Scrape"}`)
	var conflict struct {
		Error   errorDTO    `json:"error"`
		Current ticketTasks `json:"current"`
	}
	if res.Code != 409 || json.Unmarshal(res.Body.Bytes(), &conflict) != nil || conflict.Error.Code != "revision_conflict" || taskLines(conflict.Current) != "Sand it ready, Paint waiting" {
		t.Fatal(res.Code, res.Body)
	}

	assertError(t, w.ask(bobHere, "POST", path+"/complete", ""), 409, "tasks_open")
	readTasks(t, w.askWith(bobHere, "POST", sandPath+"/complete", `{"result":"Smooth"}`, w.key(), 2), 200)
	got = list("Sand it done by " + w.handler.PersonName("bob") + ", Paint ready")
	if got.Tasks[0].Result != "Smooth" || got.Tasks[0].FinishedAt == nil {
		t.Fatal(got.Tasks[0])
	}
	assertError(t, w.askWith(bobHere, "PATCH", sandPath, `{"text":"No"}`, w.key(), 3), 409, "task_finished")
	readTasks(t, w.ask(bobHere, "POST", paintPath+"/complete", ""), 200)
	reopened := readTasks(t, w.askWith(bobHere, "POST", sandPath+"/reopen", "", w.key(), 3), 200)
	if reopened.Tasks[0].State != "ready" || reopened.Tasks[1].State != "waiting" || reopened.Tasks[0].Result != "Smooth" {
		t.Fatal(reopened)
	}
	readTasks(t, w.askWith(bobHere, "DELETE", sandPath, "", w.key(), 4), 200)
	readTasks(t, w.askWith(bobHere, "POST", paintPath+"/skip", "", w.key(), int(readTasks(t, w.ask(bobHere, "GET", base, ""), 200).Tasks[0].Revision)), 200)
	w.must(bobHere, "POST", path+"/complete", "")
	assertError(t, w.ask(bobHere, "POST", base, `{"text":"Late"}`), 409, "thread_closed")
}

func TestTicketTaskLimit(t *testing.T) {
	w := newListWorld(t)
	base := "/v1/threads/" + w.todo("bob", "widget", "Paint the shed") + "/tasks"
	for i := range restjobs.MaxTasks {
		w.must(bobHere, "POST", base, fmt.Sprintf(`{"text":"Board %d"}`, i+1))
	}
	assertError(t, w.ask(bobHere, "POST", base, `{"text":"One more"}`), 409, "task_limit")
}

// A connected agent reads and adds tasks. The rest stays with people.
func TestConnectedAgentAddsTasks(t *testing.T) {
	w := newListWorld(t)
	base := "/v1/threads/" + w.todo("bob", "widget", "Paint the shed") + "/tasks"
	added := readTasks(t, w.asAgent(bobHere, "POST", base, `{"text":"Sand"}`), 201)
	if by := added.Tasks[0].AddedBy; by.Kind != "agent" || by.Name != testAgent.Name || by.ID != "connected-"+testAgent.ID {
		t.Fatal(by)
	}
	readTasks(t, w.asAgent(bobHere, "GET", base, ""), 200)
	assertError(t, w.asAgent(bobHere, "POST", base, `{"text":"First","above":"`+added.TaskID+`"}`), 400, "unknown_field")
	task := base + "/" + added.TaskID
	for _, call := range [][3]string{{"PATCH", task, `{"text":"Scrape"}`}, {"DELETE", task, ""}, {"POST", task + "/complete", ""}, {"POST", task + "/skip", ""}, {"POST", task + "/reopen", ""}} {
		if res := w.asAgent(bobHere, call[0], call[1], call[2]); res.Code != 403 && res.Code != 404 {
			t.Fatal(call, res.Code, res.Body)
		}
	}
	if got := readTasks(t, w.ask(bobHere, "GET", base, ""), 200); taskLines(got) != "Sand ready" {
		t.Fatal(got)
	}
}

// The person for a task must be able to open its ticket. People without access learn nothing of the ticket.
func TestTasksOfALimitedProject(t *testing.T) {
	w := newLeakWorld(t)
	base := "/v1/threads/" + w.todo("alice", limitedProject, "Plan") + "/tasks"
	w.limit("alice")
	assertError(t, w.ask(aliceHere, "POST", base, `{"text":"Paint","person":"dana"}`), 400, "invalid_person")
	task := readTasks(t, w.ask(aliceHere, "POST", base, `{"text":"Paint","person":"alice"}`), 201).TaskID
	assertError(t, w.ask(danaHere, "GET", base, ""), 404, "not_found")
	assertError(t, w.ask(danaHere, "POST", base+"/"+task+"/complete", ""), 404, "not_found")
	assertError(t, w.asAgent(bobHere, "GET", base, ""), 404, "not_found")
}

// Only the people of a ticket can open it once its project is gone, so nobody else can get a task in it.
func TestTaskForSomeoneWhoCannotReadTheTicket(t *testing.T) {
	w := newLeakWorld(t)
	base := "/v1/threads/" + w.todo("bob", "gone", "Plan") + "/tasks"
	assertError(t, w.ask(bobHere, "POST", base, `{"text":"Paint","person":"dana"}`), 400, "invalid_person")
	readTasks(t, w.ask(bobHere, "POST", base, `{"text":"Paint","person":"bob"}`), 201)
}

// The person of a task reads the list, finishes their task and takes that back, in the web app and with their own key.
func TestTaskOfThePerson(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("bob", "dana")
	ticket := "/v1/threads/" + w.todo("bob", limitedProject, "Plan")
	base := ticket + "/tasks"
	danaKey := leakCaller{"dana", false}
	assertError(t, w.ask(danaKey, "GET", base, ""), 404, "not_found")
	task := base + "/" + readTasks(t, w.ask(bobHere, "POST", base, `{"text":"Paint","person":"dana"}`), 201).TaskID
	other := base + "/" + readTasks(t, w.ask(bobHere, "POST", base, `{"text":"Tea","waits_for":[]}`), 201).TaskID
	revision := 1
	for _, caller := range []leakCaller{danaHere, danaKey} {
		readTasks(t, w.ask(caller, "GET", base, ""), 200)
		for _, call := range [][3]string{
			{"POST", base, `{"text":"No"}`}, {"PATCH", task, `{"text":"No"}`}, {"PATCH", task, `{"below":"x"}`}, {"DELETE", task, ""}, {"POST", task + "/skip", ""},
			{"POST", other + "/complete", ""}, {"POST", other + "/reopen", ""}, {"POST", ticket + "/complete", ""},
		} {
			if res := w.ask(caller, call[0], call[1], call[2]); res.Code != 404 {
				t.Fatal(caller, call, res.Code, res.Body)
			}
		}
		done := readTasks(t, w.askWith(caller, "POST", task+"/complete", `{"result":"Blue"}`, w.key(), revision), 200)
		if line := done.Tasks[0]; line.State != "done" || line.Result != "Blue" || line.FinishedBy.ID != "dana" || line.FinishedBy.Kind != "person" {
			t.Fatal(line)
		}
		readTasks(t, w.askWith(caller, "POST", task+"/reopen", "", w.key(), revision+1), 200)
		revision += 2
	}
	// The key reads the list and not the ticket. Her agent gets nothing new.
	assertError(t, w.ask(danaKey, "GET", ticket, ""), 404, "not_found")
	if res := w.asAgent(danaKey, "GET", base, ""); res.Code != 404 {
		t.Fatal(res.Code, res.Body)
	}
	if res := w.asAgentAt(danaHere, "POST", task+"/complete", "", revision); res.Code != 403 && res.Code != 404 {
		t.Fatal(res.Code, res.Body)
	}
	readTasks(t, w.askWith(bobHere, "POST", task+"/complete", "", w.key(), revision), 200)
	assertError(t, w.askWith(danaHere, "POST", task+"/reopen", "", w.key(), revision+1), 403, "task_forbidden")
	readTasks(t, w.askWith(bobHere, "POST", task+"/reopen", "", w.key(), revision+1), 200)

	// Without the project, all of it ends at once.
	w.limit("bob")
	for _, caller := range []leakCaller{danaHere, danaKey} {
		assertError(t, w.ask(caller, "GET", base, ""), 404, "not_found")
		assertError(t, w.askWith(caller, "POST", task+"/complete", "", w.key(), revision+2), 404, "not_found")
		assertError(t, w.askWith(caller, "POST", task+"/reopen", "", w.key(), revision+2), 404, "not_found")
	}
}

func (f *mergeFixture) changeTask(t *testing.T, change restjobs.TaskChange) restjobs.TaskList {
	t.Helper()
	list, err := f.manager.ChangeTicketTaskAs(f.threadID, "alice", false, change)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestMergeRefusedWithOpenTask(t *testing.T) {
	f := newGitHubMergeFixture(t)
	text := "Tell the team"
	task := f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"})
	wantMergeError(t, f.merge(t, alice, false), http.StatusConflict, "tasks_open")
	if f.github.puts.Load() != 0 {
		t.Fatal("merged with an open task")
	}
	f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskComplete, ID: task.TaskID, Revision: 1, Key: "done"})
	if res := f.merge(t, alice, false); res.Code != http.StatusOK {
		t.Fatal(res.Code, res.Body)
	}
}

func TestTaskAddedWhileMerging(t *testing.T) {
	f := newGitHubMergeFixture(t)
	text := "Tell the team"
	f.github.onRead = func() {
		f.github.onRead = nil
		f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"})
	}
	wantMergeError(t, f.merge(t, alice, false), http.StatusConflict, "tasks_open")
	if f.github.puts.Load() != 0 {
		t.Fatal("merged with an open task")
	}
}

// A pull request that somebody merged on the host finishes the ticket only once its tasks are done.
func TestMergedElsewhereWaitsForTasks(t *testing.T) {
	f := newGitHubMergeFixture(t)
	text := "Tell the team"
	task := f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"})
	f.github.merged = true
	finished := func() bool {
		t.Helper()
		thread, err := f.manager.GetThread(f.threadID)
		if err != nil {
			t.Fatal(err)
		}
		return thread.Thread.CompletedAt != nil
	}
	f.handler.checkMergedReviews(t.Context(), f.manager)
	if finished() {
		t.Fatal("finished with an open task")
	}
	r := httptest.NewRequest("POST", "/v1/threads/"+f.threadID+"/tasks/"+task.TaskID+"/skip", nil)
	r.Header.Set("Idempotency-Key", "skip")
	r.Header.Set("If-Match", `"1"`)
	rec := httptest.NewRecorder()
	f.handler.serveHTTP(rec, r, &alice)
	readTasks(t, rec, 200)
	// The last task wakes the check of merged reviews, which would else come minutes later.
	select {
	case id := <-f.handler.reviewWake:
		snapshot, err := f.manager.GetThread(id)
		if err != nil {
			t.Fatal(err)
		}
		f.handler.checkMergedResult(t.Context(), f.manager, restjobs.SummarizeThread(snapshot))
	default:
		t.Fatal("the last task woke nothing")
	}
	if !finished() {
		t.Fatal("not finished after the last task")
	}
}

func TestKeptPagesLeaveTicketOpenForTasks(t *testing.T) {
	b := newKeepBench(t, newTestManager(t, managerConfig(4, 64, 8)))
	kept := b.result("alice", "Plan")
	text := "Tell the team"
	if _, err := b.store.ChangeTicketTaskAs(b.ticket, "alice", false, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"}); err != nil {
		t.Fatal(err)
	}
	b.must(alice, kept, "keep", "", 200)
	b.expect(restjobs.ThreadStateReview, "")
}
