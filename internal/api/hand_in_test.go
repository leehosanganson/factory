package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// handInNotes is a notebook backend that keeps who wrote each version, as the Worker does.
type handInNotes struct {
	fakePages
	credits map[string][]string
	// lose makes the next saves answer with no result although they saved the page.
	lose int
	down bool
	// listed is the list of pages, when set.
	listed string
}

var errNoAnswer = &notebookCallError{respond: func(http.ResponseWriter) {}}

func (b *handInNotes) Save(_ context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error) {
	key := notebook + "/" + pagePath
	if b.down {
		return nil, errNoAnswer
	}
	if current, exists := b.pages[key]; exists && current != content {
		return nil, &notebookCallError{code: "page_exists", respond: func(http.ResponseWriter) {}}
	} else if !exists {
		b.credits[key] = append(b.credits[key], credits)
	}
	answer, err := b.saveLocked(notebook, pagePath, content, baseHash)
	if b.lose > 0 {
		b.lose--
		return nil, errNoAnswer
	}
	return answer, err
}

func (b *handInNotes) callNotebook(_ context.Context, kind, notebook string, args any) (json.RawMessage, error) {
	if b.down {
		return nil, errNoAnswer
	}
	switch kind {
	case "history":
		versions := []projectsfolder.Version{}
		for _, credits := range b.credits[notebook+"/"+args.(map[string]string)["path"]] {
			versions = append(versions, projectsfolder.Version{Credits: credits})
		}
		return json.Marshal(map[string]any{"versions": versions})
	case "list_pages":
		if b.listed != "" {
			return json.RawMessage(b.listed), nil
		}
		return json.RawMessage(`{"pages":[]}`), nil
	}
	return nil, errors.New("unexpected call " + kind)
}

type handInTest struct {
	*testing.T
	store *restjobs.PostgresStore
	h     *Handler
	notes *handInNotes
}

func newHandInTest(t *testing.T) *handInTest {
	store, _ := newPostgresRemoteWorkerHTTPFixture(t)
	test := &handInTest{T: t, store: store, notes: &handInNotes{fakePages: fakePages{pages: map[string]string{}}, credits: map[string][]string{}}}
	test.restart()
	if err := store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		project, err := tx.Create(ctx, "Home", "")
		return errors.Join(err, tx.PlaceFolder(ctx, "widget", project, true), tx.PlaceFolder(ctx, "plan", project, false))
	}); err != nil {
		t.Fatal(err)
	}
	return test
}

// restart gives the same store and notes a new Controller.
func (test *handInTest) restart() {
	test.Helper()
	config := Config{
		MaxRequestBodyBytes: 2048, MaxTaskBytes: 1024, RepositoryAliases: map[string]struct{}{"widget": {}},
		Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil },
		People:          []Person{{ID: "alice", Name: "Writer", Role: "submitter", Enabled: true}, {ID: "bob", Role: "submitter", Enabled: true}, {ID: "admin", Role: "operator", Enabled: true}},
		RemoteWorkerAPI: &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: test.store},
	}
	h, err := New(test.store, newPrincipalTestHandler(test.T, test.store, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true}).key, config)
	if err != nil {
		test.Fatal(err)
	}
	h.harness.agents = map[string]*agentHarness{"pi": {present: true, settings: HarnessSettings{Revision: 1, Validation: 1, Provider: "anthropic", Model: "m", Status: "passed", Confirmed: true}}}
	h.harness.names = map[string]agentName{"pi": {Name: "Product"}}
	passOnTestWorker(h, "http-worker")
	h.folders.sync(folderSyncRequest{WorkerID: "http-worker", BootID: "http-boot", Projects: []FolderProject{{Name: "plan", Title: "Plan", State: "ready", Kind: "notebook", Versioned: true}}})
	h.pages, h.backend = test.notes, test.notes
	test.h = h
}

func (test *handInTest) claim(extra string) (postgresHTTPWorkerClaim, string) {
	test.Helper()
	return test.claimAs("claim-1", extra)
}

func (test *handInTest) claimAs(id, extra string) (postgresHTTPWorkerClaim, string) {
	test.Helper()
	ready := `"pi"`
	if test.h.harness.agents["build"] != nil {
		ready += `,"build"`
	}
	body := `{"claim_id":"` + id + `","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":[` + ready + `],"thread_sessions":true,"reply_jobs":true` + extra + `}`
	r := remoteRequest(test.h, "/v1/worker/claims", body, remoteTestSecret)
	var claim postgresHTTPWorkerClaim
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &claim) != nil {
		test.Fatalf("claim %d: %s", r.Code, r.Body)
	}
	return claim, r.Body.String()
}

const handInWorker = `,"project_replies":true,"hand_in":true`

// run is a run on a ticket of alice, claimed by a Worker that knows the hand-in.
func (test *handInTest) run() (postgresHTTPWorkerClaim, string) {
	test.Helper()
	thread, _, err := test.store.AdmitSessionThreadAs("run", "alice", restjobs.Request{Repository: "widget", Task: "Decide", Agent: "pi"})
	if err != nil {
		test.Fatal(err)
	}
	claim, body := test.claim(handInWorker)
	if !strings.Contains(body, `"hand_in":true`) {
		test.Fatalf("the claim does not allow a hand-in: %s", body)
	}
	return claim, thread.Thread.ID
}

func (test *handInTest) finish(claim postgresHTTPWorkerClaim, status string, files ...restjobs.HandInFile) (int, string) {
	test.Helper()
	left, err := json.Marshal(restjobs.HandIn{Files: files})
	if err != nil {
		test.Fatal(err)
	}
	body := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"reply":"Done.","checks":[]`, 1)
	body = strings.Replace(body, `"status":"succeeded"`, `"status":"`+status+`","hand_in":`+string(left), 1)
	r := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", body, remoteTestSecret)
	return r.Code, r.Body.String()
}

func (test *handInTest) finished(claim postgresHTTPWorkerClaim, files ...restjobs.HandInFile) string {
	test.Helper()
	if code, body := test.finish(claim, "succeeded", files...); code != http.StatusOK {
		test.Fatalf("finish %d: %s", code, body)
	}
	job, err := test.store.Get(claim.Job.ID)
	if err != nil || job.Status != restjobs.StatusSucceeded {
		test.Fatalf("run is %s: %v", job.Status, err)
	}
	return job.Verification.Reply
}

// tickets are those besides the one that the test made.
func (test *handInTest) tickets(besides string) []restjobs.ThreadSnapshot {
	test.Helper()
	page, err := test.store.ListThreads(test.Context(), 0, 0, 50)
	if err != nil {
		test.Fatal(err)
	}
	var made []restjobs.ThreadSnapshot
	for _, thread := range page.Threads {
		if thread.ID == besides {
			continue
		}
		snapshot, err := test.store.GetThread(thread.ID)
		if err != nil {
			test.Fatal(err)
		}
		made = append(made, snapshot)
	}
	return made
}

func note(name, text string) restjobs.HandInFile {
	return restjobs.HandInFile{Kind: restjobs.HandInNote, Name: name, Text: text}
}

func ticket(name, text string) restjobs.HandInFile {
	return restjobs.HandInFile{Kind: restjobs.HandInTicket, Name: name, Text: text}
}

const decisionNote = "---\ntype: decision\n---\n\n# Build the [smallest] version\n\nIt is enough.\n"

func (test *handInTest) checkMade(answer, besides, person string) {
	test.Helper()
	const page = "plan/pages/Build the [smallest] version.md"
	if len(test.notes.pages) != 1 || test.notes.pages[page] != "---\ntype: decision\n---\n# Build the [smallest] version\n\nIt is enough.\n" {
		test.Fatalf("notes: %q", test.notes.pages)
	}
	by := projectsfolder.DecodeContributors(test.notes.credits[page][0])
	if len(by) != 1 || by[0].Person != person || by[0].Label != "Product" || !by[0].Direct {
		test.Errorf("the note is by %+v", by)
	}
	made := test.tickets(besides)
	if len(made) != 1 {
		test.Fatalf("%d tickets", len(made))
	}
	thread := made[0].Thread
	if thread.Status != restjobs.ThreadStatusTodo || len(made[0].Jobs) != 0 || thread.Task != "Add export\n\n@pi start this now." || thread.Via != "Product" || thread.Submitter != person || thread.Repository != "widget" {
		test.Errorf("ticket: %+v with %d runs", thread, len(made[0].Jobs))
	}
	if want := "Done.\n\nMade:\n- [Build the \\[smallest\\] version](#asset/" + test.h.pageAssetID("plan", "Build the [smallest] version.md") + ")\n- [Add export](#asset/" + test.h.ticketAssetID(thread.ID) + ")"; answer != want {
		test.Errorf("answer:\n%s\nwant:\n%s", answer, want)
	}
}

func handedIn() []restjobs.HandInFile {
	return []restjobs.HandInFile{note("decision.md", decisionNote), ticket("export.md", "# Add export\r\n@pi start this now.\r\n")}
}

func TestPostgresHandInOfARun(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	answer := test.finished(claim, handedIn()...)
	test.checkMade(answer, thread, "alice")
	// The answer to the finish was lost, so the Worker sends it again, also to a Controller that restarted.
	test.restart()
	test.checkMade(test.finished(claim, handedIn()...), thread, "alice")
	if jobs, err := test.store.ClaimRemoteAttempt(t.Context(), "claim-2", "http-worker", "http-boot", []string{"widget"}, true); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
		t.Fatalf("the mention in the ticket started %+v: %v", jobs, err)
	}
}

func (test *handInTest) mention(person string) (postgresHTTPWorkerClaim, string, string) {
	test.Helper()
	thread, _, err := test.store.CreateTicketAs("ticket", "admin", restjobs.Ticket{Repository: "widget", Task: "Export?"})
	if err != nil {
		test.Fatal(err)
	}
	entry, err := test.store.AddComment(test.Context(), restjobs.Comment{ThreadID: thread.Thread.ID, Key: "comment", Author: person, Body: "@pi yes", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi", Name: "Product"}}}, Reply: &restjobs.ReplyPolicy{Repository: "widget", ReadyAgents: []string{"pi"}}})
	if err != nil || len(entry.SkippedReplies) > 0 {
		test.Fatalf("comment %+v: %v", entry, err)
	}
	claim, body := test.claim(handInWorker)
	return claim, thread.Thread.ID, body
}

func TestPostgresReplyOnlyRetryAfterHandIn(t *testing.T) {
	test := newHandInTest(t)
	run, thread := test.run()
	if res := finishPostgresHTTPWorkerJob(t, test.h, run); res.Code != http.StatusOK {
		t.Fatalf("finish run: %d %s", res.Code, res.Body)
	}
	ask := func() {
		t.Helper()
		res := keyedRequest(test.h, "POST", "/v1/threads/"+thread+"/comments", `{"body":"@pi make tickets","reply_only":true}`, namedPrincipalToken("alice"), "ask")
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "started_job_id") {
			t.Fatalf("comment: %d %s", res.Code, res.Body)
		}
	}
	ask()
	claim, _ := test.claimAs("reply", handInWorker)
	test.finished(claim, handedIn()...)
	test.restart()
	ask()
	replies, err := test.store.ThreadReplies(t.Context(), thread)
	if err != nil || len(replies) != 1 {
		t.Fatalf("replies %+v: %v", replies, err)
	}
	test.checkMade(replies[0].Text, thread, "alice")
}

func TestPostgresHandInOfAMention(t *testing.T) {
	test := newHandInTest(t)
	claim, thread, body := test.mention("admin")
	if !strings.Contains(body, `"hand_in":true`) || !strings.Contains(body, "your hand-in folder") {
		t.Fatalf("the claim does not allow a hand-in: %s", body)
	}
	test.finished(claim, handedIn()...)
	replies, err := test.store.ThreadReplies(t.Context(), thread)
	if err != nil || len(replies) != 1 {
		t.Fatalf("replies %+v: %v", replies, err)
	}
	test.checkMade(replies[0].Text, thread, "admin")
}

// Each request loses its way at another place, and still everything is made once.
func taskFile(text string) restjobs.HandInFile {
	return restjobs.HandInFile{Kind: "tasks", Name: "tasks.md", Text: text}
}

func TestPostgresHandInTasks(t *testing.T) {
	test := newHandInTest(t)
	claim, id := test.run()
	file := taskFile("- [Product] Build\n- [Writer] Choose\n- [] Review\n- [Hidden] Secret\nordinary text\n- [] " + strings.Repeat("a", 501) + "\n" + strings.Repeat("- [] Next\n", 6))
	answer := test.finished(claim, file)
	for _, want := range []string{"Build", "Choose", "Review", "Not made:", "name", "500", "10 tasks"} {
		if !strings.Contains(answer, want) {
			t.Errorf("missing %s: %s", want, answer)
		}
	}
	if strings.Contains(answer, "Hidden") {
		t.Fatal("leaked name")
	}
	tasks, err := test.store.TicketTasks(t.Context(), id)
	if err != nil || len(tasks) != 7 || tasks[0].Agent != "pi" || tasks[1].Person != "alice" || tasks[2].Person != "" || tasks[2].Agent != "" || len(tasks[2].WaitsFor) != 2 || tasks[0].AddedBy != "pi" || tasks[0].AddedByKind != "agent" {
		t.Fatalf("tasks %+v: %v", tasks, err)
	}
	if snap, err := test.store.GetThread(id); err != nil || len(snap.Jobs) != 1 {
		t.Fatal("started without Start", err)
	}
}

func TestPostgresHandInTasksRetry(t *testing.T) {
	test := newHandInTest(t)
	claim, id := test.run()
	files := append([]restjobs.HandInFile{taskFile("- [] First\n- [] Second")}, handedIn()...)
	test.notes.lose = 1
	if code, _ := test.finish(claim, "succeeded", files...); code != 503 {
		t.Fatal(code)
	}
	test.restart()
	test.finished(claim, files...)
	test.restart()
	test.finished(claim, files...)
	if tasks, err := test.store.TicketTasks(t.Context(), id); err != nil || len(tasks) != 2 {
		t.Fatal(tasks, err)
	}
}

func TestPostgresHandInTasksAtOnce(t *testing.T) {
	test := newHandInTest(t)
	claim, id := test.run()
	for i := range 9 {
		text := fmt.Sprintf("existing %d", i)
		if _, err := test.store.ChangeTicketTaskAs(id, "alice", false, restjobs.TaskChange{Do: restjobs.TaskAdd, Key: text, Text: &text, Agent: "connected-a:Agent"}); err != nil {
			t.Fatal(err)
		}
	}
	file := taskFile("- [Writer] Tenth\n- [Product] Eleventh\n- [Writer] Twelfth")
	done := make(chan int, 2)
	for range 2 {
		go func() { code, _ := test.finish(claim, "succeeded", file); done <- code }()
	}
	for range 2 {
		if code := <-done; code != 200 {
			t.Errorf("finish: %d", code)
		}
	}
	answer := test.finished(claim, file)
	if strings.Count(answer, "a person must assign") != 1 {
		t.Fatal(answer)
	}
	tasks, err := test.store.TicketTasks(t.Context(), id)
	if err != nil || len(tasks) != 12 || tasks[9].Person != "alice" || tasks[10].Agent != "" || tasks[11].Person != "" {
		t.Fatal(tasks, err)
	}
}

func TestPostgresHandInTasksMention(t *testing.T) {
	for _, person := range []string{"admin", "bob"} {
		test := newHandInTest(t)
		claim, id, _ := test.mention(person)
		answer := test.finished(claim, taskFile("- [Product] Check"))
		tasks, err := test.store.TicketTasks(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if person == "admin" {
			if len(tasks) != 1 || tasks[0].Agent != "pi" {
				t.Fatal(tasks, answer)
			}
		} else if len(tasks) != 0 || !strings.Contains(answer, "cannot change this ticket") {
			t.Fatal(tasks, answer)
		}
	}
}

func TestPostgresHandInTasksRefused(t *testing.T) {
	for _, name := range []string{"empty", "failed", "canceled", "lost access"} {
		t.Run(name, func(t *testing.T) {
			test := newHandInTest(t)
			claim, id := test.run()
			file := taskFile("- [Product] Check")
			switch name {
			case "empty":
				if got := test.finished(claim, taskFile("\n")); !strings.Contains(got, "no tasks") {
					t.Fatal(got)
				}
			case "failed":
				if code, _ := test.finish(claim, "failed", file); code != 400 {
					t.Fatal(code)
				}
			case "canceled":
				if _, err := test.store.Cancel(claim.Job.ID); err != nil {
					t.Fatal(err)
				}
				if code, _ := test.finish(claim, "succeeded", file); code != 409 {
					t.Fatal(code)
				}
			case "lost access":
				if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
					t.Fatal(err)
				}
				if got := test.finished(claim, file); !strings.Contains(got, "may not open") || strings.Contains(got, "Product") {
					t.Fatal(got)
				}
			}
			if tasks, err := test.store.TicketTasks(t.Context(), id); err != nil || len(tasks) != 0 {
				t.Fatal(tasks, err)
			}
		})
	}
}

func TestPostgresHandInIsMadeOnce(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	files := handedIn()
	test.notes.lose = 1
	if code, _ := test.finish(claim, "succeeded", files...); code != http.StatusServiceUnavailable {
		t.Fatalf("a finish with a lost note = %d", code)
	}
	if job, _ := test.store.Get(claim.Job.ID); job.Status != restjobs.StatusRunning {
		t.Fatalf("the run is %s before its hand-in is decided", job.Status)
	}
	// Someone writes in the note before the Worker asks again.
	const page = "plan/pages/Build the [smallest] version.md"
	first := test.notes.pages[page]
	test.notes.pages[page] = first + "\nMore.\n"
	test.restart()
	answer := test.finished(claim, files...)
	if test.notes.pages[page] != first+"\nMore.\n" {
		t.Error("the note of a person was changed")
	}
	test.notes.pages[page] = first
	test.checkMade(answer, thread, "alice")
}

// A cancellation that comes after the first note is too late, and one before it means that nothing is made.
func TestPostgresHandInAndCancellation(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		test := newHandInTest(t)
		claim, thread := test.run()
		if _, err := test.store.Cancel(claim.Job.ID); err != nil {
			t.Fatal(err)
		}
		if code, body := test.finish(claim, "succeeded", handedIn()...); code != http.StatusConflict {
			t.Fatalf("finish %d: %s", code, body)
		}
		if made := test.tickets(thread); len(made) > 0 || len(test.notes.pages) > 0 {
			t.Fatalf("a canceled run made %v and %v", made, test.notes.pages)
		}
	})
	t.Run("after", func(t *testing.T) {
		test := newHandInTest(t)
		claim, thread := test.run()
		test.notes.lose = 1
		test.finish(claim, "succeeded", handedIn()...)
		if _, err := test.store.Cancel(claim.Job.ID); err != nil {
			t.Fatal(err)
		}
		test.checkMade(test.finished(claim, handedIn()...), thread, "alice")
	})
	for _, status := range []string{"failed", "canceled"} {
		t.Run(status, func(t *testing.T) {
			test := newHandInTest(t)
			claim, thread := test.run()
			if code, _ := test.finish(claim, status, handedIn()...); code != http.StatusBadRequest {
				t.Fatalf("a hand-in of a %s run = %d", status, code)
			}
			if made := test.tickets(thread); len(made) > 0 || len(test.notes.pages) > 0 {
				t.Fatalf("a %s run made %v and %v", status, made, test.notes.pages)
			}
		})
	}
}

func TestPostgresHandInCreatesDatabasePage(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	if err := test.store.CreateNotebook(t.Context(), "plan", "Plan"); err != nil {
		t.Fatal(err)
	}
	test.h.keepNotebooksIn(test.store)
	answer := test.finished(claim, note("decision.md", "# Decision"))
	_, text, err := test.store.ReadNote(t.Context(), "plan", "pages/Decision.md")
	if err != nil || !strings.Contains(text, "# Decision") || !strings.Contains(answer, "[Decision](#asset/") {
		t.Errorf("answer: %s; page %q: %v", answer, text, err)
	}
}

// Alice's own notebook is in a project whose main notebook bob opens too. What her agent leaves stays with her: the new
// note, the new ticket and the proof.
func TestPostgresHandInOfAPrivateNotebook(t *testing.T) {
	test := newHandInTest(t)
	const secret, private = "Lavender", "garden-k3wq7z"
	for name, title := range map[string]string{"plan": "Plan", private: "Our garden"} {
		if err := test.store.CreateNotebook(t.Context(), name, title); err != nil {
			t.Fatal(err)
		}
	}
	if err := test.store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		groups, err := tx.StoredProjectGroups(ctx)
		if err != nil {
			return err
		}
		return errors.Join(tx.PlaceFolder(ctx, private, groups[0].ID, false), tx.ChooseMain(ctx, groups[0].ID, "plan"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: private, Limited: true, Members: []string{"alice"}, ChangedBy: "admin", KnownAliases: []string{"widget", "plan"}}); err != nil {
		t.Fatal(err)
	}
	test.h.keepNotebooksIn(test.store)
	thread, _, err := test.store.AdmitSessionThreadAs("run", "alice", restjobs.Request{Repository: private, Task: "Plant", Agent: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(`{"claim_id":"claim-1","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true,"sandboxed":true`+handInWorker+`}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	r.Header.Set("Factory-Working-Notes", "1")
	r.Header.Set("Factory-Notes-Hand-In", "1")
	answer := httptest.NewRecorder()
	test.h.ServeHTTP(answer, r)
	var claim postgresHTTPWorkerClaim
	if answer.Code != http.StatusOK || json.Unmarshal(answer.Body.Bytes(), &claim) != nil || !strings.Contains(answer.Body.String(), `"hand_in":true`) {
		t.Fatalf("claim %d %s", answer.Code, answer.Body)
	}
	proof, _ := json.Marshal(map[string]any{"generation": claim.Attempt.Generation, "owner_token": claim.Attempt.OwnerToken, "worker_id": claim.Attempt.WorkerID, "boot_id": claim.Attempt.BootID,
		"files": []restjobs.ProofFile{{Proof: restjobs.Proof{Name: secret + ".png"}, Data: []byte("\x89PNG\r\n\x1a\n0123456789")}}})
	if saved := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/proof", string(proof), remoteTestSecret); saved.Code != http.StatusOK {
		t.Fatalf("proof %d %s", saved.Code, saved.Body)
	}
	reply := test.finished(claim, note("new.md", "# "+secret+"\n\nBlue "+secret+" and [[Welcome]].\n"), ticket("order.md", "# Order "+secret))
	if _, text, err := test.store.ReadNote(t.Context(), private, "pages/"+secret+".md"); err != nil || !strings.Contains(text, "Blue") {
		t.Errorf("the note is not in the notebook of the run: %q %v", text, err)
	}
	made := test.tickets(thread.Thread.ID)
	if len(made) != 1 || made[0].Thread.Repository != private || strings.Count(reply, "(#asset/") != 2 {
		t.Fatalf("tickets %+v, reply %s", made, reply)
	}
	files, err := test.store.Proofs(t.Context(), claim.Job.ID)
	if err != nil || len(files[claim.Job.ID]) != 1 {
		t.Fatalf("proof %+v %v", files, err)
	}
	noteID := test.h.pageAssetID(private, secret+".md")
	see := func(person, path string) (int, string) {
		r, w := httptest.NewRequest("GET", path, nil), httptest.NewRecorder()
		test.h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: person, Role: "submitter"})
		return w.Code, w.Body.String()
	}
	inside, shown := "/v1/folder/notebooks/"+private+"/pages", "/v1/threads/"+thread.Thread.ID+"/proof/"+files[claim.Job.ID][0].Key
	for path, hers := range map[string]bool{
		shown:                  true,
		"/v1/folder/notebooks": true,
		"/v1/folder/notebooks/search?q=" + secret:    true,
		"/v1/folder/notebooks/plan/pages?links=true": false,
		inside + "?links=true":                       true,
		inside + "/" + secret + ".md":                true,
		"/v1/project-groups":                         true,
		"/v1/assets?project=" + private:              true,
		"/v1/assets?project=plan":                    true,
		"/v1/assets?links=plan":                      true,
		"/v1/assets?ids=" + noteID:                   true,
		"/v1/assets?linked_from=" + noteID:           true,
		"/v1/assets/" + noteID:                       true,
		"/v1/threads":                                true,
		"/v1/threads/" + thread.Thread.ID:            true,
		"/v1/threads/" + made[0].Thread.ID:           true,
	} {
		code, body := see("bob", path)
		if strings.Contains(body, secret) || strings.Contains(body, private) || strings.Contains(body, "Our garden") || strings.Contains(body, "PNG") {
			t.Errorf("bob reads %s = %d %s", path, code, body)
		}
		if code, body = see("alice", path); hers && code != http.StatusOK {
			t.Errorf("alice reads %s = %d %s", path, code, body)
		} else if strings.Contains(path, "q=") && !strings.Contains(body, private) {
			t.Errorf("alice does not find her note: %s = %s", path, body)
		}
	}
}

// A folder notebook keeps its run's note too, also after a restart while no Worker has reported its folders.
func TestPostgresHandInOfAFolderNotebook(t *testing.T) {
	test := newHandInTest(t)
	said := &restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationNotebookChecksSkipped}}
	if in, err := test.h.workedOnNotebook(t.Context(), "garden", said); err != nil || !in {
		t.Errorf("a run that says it was on a notebook: %t %v", in, err)
	}
	for folder, want := range map[string]bool{"plan": true, "widget": false} {
		if in, err := test.h.workedOnNotebook(t.Context(), folder, &restjobs.VerificationEvidence{}); err != nil || in != want {
			t.Errorf("%s: %t %v", folder, in, err)
		}
	}
}

// After a restart nobody knows yet that the folder of a reply is a private notebook. Its note waits for the Worker's
// report instead of going to the main notebook of the project, which more people open.
func TestPostgresHandInWaitsToKnowTheFolder(t *testing.T) {
	test := newHandInTest(t)
	if err := test.store.CreateNotebook(t.Context(), "shared", "Shared"); err != nil {
		t.Fatal(err)
	}
	if err := test.store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		groups, err := tx.StoredProjectGroups(ctx)
		if err != nil {
			return err
		}
		return errors.Join(tx.PlaceFolder(ctx, "shared", groups[0].ID, false), tx.ChooseMain(ctx, groups[0].ID, "shared"))
	}); err != nil {
		t.Fatal(err)
	}
	test.h.keepNotebooksIn(test.store)
	person := test.h.backgroundViewer("alice", test.h.accessReader())
	reply := &restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}
	home := func(folder string) (string, error) { return test.h.noteHome(t.Context(), person, folder, reply) }

	folders := test.h.folders
	test.h.folders = &folderRegistry{configured: true}
	if notebook, err := home("plan"); err == nil {
		t.Errorf("the note goes to %q before a Worker has reported the folder", notebook)
	}
	test.h.folders = folders
	if notebook, err := home("plan"); err != nil || notebook != "plan" {
		t.Errorf("after the report: %q %v", notebook, err)
	}
	if notebook, err := home("widget"); err != nil || notebook != "shared" {
		t.Errorf("a reply on code: %q %v", notebook, err)
	}
}

func TestPostgresHandInRetryChecksOriginalNotebook(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	file := note("decision.md", "# Decision")
	test.notes.down = true
	if code, _ := test.finish(claim, "succeeded", file); code != http.StatusServiceUnavailable {
		t.Fatalf("first attempt: %d", code)
	}
	test.notes.down = false
	// A new destination is available, but the retry remembers the original one.
	if err := test.store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		groups, err := tx.StoredProjectGroups(ctx)
		if err != nil {
			return err
		}
		return tx.PlaceFolder(ctx, "garden", groups[0].ID, false)
	}); err != nil {
		t.Fatal(err)
	}
	test.h.folders.sync(folderSyncRequest{WorkerID: "http-worker", BootID: "http-boot", Projects: []FolderProject{
		{Name: "plan", State: "ready", Kind: "notebook", Versioned: true},
		{Name: "garden", State: "ready", Kind: "notebook", Versioned: true},
	}})
	if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	answer := test.finished(claim, file)
	if len(test.notes.pages) != 0 || !strings.Contains(answer, "`decision.md`: the person who asked may not open this project any more") {
		t.Errorf("notes %v, answer %q", test.notes.pages, answer)
	}
}

func TestPostgresHandInNeedsAccess(t *testing.T) {
	const gone = "the person who asked may not open this project any more"
	for name, lose := range map[string]func(*handInTest){
		"project closed": func(test *handInTest) {
			if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
				t.Fatal(err)
			}
		},
		"person removed":  func(test *handInTest) { test.h.config.People = test.h.config.People[1:] },
		"person disabled": func(test *handInTest) { test.h.config.People[0].Enabled = false },
	} {
		t.Run(name, func(t *testing.T) {
			test := newHandInTest(t)
			claim, thread := test.run()
			lose(test)
			answer := test.finished(claim, handedIn()...)
			if made := test.tickets(thread); len(made) > 0 || len(test.notes.pages) > 0 {
				t.Fatalf("made %v and %v", made, test.notes.pages)
			}
			if want := "Done.\n\nNot made:\n- `decision.md`: " + gone + "\n- `export.md`: " + gone; answer != want {
				t.Errorf("answer:\n%s\nwant:\n%s", answer, want)
			}
		})
	}
	// A notebook of the same project that is closed to the person is no place for their agent's note.
	test := newHandInTest(t)
	claim, _ := test.run()
	if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	if answer := test.finished(claim, handedIn()...); len(test.notes.pages) > 0 || !strings.Contains(answer, "`decision.md`: this project has no place for notes yet") || !strings.Contains(answer, "Made:\n- [Add export]") {
		t.Errorf("notes %v, answer %q", test.notes.pages, answer)
	}
}

func TestPostgresHandInLimitsAndRefusals(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	files := []restjobs.HandInFile{{Name: "loose.md", Refused: restjobs.HandInMisplaced}, {Kind: restjobs.HandInNote, Name: "`link`.md", Refused: restjobs.HandInLink}, note("empty.md", " \n"), note("0.md", "Same title")}
	for i := range 4 {
		files = append(files, note(fmt.Sprintf("%d.md", i+1), fmt.Sprintf("Same title\n\nText %d", i)))
	}
	files = append(files, ticket("long.md", "Long\n"+strings.Repeat("x", 1024)))
	for i := range 11 {
		files = append(files, ticket(fmt.Sprintf("%d.md", i), fmt.Sprintf("Ticket %d", i)))
	}
	answer := test.finished(claim, files...)
	if made := test.tickets(thread); len(made) != 10 {
		t.Errorf("%d tickets", len(made))
	}
	if len(test.notes.pages) != 4 || test.notes.pages["plan/pages/Same title 2.md"] != "# Same title\n\nText 0\n" {
		t.Errorf("notes: %q", test.notes.pages)
	}
	for _, line := range []string{"- `loose.md`: it is not a Markdown file in notes or tickets", "- `link .md`: it is a link", "- `empty.md`: it has no title", "- `4.md`: a run can make 5 notes", "- `long.md`: it is too long", "- `10.md`: a run can make 10 tickets"} {
		if !slices.Contains(strings.Split(answer, "\n"), line) {
			t.Errorf("the answer misses %q:\n%s", line, answer)
		}
	}

	refused := handInLimits([]restjobs.HandInFile{note("1", strings.Repeat("x", 256<<10)), note("2", strings.Repeat("x", 256<<10)), note("3", "x")}, 1024)
	if refused[0] != nil || refused[1] != nil || refused[2] == nil {
		t.Errorf("total size: %v", refused)
	}
}

func TestPostgresHandInRefusesABadRequest(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	many := make([]restjobs.HandInFile, restjobs.MaxHandInFiles+1)
	for i := range many {
		many[i] = note("n", "x")
	}
	for name, files := range map[string][]restjobs.HandInFile{
		"nothing": {}, "too many": many, "no kind": {{Name: "a", Text: "x"}}, "another kind": {{Kind: "goal", Name: "a", Text: "x"}},
		"another refusal": {{Name: "a", Refused: "@pi"}}, "no name": {{Kind: restjobs.HandInNote, Text: "x"}},
	} {
		if code, body := test.finish(claim, "succeeded", files...); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

// Notes that cannot be reached for a while hold the run back, and then it ends without them, which the person sees.
func TestPostgresHandInGivesUpInTheEnd(t *testing.T) {
	test := newHandInTest(t)
	claim, thread := test.run()
	test.notes.down = true
	if code, _ := test.finish(claim, "succeeded", handedIn()...); code != http.StatusServiceUnavailable {
		t.Fatalf("finish = %d", code)
	}
	patience := handInPatience
	handInPatience = time.Nanosecond
	t.Cleanup(func() { handInPatience = patience })
	answer := test.finished(claim, handedIn()...)
	if !strings.Contains(answer, "`decision.md`: Factory could not reach the project in time") || len(test.tickets(thread)) != 1 {
		t.Fatalf("answer: %s", answer)
	}
}

// Only both parts together make the permission: a Worker that asks, and a run and a store that can have it.
func TestPostgresHandInPermission(t *testing.T) {
	for name, extra := range map[string]string{"old Worker": `,"project_replies":true`, "reply without the project": `,"hand_in":true`} {
		t.Run(name, func(t *testing.T) {
			test := newHandInTest(t)
			// Without the project only a program that can answer from text alone may take the reply.
			test.h.keepWorkerLocked("http-worker", func(worker *workerIsolation) {
				worker.setups = map[string]harnessSetup{"pi": {adapter: "claude"}}
			})
			if _, _, body := func() (postgresHTTPWorkerClaim, string, string) {
				thread, _, err := test.store.CreateTicketAs("ticket", "admin", restjobs.Ticket{Repository: "widget", Task: "Export?"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := test.store.AddComment(t.Context(), restjobs.Comment{ThreadID: thread.Thread.ID, Key: "comment", Author: "admin", Body: "@pi yes", Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi", Name: "Product"}}}, Reply: &restjobs.ReplyPolicy{Repository: "widget", ReadyAgents: []string{"pi"}}}); err != nil {
					t.Fatal(err)
				}
				claim, body := test.claim(extra)
				return claim, thread.Thread.ID, body
			}(); strings.Contains(body, "hand_in") || strings.Contains(body, "hand-in") {
				t.Fatalf("claim: %s", body)
			}
		})
	}
	combine := restjobs.Snapshot{Request: restjobs.Request{Combine: &restjobs.Combine{}}}
	if mayHandIn(combine, true) || mayHandIn(restjobs.Snapshot{}, false) || !mayHandIn(restjobs.Snapshot{}, true) {
		t.Error("a combine or a run without a ticket may hand in, or a ticket's run may not")
	}
	// Only the PostgreSQL store takes results from Workers, so only it can remember a hand-in.
	for _, store := range []any{&restjobs.LocalManager{}, &restjobs.SQLiteStore{}} {
		if _, ok := store.(handInStore); ok {
			t.Errorf("%T takes a hand-in, and has no test here", store)
		}
	}
}

func TestReadHandIn(t *testing.T) {
	for _, test := range []struct{ text, head, title, body string }{
		{"Title\n\nText\n", "", "Title", "Text"},
		{"\uFEFF\n## Title \r\nText", "", "Title", "Text"},
		{"---\ntype: research\n---\n# Title\nText", "---\ntype: research\n---\n", "Title", "Text"},
		{"---\ntype: spec\npriority: high\n---\n# Title\nText", "", "Title", "Text"},
		{"#hashtag first\nText", "", "#hashtag first", "Text"},
		{"#\n", "", "", ""},
		{"", "", "", ""},
	} {
		if head, title, body := readHandIn(test.text); head != test.head || title != test.title || body != test.body {
			t.Errorf("%q = %q, %q, %q", test.text, head, title, body)
		}
	}
}

func TestHandInTasksFitLongAnswer(t *testing.T) {
	var results []string
	for range 15 {
		results = append(results, "+"+strings.Repeat("🌱", maxHandInTitle+maxHandInName))
	}
	for range 10 {
		results = append(results, "+Task: "+strings.Repeat("🌱", maxHandInName), "-"+strings.Repeat("🌱", maxHandInName))
	}
	evidence := restjobs.VerificationEvidence{Reply: "Done"}
	addHandIn(&evidence, results)
	if !restjobs.ValidTaskReply(evidence.Reply, evidence.ReplyTruncated) || !evidence.ReplyTruncated {
		t.Fatalf("reply of %d bytes", len(evidence.Reply))
	}
}

// Keep the list outside any block of code the answer left open.
func TestTheHandInListFitsTheAnswer(t *testing.T) {
	results := make([]string, 0, 60)
	for range 15 {
		results = append(results, "+["+strings.Repeat("\\[", maxHandInTitle)+"](#asset/A-1234567)")
	}
	for range 45 {
		results = append(results, "-`"+strings.Repeat("長", maxHandInName)+"`: the person who asked may not open this project any more")
	}
	evidence := restjobs.VerificationEvidence{Reply: "```\n" + strings.Repeat("長", 2700)}
	addHandIn(&evidence, results)
	if !restjobs.ValidTaskReply(evidence.Reply, evidence.ReplyTruncated) || !evidence.ReplyTruncated {
		t.Fatalf("reply of %d bytes", len(evidence.Reply))
	}
	if !strings.Contains(evidence.Reply, "\n```\n\nMade:\n- [") || strings.Count(evidence.Reply, "#asset/") != 15 || !strings.HasSuffix(evidence.Reply, "\n- 35 more") {
		t.Errorf("reply: %s", evidence.Reply)
	}
}
