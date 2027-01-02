package restapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// noteWork is a note in the database that people edit live while a Worker changes selected text in it.
type noteWork struct {
	*noteServer
	x    *delegationHarness
	w    *workFixture
	note restjobs.Note
}

func newNoteWork(t *testing.T, text string) *noteWork {
	s := newNoteServer(t)
	n := &noteWork{noteServer: s, note: s.welcome(text)}
	n.w = &workFixture{t: t, s: s.store, db: s.db, h: s.handler}
	n.w.people()
	n.x = n.server()
	return n
}

// server is one start of the server on the same database.
func (n *noteWork) server() *delegationHarness {
	x := n.editor()
	x.handler.manager = n.store
	x.handler.config.MaxTaskBytes = 1024
	x.handler.live.delegationPoll = time.Millisecond
	return &delegationHarness{liveHarness: x}
}

func (n *noteWork) ask(user, key string) livepage.Delegation {
	n.t.Helper()
	status, _, data := n.x.send(user, http.MethodPost, delegationsPath, key, selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Move it to Tuesday."))
	if status != http.StatusCreated {
		n.t.Fatalf("create: %d %s", status, data)
	}
	var d livepage.Delegation
	decodeStrict(n.t, data, &d)
	return d
}

// propose is the Worker's part: it takes the work, changes the notes and hands them in.
func (n *noteWork) propose(claim string, changes ...restjobs.ProposedNote) {
	n.t.Helper()
	n.w.claim(claim)
	n.w.call("notes", 200, nil)
	n.hand(changes...)
	n.finish(restjobs.StatusSucceeded)
}

func (n *noteWork) hand(changes ...restjobs.ProposedNote) {
	n.t.Helper()
	for _, change := range changes {
		n.w.call("note-result", 200, map[string]any{"change": change})
	}
	n.w.call("note-result", 200, map[string]any{"changes": len(changes), "files": 0})
}

func (n *noteWork) finish(status restjobs.Status) {
	n.t.Helper()
	evidence := restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}
	if status == restjobs.StatusFailed {
		evidence.Failure = restjobs.FailureStart
	}
	n.check(n.store.FinishRemoteAttempt(n.w.a, status, evidence))
}

func (n *noteWork) tuesday() restjobs.ProposedNote {
	return restjobs.ProposedNote{ID: n.note.ID, Operation: "edit", Text: []byte("# Plan\n\nWeekly sync is on Tuesday.\n")}
}

// dropped waits until nothing of the agent's work is left to review.
func (n *noteWork) dropped() {
	n.t.Helper()
	var left int
	for range 1000 {
		n.check(n.db.QueryRow(`SELECT count(*) FROM factory_note_snapshots`).Scan(&left))
		if left == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	n.t.Fatal("the agent's copy stayed")
}

func TestPostgresDelegationBecomesSuggestions(t *testing.T) {
	n := newNoteWork(t, syncPage)
	page := n.x.open("admin")
	created := n.ask("admin", "d1")
	if task := n.x.job(created.ID).Request.Task; !strings.Contains(task, "Path: pages/welcome.md") || strings.Contains(task, n.note.ID) {
		t.Fatalf("task %q", task)
	}
	n.w.claim("d1")
	n.w.call("notes", 200, nil)
	n.x.await(created.ID, livepage.DelegationWorking)
	// Someone types, and the note gets another name, while the agent works.
	n.x.mustStep("admin", page, 0, "typed", `[[0,"Note\n"],34]`)
	_, err := n.store.RenameNote(t.Context(), n.note.NoteRef, "pages/sync.md", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	n.check(err)
	n.hand(n.tuesday(), restjobs.ProposedNote{Operation: "create", Path: "pages/extra.md", Text: []byte("x")})
	n.finish(restjobs.StatusSucceeded)

	done := n.x.await(created.ID, livepage.DelegationDone)
	if done.Outcome == nil || done.Outcome.Message != "One change to review. Changes to other pages were left out." {
		t.Fatalf("outcome %+v", done.Outcome)
	}
	status, _, data := n.x.send("admin", http.MethodGet, strings.Replace(livePath, "welcome.md", "sync.md", 1), "", "")
	if status != http.StatusOK {
		t.Fatalf("open under the new name: %d %s", status, data)
	}
	var state livepage.Snapshot
	decodeStrict(t, data, &state)
	if len(state.Suggestions) != 1 || state.Suggestions[0].Deleted != "Monday" || state.Suggestions[0].Insert != "Tuesday" || state.Suggestions[0].From != 31 {
		t.Fatalf("suggestions %+v", state.Suggestions)
	}
	if state.Text != "Note\n"+syncPage {
		t.Fatalf("typed words were lost: %q", state.Text)
	}
	n.saved("pages/sync.md", "Note\n"+syncPage)
	n.dropped()
	if _, _, err := n.store.ReadNote(t.Context(), "plan", "pages/extra.md"); err == nil {
		t.Fatal("the agent made a note without a person")
	}
}

// The agent's base is older than any revision the session has: the change is placed on the text of now.
func TestPostgresDelegationAfterRestart(t *testing.T) {
	n := newNoteWork(t, syncPage)
	n.x.open("admin")
	created := n.ask("admin", "d1")
	n.w.claim("d1")
	n.w.call("notes", 200, nil)
	n.x.await(created.ID, livepage.DelegationWorking)
	n.x.server.Close()
	n.x.handler.live.delegations.mu.Lock()
	delete(n.x.handler.live.delegations.byID, created.ID)
	n.x.handler.live.delegations.mu.Unlock()
	_, err := n.db.Exec(`DELETE FROM factory_live_pages`)
	n.check(err)
	_, err = n.store.SaveNote(t.Context(), n.note.NoteRef, "Note\n"+syncPage, n.note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	n.check(err)
	n.hand(n.tuesday())
	n.finish(restjobs.StatusSucceeded)

	n.x = n.server()
	n.check(n.x.handler.restoreLiveDelegations())
	n.x.await(created.ID, livepage.DelegationDone)
	snapshot := n.x.open("admin")
	if len(snapshot.Suggestions) != 1 || snapshot.Suggestions[0].From != 31 || snapshot.Text != "Note\n"+syncPage {
		t.Fatalf("after restart %+v %q", snapshot.Suggestions, snapshot.Text)
	}
	n.dropped()
}

func TestPostgresDelegationEnds(t *testing.T) {
	for name, test := range map[string]struct {
		act    func(*noteWork, string)
		status string
	}{
		"cancelled": {func(n *noteWork, id string) {
			if status, _, data := n.x.send("admin", http.MethodPost, delegationsPath+"/"+id+"/cancel", "", ""); status != 200 {
				n.t.Fatalf("cancel %d %s", status, data)
			}
			n.w.call("note-result", 404, map[string]any{"changes": 0, "files": 0})
			n.finish(restjobs.StatusCanceled)
		}, livepage.DelegationCancelled},
		"failed": {func(n *noteWork, _ string) { n.finish(restjobs.StatusFailed) }, livepage.DelegationFailed},
		"removed note": {func(n *noteWork, _ string) {
			n.check(n.store.RemoveNote(n.t.Context(), n.note.NoteRef, n.note.Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou}))
			n.hand(n.tuesday())
			n.finish(restjobs.StatusSucceeded)
		}, livepage.DelegationFailed},
		"no change": {func(n *noteWork, _ string) {
			n.hand()
			n.finish(restjobs.StatusSucceeded)
		}, livepage.DelegationDone},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNoteWork(t, syncPage)
			n.x.open("admin")
			created := n.ask("admin", "d1")
			n.w.claim("d1")
			n.w.call("notes", 200, nil)
			test.act(n, created.ID)
			n.x.await(created.ID, test.status)
			n.dropped()
		})
	}
}

// Work without a ticket belongs to the person who started it, for as long as they may open the notebook.
func TestPostgresTicketlessNotesAreTheStartersAlone(t *testing.T) {
	n := newNoteWork(t, syncPage)
	ctx := t.Context()
	job, _, err := n.store.AdmitAs("mine", "alice", restjobs.Request{Repository: "plan", Task: "Move it."})
	n.check(err)
	n.propose("mine", n.tuesday())
	review := "/v1/folder/notebooks/plan/results/" + job.ID
	read := func(user, notebook string) (int, string) {
		status, _, data := n.x.send(user, http.MethodGet, strings.Replace(review, "plan", notebook, 1), "", "")
		return status, string(data)
	}
	if status, data := read("alice", "plan"); status != 200 || !strings.Contains(data, "Tuesday") {
		t.Fatalf("starter: %d %s", status, data)
	}
	notes, _, _, err := n.store.ReviewProposal(ctx, job.ID, "plan", "alice")
	n.check(err)
	if _, _, err := n.store.NoteProposal(ctx, job.ID, n.w.a.Generation); err == nil {
		t.Error("the copy is read without a person")
	}
	picks := []restjobs.NoteDecision{{ID: notes[0].DecisionID(), Seen: notes[0].Seen(), Pick: "keep"}}
	refused := func(name, user, notebook string) {
		t.Helper()
		status, data := read(user, notebook)
		if status != 404 || strings.Contains(data, "plan") || strings.Contains(data, "alice") || strings.Contains(data, "Tuesday") {
			t.Errorf("%s read: %d %s", name, status, data)
		}
		body, _ := json.Marshal(map[string]any{"decisions": picks})
		status, _, answer := n.x.send(user, http.MethodPost, strings.Replace(review, "plan", notebook, 1)+"/decide", "", string(body))
		if status != 404 || strings.Contains(string(answer), "alice") {
			t.Errorf("%s decide: %d %s", name, status, answer)
		}
		if _, _, _, err := n.store.ReviewProposal(ctx, job.ID, notebook, user); err == nil {
			t.Errorf("%s: the store answered", name)
		}
		if _, err := n.store.ReviewPicture(ctx, job.ID, notebook, user, "a.png", false); err == nil {
			t.Errorf("%s: the store gave a picture", name)
		}
	}
	refused("another person", "admin", "plan")
	refused("wrong notebook", "alice", "garden")
	refused("nobody", "", "plan")
	if ids, err := n.store.WaitingNotes(ctx, "plan"); err != nil || len(ids) != 0 {
		t.Fatalf("the notebook lists private work: %v %v", ids, err)
	}
	limited, err := n.store.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"plan"}, ChangedBy: "admin"})
	n.check(err)
	refused("access taken away", "alice", "plan")
	_, err = n.store.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"alice"}, Revision: limited.Revision, KnownAliases: []string{"plan"}, ChangedBy: "admin"})
	n.check(err)
	if _, _, err := n.store.DecideProposal(ctx, "plan", "alice", restjobs.NoteChange{Actor: projectsfolder.ActorFactory, RunID: job.ID}, picks); err != nil {
		t.Fatalf("the starter cannot decide: %v", err)
	}
	n.saved(welcomePath, "# Plan\n\nWeekly sync is on Tuesday.\n")
}

func TestPostgresDelegationAccessTakenAwayHalfway(t *testing.T) {
	for _, when := range []string{"while working", "after the work"} {
		t.Run(when, func(t *testing.T) {
			n := newNoteWork(t, syncPage)
			n.x.open("alice")
			created := n.ask("alice", "d1")
			n.w.claim("d1")
			n.w.call("notes", 200, nil)
			limit := func() {
				_, err := n.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"plan"}, ChangedBy: "admin"})
				n.check(err)
			}
			if when == "while working" {
				limit()
				for _, action := range []string{"notes", "note-result"} {
					extra := map[string]any{}
					if action == "note-result" {
						extra = map[string]any{"changes": 0, "files": 0}
					}
					if answer := string(n.w.call(action, 404, extra)); strings.Contains(answer, "plan") || strings.Contains(answer, "alice") {
						t.Fatalf("a refusal names them: %s", answer)
					}
				}
				n.finish(restjobs.StatusFailed)
			} else {
				n.hand(n.tuesday())
				limit()
				n.finish(restjobs.StatusSucceeded)
			}
			n.x.await(created.ID, livepage.DelegationFailed)
			if snapshot := n.x.open("admin"); len(snapshot.Suggestions) != 0 || snapshot.Text != syncPage {
				t.Fatalf("changes came in: %+v", snapshot.Suggestions)
			}
			if status, _, data := n.x.send("alice", http.MethodGet, delegationsPath+"/"+created.ID, "", ""); status != 404 || strings.Contains(string(data), "plan") {
				t.Fatalf("still shown: %d %s", status, data)
			}
			n.dropped()
		})
	}
}

func TestPostgresDelegationReadOnlyPerson(t *testing.T) {
	n := newNoteWork(t, syncPage)
	n.x.open("admin")
	created := n.ask("alice", "d1")
	n.x.handler.live.canEdit = func(person string) bool { return person != "alice" }
	status, _, data := n.x.send("alice", http.MethodPost, delegationsPath, "d2", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "x"))
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	n.propose("d1", n.tuesday())
	n.x.await(created.ID, livepage.DelegationFailed)
	if snapshot := n.x.open("admin"); len(snapshot.Suggestions) != 0 {
		t.Fatalf("changes of a person who may only read: %+v", snapshot.Suggestions)
	}
	n.dropped()
}

// A Worker from before notes in the database must not take work on selected text.
func TestPostgresOlderWorkerLeavesDelegation(t *testing.T) {
	n := newNoteWork(t, syncPage)
	n.x.open("admin")
	created := n.ask("admin", "d1")
	for i, body := range []string{
		`{"claim_id":"old%d","worker_id":"old","boot_id":"old","repositories":["widget","plan"],"execution_ready":true}`,
		`{"claim_id":"old%d","worker_id":"old","boot_id":"old","repositories":["widget","plan"],"thread_sessions":true,"execution_ready":true}`,
	} {
		if r := remoteRequest(n.handler, "/v1/worker/claims", fmt.Sprintf(body, i), remoteTestSecret); strings.Contains(r.Body.String(), n.x.job(created.ID).ID) {
			t.Fatalf("an older Worker got the work: %d %s", r.Code, r.Body)
		}
	}
	if job := n.x.job(created.ID); job.Status != restjobs.StatusQueued {
		t.Fatalf("status %s", job.Status)
	}
	n.propose("new", n.tuesday())
	n.x.await(created.ID, livepage.DelegationDone)
}

type proposals struct {
	proposalReader
	restjobs.NoteStore
	err error
}

func (p proposals) ReviewProposal(context.Context, string, string, string) ([]restjobs.ReviewNote, []restjobs.NoteFile, *restjobs.NoteReceipt, error) {
	return nil, nil, nil, p.err
}

func TestDatabaseResultWaitsForTheDatabase(t *testing.T) {
	h := &Handler{live: newLivePages(&manualLiveClock{}), notes: proposals{err: context.DeadlineExceeded}}
	if _, err := (databaseResults{h: h}).ResultPage(t.Context(), "plan", "job", "notes/a"); err != errLocationUnknown {
		t.Fatalf("an outage gave %v", err)
	}
}

func TestResultNote(t *testing.T) {
	text := func(s string) *string { return &s }
	original := &restjobs.NoteContent{ID: "a", Path: "pages/a.md", Text: "old"}
	removed := restjobs.ReviewNote{ID: "a", Operation: "remove", Original: original}
	for name, test := range map[string]struct {
		notes []restjobs.ReviewNote
		files bool
		want  projectsfolder.ResultPageText
	}{
		"nothing":                      {nil, false, projectsfolder.ResultPageText{}},
		"text":                         {[]restjobs.ReviewNote{{ID: "a", Operation: "edit", Original: original, Proposed: text("new")}}, false, projectsfolder.ResultPageText{Base: "old", After: "new", Changed: true}},
		"removal":                      {[]restjobs.ReviewNote{{ID: "a", Operation: "remove", Original: original}}, false, projectsfolder.ResultPageText{Base: "old", Changed: true}},
		"a new file in its place":      {[]restjobs.ReviewNote{removed, {Operation: "create", Path: "pages/a.md", Proposed: text("new")}}, false, projectsfolder.ResultPageText{Base: "old", After: "new", Changed: true}},
		"the same words in a new file": {[]restjobs.ReviewNote{{Operation: "create", Path: "pages/a.md", Proposed: text("old")}, removed}, false, projectsfolder.ResultPageText{Base: "old", After: "old"}},
		"removal beside a new note":    {[]restjobs.ReviewNote{removed, {Operation: "create", Path: "pages/b.md", Proposed: text("new")}}, false, projectsfolder.ResultPageText{Base: "old", Changed: true, OtherPages: true}},
		"only a name":                  {[]restjobs.ReviewNote{{ID: "a", Operation: "rename", Original: original, Proposed: text("old")}}, false, projectsfolder.ResultPageText{Base: "old", After: "old", OtherPages: true}},
		"another note":                 {[]restjobs.ReviewNote{{ID: "b", Operation: "edit", Original: original, Proposed: text("new")}}, false, projectsfolder.ResultPageText{OtherPages: true}},
		"a picture":                    {nil, true, projectsfolder.ResultPageText{OtherPages: true}},
	} {
		if got := resultNote(test.notes, test.files, "a"); got != test.want {
			t.Errorf("%s: %+v, want %+v", name, got, test.want)
		}
	}
}

// The screen calls typed words saved as soon as the server has them, so the agent's copy must hold them too.
func TestPostgresAgentGetsTheWordsOfAnOpenNote(t *testing.T) {
	t.Run("", func(t *testing.T) { agentGetsTypedWords(t, false) })
	t.Run("after a restart", func(t *testing.T) { agentGetsTypedWords(t, true) })
}

func agentGetsTypedWords(t *testing.T, restart bool) {
	n := newNoteWork(t, syncPage)
	n.w.h.live = n.x.handler.live // The Worker and the browser reach the same server.
	page := n.x.open("alice")
	if !restart {
		n.x.streamFor("alice", page) // An open stream would keep the old server from closing.
	}
	n.ask("admin", "d1") // Asking saves the page; what follows is typed before a Worker takes the work.
	length := len(syncPage)
	n.x.mustStep("alice", page, 0, "first", fmt.Sprintf(`[%d,[0,"Typed just now."]]`, length))
	n.saved(welcomePath, syncPage)
	if restart {
		n.restart() // Nobody has opened the page again.
		n.w.h.live = n.x.handler.live
	}
	n.w.claim("d1")
	if got := n.w.call("notes", 200, nil); !strings.Contains(string(got), base64.StdEncoding.EncodeToString([]byte(syncPage+"Typed just now."))) {
		t.Fatalf("the agent's copy misses the typed words: %s", got)
	}
}
