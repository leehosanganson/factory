package restapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	leakText     = "# " + leakMarker + "\n\nSee [" + leakMarker + "](" + leakMarker + ".md) and paint.\n"
	leakLivePage = "/v1/folder/notebooks/" + limitedNotebook + "/pages/" + leakMarker + ".md/live"
)

// passageWork asks an agent to work on the title of a page.
func passageWork(page, parent string) string {
	return fmt.Sprintf(`{"page":%q,"target":{"kind":"section","heading_path":[%q]},"agent":"automatic","instruction":"%s","result":"suggestions","parent_id":%q}`, page, leakMarker, leakMarker, parent)
}

func (w *leakWorld) writeNote(notebook, file, text string) restjobs.Note {
	w.t.Helper()
	note, err := w.handler.notes.CreateNote(w.t.Context(), notebook, "pages/"+file, text, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	w.check(err)
	return note
}

func (w *leakWorld) addPicture(notebook, name string, data []byte) {
	w.t.Helper()
	if w.handler.config.FileStore == nil {
		w.handler.config.FileStore = filestore.NewFolder(w.t.TempDir())
	}
	sum := sha256.Sum256(data)
	file := restjobs.NoteFile{Key: filestore.NewKey(), Notebook: notebook, Kind: "picture", Name: name, MediaType: "image/png", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	w.check(w.handler.notes.BeginNoteFile(w.t.Context(), file))
	w.check(w.handler.config.FileStore.Put(w.t.Context(), file.Key, bytes.NewReader(data), file.Size, file.SHA256))
	w.check(w.handler.notes.PublishNoteFile(w.t.Context(), file.Key))
}

// noteRun asks for work in a notebook.
func (w *leakWorld) noteRun(person, notebook, text string) (thread, job string) {
	w.t.Helper()
	store, ok := w.store.leakDatabase.(*restjobs.PostgresStore)
	if !ok {
		return w.run(person, notebook, text)
	}
	created, _, err := store.AdmitSessionThreadAs(w.key(), person, restjobs.Request{Repository: notebook, Task: text})
	w.check(err)
	return created.Thread.ID, created.Jobs[0].ID
}

// claimNote takes the one queued run, which is of the notebook.
func (w *leakWorld) claimNote(notebook string) (claim restjobs.AttemptClaim) {
	w.t.Helper()
	var err error
	if store, ok := w.store.leakDatabase.(*restjobs.PostgresStore); ok {
		claim, err = store.ClaimRemoteAttemptWithFolders(w.t.Context(), w.key(), "worker-one", "boot-one", []string{notebook}, restjobs.FolderEligibility{WorkingNotes: true, Sandboxed: true}, true, []string{"codex", "claude"}, []restjobs.HarnessSelection{{}, {Agent: "codex"}, {Agent: "claude"}})
	} else {
		claim, err = w.store.ClaimNextAttempt()
	}
	w.check(err)
	return claim
}

// handInNote has the run propose another text for the page.
func (w *leakWorld) handInNote(claim restjobs.AttemptClaim, page restjobs.Note, text string) {
	w.t.Helper()
	store, ok := w.store.leakDatabase.(*restjobs.PostgresStore)
	if !ok {
		w.handler.notes.(*memoryNotes).waitForReview(page.Notebook, claim.Job.ID)
		return
	}
	_, _, more, err := store.WorkingCopy(w.t.Context(), claim.Attempt, "")
	w.check(err)
	if more {
		w.t.Fatal("the run got only some of the notes")
	}
	changes, files := 1, 0
	w.check(store.SubmitNotes(w.t.Context(), claim.Attempt, restjobs.NoteResult{Change: &restjobs.ProposedNote{ID: page.ID, Operation: "edit", Text: []byte(text)}}))
	w.check(store.SubmitNotes(w.t.Context(), claim.Attempt, restjobs.NoteResult{Changes: &changes, Files: &files}))
}

// addLimitedNotebook has bob work in the limited notebook while everyone may still open it: he has its page open, typed,
// wrote comments, holds a hand-off that waits for his review, and asked an agent to work on a passage twice. The first
// time it suggested a change; the second it is still working. No other run may be queued.
func (w *leakWorld) addLimitedNotebook() {
	w.t.Helper()
	bob, alice := leakCaller{"bob", true}, leakCaller{"alice", true}
	note := w.writeNote(limitedNotebook, leakMarker+".md", leakText)
	w.writeNote(openNotebook, "open.md", "# Open\n\nOpen paint")
	w.addPicture(limitedNotebook, leakMarker+".png", []byte(pngHead+leakMarker))
	suggested := strings.Replace(leakText, "See", leakMarker+" suggests", 1)
	if _, ok := w.handler.notes.(*memoryNotes); ok {
		results := &fakeResults{}
		results.set(leakText, suggested)
		w.handler.results = results
	}
	clock := &manualLiveClock{now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	w.handler.live.clock, w.handler.live.delegationPoll, w.handler.live.access.reuse = clock, time.Millisecond, 0

	thread, job := w.noteRun("bob", limitedNotebook, leakMarker)
	claim := w.claimNote(limitedNotebook)
	w.handInNote(claim, note, leakText+leakMarker+" result\n")
	w.end(claim, restjobs.StatusSucceeded, leakMarker)
	target := leakTarget{name: "what bob did in the notebook", thread: thread, job: job}

	open := func(caller leakCaller, path string) (page livepage.Snapshot) {
		decodeStrict(w.t, w.must(caller, "GET", path, "").Body.Bytes(), &page)
		return page
	}
	open(alice, "/v1/folder/notebooks/"+openNotebook+"/pages/open.md/live")
	page := open(bob, leakLivePage)
	target.client, target.epoch = page.You.ClientID, page.Epoch
	key := w.key()
	step := fmt.Sprintf(`{"epoch":%q,"base_rev":0,"client_id":%q,"step_id":%q,"changes":[%d,[0,%q]]}`, page.Epoch, page.You.ClientID, key, len(leakText), leakMarker+" typed\n")
	if response := w.askWith(bob, "POST", leakLivePage+"/steps", step, key, 1); response.Code != http.StatusOK {
		w.t.Fatalf("bob's step = %d %s", response.Code, response.Body)
	}
	var comment livepage.PageComment
	decodeStrict(w.t, w.must(bob, "POST", leakLivePage+"/comments", commentBody(page.Epoch, 1, 0, 5, leakMarker)).Body.Bytes(), &comment)
	decodeStrict(w.t, w.must(bob, "POST", leakLivePage+"/comments/"+comment.ID+"/replies", `{"body":"`+leakMarker+`"}`).Body.Bytes(), &comment)
	target.comment, target.commentReply = comment.ID, comment.Messages[1].ID

	work := func() (work livepage.Delegation, claim restjobs.AttemptClaim) {
		response := w.must(bob, "POST", "/v1/folder/notebooks/"+limitedNotebook+"/delegations", passageWork(leakMarker+".md", ""))
		decodeStrict(w.t, response.Body.Bytes(), &work)
		return work, w.claimNote(limitedNotebook)
	}
	first, claim := work()
	w.handInNote(claim, note, suggested)
	w.check(w.store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded))
	for deadline := time.Now().Add(5 * time.Second); target.suggestion == ""; time.Sleep(time.Millisecond) {
		decodeStrict(w.t, w.must(bob, "GET", "/v1/folder/notebooks/"+limitedNotebook+"/delegations/"+first.ID, "").Body.Bytes(), &first)
		if first.Outcome != nil && len(first.Outcome.SuggestionIDs) > 0 {
			target.suggestion = first.Outcome.SuggestionIDs[0]
		} else if time.Now().After(deadline) {
			w.t.Fatalf("the agent suggested nothing: %+v", first)
		}
	}
	second, _ := work()
	// The claim shows on the work a moment later; every read after this must see it the same.
	for deadline := time.Now().Add(5 * time.Second); second.Status != "working"; time.Sleep(time.Millisecond) {
		decodeStrict(w.t, w.must(bob, "GET", "/v1/folder/notebooks/"+limitedNotebook+"/delegations/"+second.ID, "").Body.Bytes(), &second)
		if time.Now().After(deadline) {
			w.t.Fatalf("the agent's work did not start: %+v", second)
		}
	}
	target.work = first.ID
	underWay := target
	underWay.name, underWay.work = "the agent's work under way", second.ID
	w.notes = []leakTarget{target, underWay}
}

// storedNotes is everything about the notebooks that a refused call could have changed.
func (w *leakWorld) storedNotes() []any {
	homes, err := w.handler.notes.NotebookHomes(w.t.Context())
	w.check(err)
	all := []any{homes}
	for _, notebook := range []string{limitedNotebook, openNotebook} {
		waiting, err := w.handler.notes.WaitingNotes(w.t.Context(), notebook)
		w.check(err)
		notes, err := w.handler.notes.ListNotes(w.t.Context(), notebook)
		w.check(err)
		files, err := w.handler.notes.ReadyNoteFiles(w.t.Context(), notebook)
		w.check(err)
		all = append(all, waiting, notes, files)
		for _, note := range notes {
			versions, _, err := w.handler.notes.NoteHistory(w.t.Context(), note.NoteRef)
			w.check(err)
			all = append(all, versions)
		}
	}
	live := w.handler.live
	live.mu.Lock()
	defer live.mu.Unlock()
	for key, page := range live.sessions {
		if strings.HasPrefix(key, limitedNotebook+"/") {
			comments, err := w.store.ListLivePageComments(page.notebook, page.page)
			w.check(err)
			all = append(all, page.session.State(), page.session.Participants(), page.session.HasOpenSuggestions(), comments)
		}
	}
	work, err := w.store.ListLiveDelegations()
	w.check(err)
	return append(all, len(live.sessions), work)
}

func (w *leakWorld) notebooks(caller leakCaller, path string) string {
	w.t.Helper()
	return w.must(caller, "GET", "/v1/folder/notebooks"+path, "").Body.String()
}

func TestListsOfLimitedNotebooks(t *testing.T)         { testListsOfLimitedNotebooks(t) }
func TestPostgresListsOfLimitedNotebooks(t *testing.T) { testListsOfLimitedNotebooks(t) }
func testListsOfLimitedNotebooks(t *testing.T) {
	w := newLeakWorld(t)
	w.addLimitedNotebook()
	bob, dana, alice, admin := leakCaller{"bob", true}, leakCaller{"dana", true}, leakCaller{"alice", true}, leakCaller{"admin", true}
	for _, caller := range []leakCaller{bob, dana, alice, admin} {
		if body := w.notebooks(caller, ""); !strings.Contains(body, limitedNotebook) || !strings.Contains(body, openNotebook) {
			t.Errorf("%s: notebooks before = %s", caller, body)
		}
	}
	const nothing = `{"hand_offs":[],"more":false,"counts":{"total":0,"running":0,"ready_to_review":0,"finished":0,"failed":0,"partial":false}}`
	work := w.notebooks(bob, "/working")
	if !strings.Contains(work, w.notes[0].job) || !strings.Contains(work, leakMarker) {
		t.Fatalf("bob's work before = %s", work)
	}
	w.limit("alice", "bob")
	if body := w.notebooks(bob, "/working"); body != work {
		t.Errorf("a member's work = %s, want %s", body, work)
	}
	w.limit("alice")
	for _, caller := range []leakCaller{bob, dana} {
		if body := strings.TrimSpace(w.notebooks(caller, "")); body != `{"notebooks":[{"name":"open-notes","title":"Open notes"}]}` {
			t.Errorf("%s: notebooks = %s", caller, body)
		}
		if body := strings.TrimSpace(w.notebooks(caller, "/working")); body != nothing {
			t.Errorf("%s: work = %s", caller, body)
		}
	}
	for _, caller := range []leakCaller{alice, admin} {
		if body := w.notebooks(caller, ""); !strings.Contains(body, limitedNotebook) || !strings.Contains(body, openNotebook) {
			t.Errorf("%s: notebooks = %s", caller, body)
		}
	}
}

func TestSearchOfLimitedNotebooks(t *testing.T)         { testSearchOfLimitedNotebooks(t) }
func TestPostgresSearchOfLimitedNotebooks(t *testing.T) { testSearchOfLimitedNotebooks(t) }
func testSearchOfLimitedNotebooks(t *testing.T) {
	w := newLeakWorld(t)
	w.addLimitedNotebook()
	bob, dana, alice, admin := leakCaller{"bob", true}, leakCaller{"dana", true}, leakCaller{"alice", true}, leakCaller{"admin", true}
	search := func(caller leakCaller) string { return w.notebooks(caller, "/search?q=paint") }
	all := search(admin)
	if !strings.Contains(all, leakMarker) || !strings.Contains(all, "Open paint") {
		t.Fatalf("the search finds %s, so this test shows nothing", all)
	}
	everything := func(callers ...leakCaller) {
		t.Helper()
		for _, caller := range callers {
			if body := search(caller); body != all {
				t.Errorf("%s finds %s, want everything", caller, body)
			}
		}
	}
	everything(bob, dana, alice)
	w.limit("alice")
	for _, caller := range []leakCaller{bob, dana} {
		if body := search(caller); strings.Contains(body, leakMarker) || !strings.Contains(body, "Open paint") || !strings.Contains(body, `"truncated":false`) {
			t.Errorf("%s finds %s, want the open page and no word of another", caller, body)
		}
	}
	everything(alice, admin)
}

// Members work together in a limited notebook as everyone does in an open one. The admin needs no invitation.
func TestMembersAndAdminUseLimitedNotebooks(t *testing.T) { testMembersAndAdminUseLimitedNotebooks(t) }
func TestPostgresMembersAndAdminUseLimitedNotebooks(t *testing.T) {
	testMembersAndAdminUseLimitedNotebooks(t)
}
func testMembersAndAdminUseLimitedNotebooks(t *testing.T) {
	w := newLeakWorld(t)
	w.addLimitedNotebook()
	notes := "/v1/folder/notebooks/" + limitedNotebook
	reads := []string{
		"/pages", "/pages/" + leakMarker + ".md", "/pages/" + leakMarker + ".md/links", "/pages/" + leakMarker + ".md/history", "/sources", "/pictures/" + leakMarker + ".png",
		"/delegations/" + w.notes[0].work, "/delegations/" + w.notes[1].work,
	}
	callers := []leakCaller{{"alice", true}, {"bob", true}, {"admin", true}}
	before := map[string]string{}
	for _, caller := range callers {
		for _, path := range reads {
			before[caller.id+path] = w.must(caller, "GET", notes+path, "").Body.String()
		}
	}
	dana, picture := leakCaller{"dana", true}, notes+"/pictures/"+leakMarker+".png"
	if body := w.must(dana, "GET", picture, "").Body.String(); body != before["bob/pictures/"+leakMarker+".png"] || !strings.Contains(body, leakMarker) {
		t.Errorf("dana's picture before = %q", body)
	}
	w.limit("alice", "bob")
	missing := w.ask(dana, "GET", "/v1/folder/notebooks/"+unknownProject+"/pictures/"+leakMarker+".png", "")
	if response := w.ask(dana, "GET", picture, ""); response.Code != http.StatusNotFound || response.Body.String() != missing.Body.String() {
		t.Errorf("dana's picture after = %d %q", response.Code, response.Body)
	}
	for _, caller := range callers {
		for _, path := range reads {
			if body := w.must(caller, "GET", notes+path, "").Body.String(); body != before[caller.id+path] {
				t.Errorf("%s: %s = %s, want %s", caller, path, body, before[caller.id+path])
			}
		}
		var page livepage.Snapshot
		decodeStrict(t, w.must(caller, "GET", leakLivePage, "").Body.Bytes(), &page)
		if page.Text != leakText+leakMarker+" typed\n" || len(page.Comments) != 1 || len(page.Suggestions) != 1 {
			t.Errorf("%s: the open page = %+v", caller, page)
		}
	}
	alice, bob, admin := callers[0], callers[1], callers[2]
	result := notes + "/results/" + w.notes[0].job
	var review struct {
		Pages []struct {
			testPick
			Choice bool
		}
	}
	w.check(json.Unmarshal(w.must(bob, "GET", result, "").Body.Bytes(), &review))
	w.must(admin, "GET", result, "")
	reviewed := result + "/pictures/after/" + leakMarker + ".png"
	if body := w.must(bob, "GET", reviewed, "").Body.String(); !strings.Contains(body, leakMarker) {
		t.Fatalf("bob's review picture = %q", body)
	}
	assertError(t, w.ask(alice, "GET", reviewed, ""), http.StatusNotFound, "not_found")
	none := []testPick{}
	for _, page := range review.Pages {
		page.Pick = "drop"
		if page.Choice {
			page.Pick = "mine"
		}
		none = append(none, page.testPick)
	}
	picks, err := json.Marshal(map[string]any{"decisions": none})
	w.check(err)
	w.must(bob, "POST", result+"/decide", string(picks))
	// The review stays with the person who asked for the work, also among members.
	assertError(t, w.ask(alice, "GET", result, ""), http.StatusNotFound, "not_found")
	assertError(t, w.ask(alice, "GET", reviewed, ""), http.StatusNotFound, "not_found")
	// Members may stop each other's work on a passage.
	w.must(alice, "POST", notes+"/delegations/"+w.notes[1].work+"/cancel", "")
}
