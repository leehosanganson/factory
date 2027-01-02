package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
	if res := w.ask(bobHere, "POST", base, `{"text":"A","person":"automatic"}`); res.Code != 400 || !strings.Contains(res.Body.String(), "Use agent instead of person") {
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
	if r := w.asAgent(bobHere, "POST", base, `{"text":"Sand","person":"automatic"}`); r.Code != 400 || !strings.Contains(r.Body.String(), "Use agent instead of person") {
		t.Fatalf("agent task: %d %s", r.Code, r.Body)
	}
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

// A retry gets the saved answer, also when its person lost the project since. Who asks is still checked first.
func TestRetryAfterThePersonLostAccess(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("alice", "bob", "dana")
	base := "/v1/threads/" + w.todo("alice", limitedProject, "Plan") + "/tasks"
	const body = `{"text":"Paint","person":"dana"}`
	add, edit := w.key(), w.key()
	first := readTasks(t, w.askWith(aliceHere, "POST", base, body, add, 1), 201)
	task := base + "/" + first.TaskID
	readTasks(t, w.askWith(aliceHere, "PATCH", task, `{"text":"Prime","person":"dana"}`, edit, 1), 200)
	w.limit("alice", "bob")
	again := readTasks(t, w.askWith(aliceHere, "POST", base, body, add, 1), 201)
	if !again.Replayed || again.TaskID != first.TaskID || len(again.Tasks) != 1 {
		t.Fatal(again)
	}
	if again = readTasks(t, w.askWith(aliceHere, "PATCH", task, `{"text":"Prime","person":"dana"}`, edit, 1), 200); !again.Replayed {
		t.Fatal(again)
	}
	assertError(t, w.askWith(aliceHere, "POST", base, `{"text":"Other","person":"dana"}`, add, 1), 409, "idempotency_conflict")
	assertError(t, w.askWith(aliceHere, "POST", base, body, w.key(), 1), 400, "invalid_person")
	assertError(t, w.askWith(bobHere, "POST", base, body, add, 1), 404, "not_found")
	if got := readTasks(t, w.ask(aliceHere, "GET", base, ""), 200); taskLines(got) != "Prime ready" {
		t.Fatal(got)
	}
	w.limit("bob")
	assertError(t, w.askWith(aliceHere, "POST", base, body, add, 1), 404, "not_found")
}

// The Worker takes an approved folder change later. A task that is open by then holds the change back.
func TestFolderChangeWaitsForTasks(t *testing.T) {
	for _, when := range []string{"added", "reopened", "after the Worker took it"} {
		t.Run(when, func(t *testing.T) {
			m := newTestManager(t, managerConfig(4, 16, 8))
			created, _, err := m.AdmitThreadAs("folder-ticket", "alice", restjobs.Request{Repository: "site", Task: "change title"})
			if err != nil {
				t.Fatal(err)
			}
			h := newTestHandler(t, m, nil)
			f := mergeFixture{manager: m, handler: h, threadID: created.Thread.ID}
			sync := folderSyncRequest{BranchChecks: true, WorkerID: "worker", BootID: "boot", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}
			h.folders.sync(sync)
			claim, err := m.ClaimNextAttemptForWorker("worker", "boot")
			if err != nil {
				t.Fatal(err)
			}
			if err := m.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "title", Added: 1}}}); err != nil {
				t.Fatal(err)
			}
			if err := m.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			text := "Tell the team"
			var task string
			var revision int64 = 1
			if when == "reopened" {
				task = f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"}).TaskID
				f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskComplete, ID: task, Revision: 1, Key: "done"})
			}
			approve := func() {
				t.Helper()
				if res := f.merge(t, alice, true); res.Code != 202 {
					t.Fatal(res.Code, res.Body)
				}
			}
			approve()
			var taken []folderActionDeliver
			if when == "after the Worker took it" {
				taken = h.folders.sync(sync).Actions
			}
			if when == "reopened" {
				f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskReopen, ID: task, Revision: 2, Key: "reopen"})
				revision = 3
			} else {
				task = f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"}).TaskID
			}
			shows := func(want string) {
				t.Helper()
				if body := teammateGet(t, h, "/v1/threads/"+f.threadID, alice).Body.String(); !strings.Contains(body, want) {
					t.Fatalf("%s\nlacks %q", body, want)
				}
			}
			finish := func() {
				t.Helper()
				f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskComplete, ID: task, Revision: revision, Key: "last"})
			}
			closed := func(want bool) {
				t.Helper()
				if s, err := m.GetThread(f.threadID); err != nil || (s.Thread.CompletedAt != nil) != want {
					t.Fatalf("%+v, %v", s.Thread, err)
				}
			}
			if taken != nil {
				sync.Results = []folderResultDTO{{ID: taken[0].ID, OK: true}}
				h.folders.sync(sync)
				shows("The change was applied, but a task was still open.")
				closed(false)
				finish()
				if _, err := m.CompleteThreadAs(f.threadID, "alice", false); err != nil {
					t.Fatal(err)
				}
				return
			}
			if got := h.folders.sync(sync).Actions; len(got) != 0 {
				t.Fatalf("the Worker got %+v with an open task", got)
			}
			shows("Nothing was applied, because this ticket has open tasks.")
			closed(false)

			finish()
			approve()
			actions := h.folders.sync(sync).Actions
			if len(actions) != 1 {
				t.Fatalf("actions %+v", actions)
			}
			sync.Results = []folderResultDTO{{ID: actions[0].ID, OK: true}}
			h.folders.sync(sync)
			closed(true)
		})
	}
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

// GitHub cannot take a merge back, so a task that comes after the last check leaves the ticket open until it is done.
func TestTaskAddedAfterTheMerge(t *testing.T) {
	f := newGitHubMergeFixture(t)
	text, task := "Tell the team", ""
	f.github.onRead = func() {
		if f.github.puts.Load() == 1 && task == "" {
			task = f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Key: "add"}).TaskID
		}
	}
	wantMergeError(t, f.merge(t, alice, false), http.StatusConflict, "merged_not_done")
	for _, done := range []bool{false, true} {
		if done {
			f.changeTask(t, restjobs.TaskChange{Do: restjobs.TaskComplete, ID: task, Revision: 1, Key: "done"})
		}
		snapshot, err := f.manager.GetThread(f.threadID)
		if err != nil {
			t.Fatal(err)
		}
		f.handler.checkMergedResult(t.Context(), f.manager, restjobs.SummarizeThread(snapshot))
		if s, err := f.manager.GetThread(f.threadID); err != nil || (s.Thread.CompletedAt != nil) != done {
			t.Fatalf("task done %t: %+v, %v", done, s.Thread, err)
		}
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

func TestPostgresTaskIssueReview(t *testing.T) {
	fake := newIntakeIssueFake(t)
	var edited atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/issues/1") {
			fake.server.Config.Handler.ServeHTTP(w, r)
			return
		}
		report := issueOneJSON
		if edited.Load() {
			report = strings.Replace(report, "blank page", "blue page", 1)
		}
		_, _ = w.Write([]byte(report))
	}))
	defer server.Close()
	h := newGitHubTestHandler(t, server.URL)
	h.config.MaxTaskBytes = 65536
	h.config.People = []Person{{ID: "admin", Role: "operator", Enabled: true}}
	connectGitHub(t, h, githubTestToken)
	if r := addGitHubProject(h, "octo/gadgets"); r.Code != 201 {
		t.Fatal(r.Code)
	}
	s := newPostgresAPIStore(t, 2, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 65536})
	h.manager = s
	h.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Store: s}
	h.harness.agents = map[string]*agentHarness{"builder": {}}
	r := intakeCall(h, "POST", "/v1/projects/gadgets/github-issues", `{"repository":"octo/gadgets","id":101,"number":1}`)
	var result struct{ Ticket string }
	if json.Unmarshal(r.Body.Bytes(), &result) != nil || result.Ticket == "" {
		t.Fatal(r.Code, r.Body.String())
	}
	id := result.Ticket
	path := "/v1/threads/" + id + "/tasks"
	post := func(action, body, key string, status int) ticketTasks {
		t.Helper()
		req := httptest.NewRequest("POST", path+action, strings.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1"`)
		res := httptest.NewRecorder()
		h.ServeAsDashboardOperator(res, req)
		if status == 409 && !strings.Contains(res.Body.String(), "issue_changed") {
			t.Fatalf("expected issue_changed, got %d %s", res.Code, res.Body)
		}
		return readTasks(t, res, status)
	}
	post("", `{"text":"Build","agent":"builder"}`, "build", 201)
	next := post("", `{"text":"Test","agent":"builder"}`, "test", 201)
	waiting := post("/start", "", "wait", 200)
	if !strings.Contains(waiting.WaitReason, "review") || !strings.Contains(waiting.WaitReason, "start") {
		t.Fatalf("missing review instruction: %q", waiting.WaitReason)
	}
	snap, err := s.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	issue := *snap.Thread.GitHub
	review := fmt.Sprintf(`{"issue_version":%q}`, issue.Version)
	const stale = `{"issue_version":"stale"}`
	req := httptest.NewRequest("POST", path+"/start", strings.NewReader(review))
	req.Header.Set("Idempotency-Key", "reader")
	req.Header.Set("Content-Type", "application/json")
	denied := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(denied, req, alice)
	if denied.Code != 404 {
		t.Fatalf("reader review: %d", denied.Code)
	}
	post("/start", stale, "old", 409)
	if post("/start", review, "start", 200).WaitReason != "" {
		t.Fatal("review did not clear wait")
	}
	claim := func(key string) restjobs.AttemptClaim {
		t.Helper()
		c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"gadgets"}, restjobs.FolderEligibility{TicketTasks: true}, true, []string{"builder"}, []restjobs.HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := claim("first")
	edited.Store(true)
	snap, err = s.GetThread(id)
	if err != nil || !h.refreshIssue(t.Context(), snap, true) {
		t.Fatal("could not refresh issue")
	}
	if err := s.FinishRemoteAttempt(first.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "built"}); err != nil {
		t.Fatal(err)
	}
	list := readTasks(t, intakeCall(h, "GET", path, ""), 200)
	if list.WaitReason != waiting.WaitReason || list.Tasks[0].Result != "built" || len(list.Tasks[1].Runs) != 0 {
		t.Fatalf("lost result or wait: %+v", list)
	}
	post("/start", review, "before-edit", 409)
	snap, err = s.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	review = fmt.Sprintf(`{"issue_version":%q}`, snap.Thread.GitHub.Version)
	post("/start", review, "resume", 200)
	second := claim("second")
	if err := s.FinishRemoteAttempt(second.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{}); err != nil {
		t.Fatal(err)
	}
	retry := "/" + next.TaskID + "/retry"
	edited.Store(false)
	post(retry, review, "old-retry", 409)
	post(retry, fmt.Sprintf(`{"issue_version":%q}`, issue.Version), "retry", 200)
	claim("retried")
}

func TestPostgresTaskActions(t *testing.T) {
	s, _ := newPostgresAPIDatabase(t, 2, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	h := newPostgresRemoteWorkerHandler(t, s)
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	h.harness.agents = map[string]*agentHarness{"builder": {}}
	ticket, _, err := s.CreateTicketAs("ticket", "alice", restjobs.Ticket{Task: "Build", Repository: "widget", Sessions: true})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/threads/" + ticket.Thread.ID + "/tasks"
	post := func(action, body, key string, status int) ticketTasks {
		t.Helper()
		req := httptest.NewRequest("POST", path+action, strings.NewReader(body))
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1"`)
		res := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(res, req, alice)
		return readTasks(t, res, status)
	}
	added := post("", `{"text":"Build it","agent":"builder"}`, "add", 201)
	post("/start", "", "start", 200)
	if !post("/start", "", "start", 200).Replayed {
		t.Fatal("start not replayed")
	}
	tasks := readTasks(t, teammateGet(t, h, path, alice), 200).Tasks
	if len(tasks) != 1 || len(tasks[0].Runs) != 1 || tasks[0].Runs[0].WaitReason != "needs_task_worker" {
		t.Fatalf("waiting: %+v", tasks)
	}
	claim, err := s.ClaimRemoteAttemptWithFolders(t.Context(), "one", "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketTasks: true}, true, []string{"builder"}, []restjobs.HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{}); err != nil {
		t.Fatal(err)
	}
	retry := "/" + added.TaskID + "/retry"
	post(retry, "", "retry", 200)
	if !post(retry, "", "retry", 200).Replayed {
		t.Fatal("retry not replayed")
	}
	claim, err = s.ClaimRemoteAttemptWithFolders(t.Context(), "two", "worker", "boot", []string{"widget"}, restjobs.FolderEligibility{TicketTasks: true}, true, []string{"builder"}, []restjobs.HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRemoteAttempt(claim.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{Reply: "Blue?", AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Blue?"}}); err != nil {
		t.Fatal(err)
	}
	if runs := readTasks(t, teammateGet(t, h, path, alice), 200).Tasks[0].Runs; runs[len(runs)-1].State != "needs_answer" {
		t.Fatalf("a task with a question looks like one that did not start: %+v", runs)
	}
	h.config.DashboardOperatorID = "admin"
	res := httptest.NewRecorder()
	h.ServeAsDashboardOperator(res, httptest.NewRequest("GET", path, nil))
	if runs := readTasks(t, res, 200).Tasks[0].Runs; len(runs) != 2 || runs[0].State != "failed" {
		t.Fatalf("an operator may stop and retry, but does not see the runs: %+v", runs)
	}
	post("/stop", "", "stop", 200)
	if _, err := s.AddComment(t.Context(), restjobs.Comment{ThreadID: ticket.Thread.ID, Author: "alice", Body: "Green", Key: "answer", CanStart: true}); err != nil {
		t.Fatal(err)
	}
	// The history keeps a question after its answer. The runs' instructions are nobody's words: only the ticket's own text shows.
	body := teammateGet(t, h, "/v1/threads/"+ticket.Thread.ID+"/entries", alice).Body.String()
	if !strings.Contains(body, `"kind":"question"`) || !strings.Contains(body, `"body":"Green"`) {
		t.Fatalf("no question or answer in the history: %s", body)
	}
	if strings.Contains(body, "Your task:") || strings.Count(body, `"kind":"request"`) != 1 || !strings.Contains(body, `"body":"Build"`) {
		t.Fatalf("instructions shown as a person's words: %s", body)
	}
	// Each run, also after Try again and an answer, still gets and keeps them.
	post("/start", "", "again", 200)
	snapshot, err := s.GetThread(ticket.Thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Jobs) != 3 || !strings.Contains(snapshot.Jobs[2].Request.Task, "Answer: Green") {
		t.Fatalf("no run for the answer: %+v", snapshot.Jobs)
	}
	for _, job := range snapshot.Jobs {
		if !job.TaskRun() || !strings.Contains(job.Request.Task, "Your task: Build it") {
			t.Fatalf("a run lost its instructions: %q", job.Request.Task)
		}
	}
	// The one who starts the tasks did not write the ticket either.
	snapshot.Jobs[0].Submitter = "bob"
	for _, entry := range timeline(snapshot, nil, nil, "alice") {
		if entry.Kind == "request" && entry.Author != "alice" {
			t.Fatalf("the ticket's text is said to be by %q", entry.Author)
		}
	}
}

func TestCreateWithTasks(t *testing.T) {
	w := newListWorld(t)
	const path = "/v1/threads"
	key := w.key()
	post := func(rows string) *httptest.ResponseRecorder {
		return w.askWith(bobHere, "POST", path, `{"repository":"widget","task":"Travel","start":false,"tasks":`+rows+"}", key, 0)
	}
	for _, rows := range []string{`[]`, `null`, `[{"text":"One","person":"gone"}]`, `[{"text":"One","owner":"bob"}]`, `[{"text":"One","waits_for":[1]}]`, `[{"text":"One"},{"text":"  "}]`} {
		if res := post(rows); res.Code < 400 || res.Code >= 500 {
			t.Fatalf("%s: %d %s", rows, res.Code, res.Body)
		}
	}
	const rows = `[{"text":"Choose","waits_for":[2],"person":"dana"},{"text":"Look","waits_for":[]}]`
	var created ticketCreated
	for _, replay := range []bool{false, true} {
		res := post(rows)
		if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &created) != nil || created.Replayed != replay {
			t.Fatalf("%d %s", res.Code, res.Body)
		}
	}
	list := readTasks(t, w.ask(bobHere, "GET", path+"/"+created.Thread.ID+"/tasks", ""), 200)
	if taskLines(list) != "Choose waiting, Look ready" || list.Tasks[0].Person.ID != "dana" {
		t.Fatal(list)
	}
	assertError(t, post(`[{"text":"Other"}]`), 409, "idempotency_conflict")
}

// The in-memory store keeps tasks for people only, also when the server has remote Workers.
func TestCreateWithAgentTasksUnavailable(t *testing.T) {
	w := newListWorld(t)
	ask := func(path, body string) string {
		t.Helper()
		res := w.ask(bobHere, "POST", path, body)
		assertError(t, res, 409, "agent_tasks_unavailable")
		return res.Body.String()
	}
	tasks := "/v1/threads/" + w.todo("bob", "widget", "Plan") + "/tasks"
	for _, remote := range []*RemoteWorkerAPIConfig{nil, {Secret: []byte(remoteTestSecret)}} {
		w.handler.config.RemoteWorkerAPI = remote
		want := ask(tasks, `{"text":"Look","agent":"automatic"}`)
		for _, start := range []string{"false", "true"} {
			if got := ask("/v1/threads", `{"repository":"widget","task":"Travel","start":`+start+`,"tasks":[{"text":"Look","agent":"automatic"}]}`); got != want {
				t.Fatalf("remote %v: %s, want %s", remote != nil, got, want)
			}
		}
	}
}

func TestCreateWithTaskForSomeoneWithoutAccess(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("alice")
	create := func(person string) *httptest.ResponseRecorder {
		return w.ask(aliceHere, "POST", "/v1/threads", `{"repository":"`+limitedProject+`","task":"Plan","start":false,"tasks":[{"text":"Paint","person":"`+person+`"}]}`)
	}
	assertError(t, create("dana"), 400, "invalid_person")
	if res := create("alice"); res.Code != 202 {
		t.Fatal(res.Code, res.Body)
	}
}

func TestPostgresCreateWithTasks(t *testing.T) {
	s, _ := newPostgresAPIDatabase(t, 2, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	h := newPostgresRemoteWorkerHandler(t, s)
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	h.harness.agents = map[string]*agentHarness{"builder": {}}
	create := func(fields string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/threads", strings.NewReader(`{"repository":"widget","task":"Travel","tasks":[{"text":"Look","agent":"builder"},{"text":"Choose","person":"alice"}],`+fields+`}`))
		req.Header.Set("Idempotency-Key", "plan")
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(res, req, alice)
		return res
	}
	for _, field := range []string{`"owner":""`, `"owner":"alice"`, `"agent":""`, `"agent":"builder"`, `"no_publish":false`, `"no_publish":true`} {
		for _, start := range []string{`"start":true,`, `"start":false,`} {
			if res := create(start + field); res.Code != 400 || !strings.Contains(res.Body.String(), `"invalid_request"`) {
				t.Fatalf("%s%s: %d %s", start, field, res.Code, res.Body)
			}
		}
	}
	var created ticketCreated
	for _, replay := range []bool{false, true} {
		res := create(`"start":true`)
		if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &created) != nil || created.Replayed != replay {
			t.Fatalf("%d %s", res.Code, res.Body)
		}
	}
	assertError(t, create(`"start":false`), 409, "idempotency_conflict")
	tasks := readTasks(t, teammateGet(t, h, "/v1/threads/"+created.Thread.ID+"/tasks", alice), 200).Tasks
	if len(tasks) != 2 || len(tasks[0].Runs) != 1 || tasks[1].State != "waiting" {
		t.Fatal(tasks)
	}
}
