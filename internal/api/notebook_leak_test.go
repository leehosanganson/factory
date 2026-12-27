package restapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// leakWorker answers every notebook call as a Worker would, with the marker in what the limited notebook holds.
type leakWorker struct {
	// old is a Worker that knows nothing of the names a search is asked to look in.
	old bool

	mu    sync.Mutex
	calls []notebookOpDeliver
	// waiting are the short IDs of the results that wait for a review.
	waiting []string
	// pages are the texts on disk, by notebook.
	pages map[string]string
}

// leakPages is a search result per notebook, newest first. The limited notebook alone fills the Worker's limit.
var leakPages = projectsfolder.PageSearch{Truncated: true, Results: []projectsfolder.SearchResult{
	{Notebook: limitedNotebook, NotebookTitle: leakMarker, PageMatch: projectsfolder.PageMatch{File: leakMarker + ".md", Title: leakMarker, Snippet: leakMarker + " paint"}},
	{Notebook: openNotebook, NotebookTitle: "Open notes", PageMatch: projectsfolder.PageMatch{File: "open.md", Title: "Open", Snippet: "Open paint"}},
	{Notebook: limitedNotebook, NotebookTitle: leakMarker, PageMatch: projectsfolder.PageMatch{File: "a.md", Title: leakMarker, Snippet: leakMarker + " paint"}},
}}

func (f *leakWorker) answer(op notebookOpDeliver) (any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op)
	var args struct {
		Content   string
		Notebooks *[]string
	}
	_ = json.Unmarshal(op.Args, &args)
	switch op.Kind {
	case "read_page", "save_page":
		if op.Kind == "save_page" {
			f.pages[op.Notebook] = args.Content
		}
		text := f.pages[op.Notebook]
		return map[string]any{"page": map[string]string{"title": text, "hash": textHash(text)}, "content": text}, true
	case "read_picture":
		var piece struct {
			File          string
			Offset, Limit int
		}
		_ = json.Unmarshal(op.Args, &piece)
		picture := []byte(pngHead + op.Notebook + piece.File)
		sum := sha256.Sum256(picture)
		return map[string]any{"size": len(picture), "hash": hex.EncodeToString(sum[:]), "data": picture[min(piece.Offset, len(picture)):min(piece.Offset+piece.Limit, len(picture))]}, true
	case "working":
		return map[string]any{"short_ids": f.waiting}, true
	case "search_pages":
		if f.old {
			return projectsfolder.PageSearch{Results: leakPages.Results}, true
		}
		if args.Notebooks == nil {
			return leakPages, true
		}
		found := projectsfolder.PageSearch{Limited: true, Results: []projectsfolder.SearchResult{}}
		for _, page := range leakPages.Results {
			if slices.Contains(*args.Notebooks, page.Notebook) {
				found.Results = append(found.Results, page)
				found.Truncated = found.Truncated || page.Notebook == limitedNotebook
			}
		}
		return found, true
	default:
		return map[string]string{"kind": op.Kind, "notebook": op.Notebook}, true
	}
}

// asked are the calls that reached the Worker for a notebook, by kind.
func (f *leakWorker) asked(notebook string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	kinds := []string{}
	for _, call := range f.calls {
		if call.Notebook == notebook {
			kinds = append(kinds, call.Kind+" "+string(call.Args))
		}
	}
	return kinds
}

const (
	leakText     = "# " + leakMarker + "\n\nSee [" + leakMarker + "](" + leakMarker + ".md).\n"
	leakLivePage = "/v1/folder/notebooks/" + limitedNotebook + "/pages/" + leakMarker + ".md/live"
)

// passageWork asks an agent to work on the title of a page.
func passageWork(page, parent string) string {
	return fmt.Sprintf(`{"page":%q,"target":{"kind":"section","heading_path":[%q]},"agent":"automatic","instruction":"%s","result":"suggestions","parent_id":%q}`, page, leakMarker, leakMarker, parent)
}

// addLimitedNotebook has bob work in the limited notebook while everyone may still open it: he has its page open, typed,
// wrote comments, holds a hand-off that waits for his review, and asked an agent to work on a passage twice. The first
// time it suggested a change; the second it is still working. No other run may be queued.
func (w *leakWorld) addLimitedNotebook() {
	w.t.Helper()
	bob, alice := leakCaller{"bob", true}, leakCaller{"alice", true}
	w.worker = &leakWorker{pages: map[string]string{limitedNotebook: leakText, openNotebook: "# Open\n"}}
	w.t.Cleanup(serveNotebookWorker(w.handler, w.worker.answer))
	results := &fakeResults{}
	w.handler.results = results
	clock := &manualLiveClock{now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	w.handler.live.clock, w.handler.live.delegationPoll, w.handler.live.access.reuse = clock, time.Millisecond, 0

	thread, job := w.run("bob", limitedNotebook, leakMarker)
	w.finish(restjobs.StatusSucceeded, leakMarker)
	w.worker.waiting = []string{job[:8]}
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

	work := func() (work livepage.Delegation, attempt restjobs.AttemptHandle) {
		response := w.must(bob, "POST", "/v1/folder/notebooks/"+limitedNotebook+"/delegations", passageWork(leakMarker+".md", ""))
		decodeStrict(w.t, response.Body.Bytes(), &work)
		claim, err := w.store.ClaimNextAttempt()
		w.check(err)
		return work, claim.Attempt
	}
	first, attempt := work()
	results.set(leakText, strings.Replace(leakText, "See", leakMarker+" suggests", 1))
	w.check(w.store.FinishAttempt(attempt, restjobs.StatusSucceeded))
	for deadline := time.Now().Add(5 * time.Second); target.suggestion == ""; time.Sleep(time.Millisecond) {
		decodeStrict(w.t, w.must(bob, "GET", "/v1/folder/notebooks/"+limitedNotebook+"/delegations/"+first.ID, "").Body.Bytes(), &first)
		if first.Outcome != nil && len(first.Outcome.SuggestionIDs) > 0 {
			target.suggestion = first.Outcome.SuggestionIDs[0]
		} else if time.Now().After(deadline) {
			w.t.Fatalf("the agent suggested nothing: %+v", first)
		}
	}
	second, _ := work()
	target.work = first.ID
	underWay := target
	underWay.name, underWay.work = "the agent's work under way", second.ID
	w.notes = []leakTarget{target, underWay}
}

// storedNotes is everything about the notebooks that a refused call could have changed.
func (w *leakWorld) storedNotes() []any {
	if w.worker == nil {
		return nil
	}
	all := []any{w.worker.asked(limitedNotebook), w.worker.asked(openNotebook), w.worker.asked(unknownProject), w.worker.asked("")}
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

func TestListsOfLimitedNotebooks(t *testing.T) {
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

func TestSearchOfLimitedNotebooks(t *testing.T) {
	w := newLeakWorld(t)
	w.addLimitedNotebook()
	all, err := json.Marshal(leakPages)
	w.check(err)
	search := func(caller leakCaller) (body, args string) {
		body = withoutAssetIDs(t, w.notebooks(caller, "/search?q=paint"))
		calls := w.worker.asked("")
		return body, calls[len(calls)-1]
	}
	bob, dana, alice, admin := leakCaller{"bob", true}, leakCaller{"dana", true}, leakCaller{"alice", true}, leakCaller{"admin", true}
	sameAsToday := func(callers ...leakCaller) {
		t.Helper()
		for _, caller := range callers {
			if body, args := search(caller); body != withoutAssetIDs(t, string(all)) || args != `search_pages {"q":"paint"}` {
				t.Errorf("%s: %s = %s, want everything", caller, args, body)
			}
		}
	}
	sameAsToday(bob, dana, alice, admin)
	w.limit("alice")
	const open = `{"results":[{"file":"open.md","title":"Open","snippet":"Open paint","notebook":"open-notes","notebook_title":"Open notes"}],"truncated":`
	for _, caller := range []leakCaller{bob, dana} {
		if body, args := search(caller); body != withoutAssetIDs(t, open+"false}") || args != `search_pages {"notebooks":["open-notes","widget"],"q":"paint"}` {
			t.Errorf("%s: %s = %s", caller, args, body)
		}
	}
	if body, _ := search(alice); body != withoutAssetIDs(t, string(all)) {
		t.Errorf("a member finds %s, want everything", body)
	}
	sameAsToday(admin)
	// An old Worker searches everything. What it left out may be of any notebook, so its answer reads as cut to everyone
	// but the admin. This one left out nothing.
	w.worker.old = true
	for _, caller := range []leakCaller{bob, dana} {
		if body, _ := search(caller); body != withoutAssetIDs(t, open+"true}") {
			t.Errorf("%s: with an old Worker = %s", caller, body)
		}
	}
	if body, _ := search(alice); body != withoutAssetIDs(t, string(all)) {
		t.Errorf("a member finds %s with an old Worker, want every page, cut", body)
	}
	all, err = json.Marshal(projectsfolder.PageSearch{Results: leakPages.Results})
	w.check(err)
	sameAsToday(admin)
}

// Members work together in a limited notebook as everyone does in an open one. The admin needs no invitation.
func TestMembersAndAdminUseLimitedNotebooks(t *testing.T) {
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
	// The picture is still in memory, and dana lost her access.
	asked := len(w.worker.asked(limitedNotebook))
	missing := w.ask(dana, "GET", "/v1/folder/notebooks/"+unknownProject+"/pictures/"+leakMarker+".png", "")
	if response := w.ask(dana, "GET", picture, ""); response.Code != http.StatusNotFound || response.Body.String() != missing.Body.String() || len(w.worker.asked(limitedNotebook)) != asked {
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
	w.must(bob, "GET", result, "")
	w.must(admin, "GET", result, "")
	w.must(bob, "POST", result+"/discard", "")
	// The review stays with the person who asked for the work, also among members.
	assertError(t, w.ask(alice, "GET", result, ""), http.StatusNotFound, "not_found")
	assertError(t, w.ask(alice, "GET", result+"/pictures/after/"+leakMarker+".png", ""), http.StatusNotFound, "not_found")
	// Members may stop each other's work on a passage.
	w.must(alice, "POST", notes+"/delegations/"+w.notes[1].work+"/cancel", "")
}
