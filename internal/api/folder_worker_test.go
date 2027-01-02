package restapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// This file and its users go when folder notebooks go.

// serveNotebookWorker answers the notebook calls that answer returns data for, as a Worker does. A call
// that answer does not handle is left unanswered, as a silent Worker leaves it. stop ends the answering.
func serveNotebookWorker(handler *Handler, answer func(op notebookOpDeliver) (any, bool)) (stop func()) {
	return serveNamedNotebookWorker(handler, "worker-one", answer)
}

func serveNamedNotebookWorker(handler *Handler, id string, answer func(op notebookOpDeliver) (any, bool)) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	// The first sync runs before the caller asks, so the Controller already has a Worker when the request starts.
	handler.syncNotebooks(notebookSyncRequest{WorkerID: id, BootID: "boot-one"})
	go func() {
		var results []notebookResultDTO
		for {
			select {
			case <-done:
				return
			default:
			}
			response := handler.syncNotebooks(notebookSyncRequest{WorkerID: id, BootID: "boot-one", Results: results})
			results = nil
			for _, op := range response.Ops {
				data, ok := answer(op)
				if !ok {
					continue
				}
				raw, err := json.Marshal(data)
				if err != nil {
					continue
				}
				results = append(results, notebookResultDTO{ID: op.ID, OK: true, Message: "Done.", Data: raw})
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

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

// reportFolders puts the two notebooks of the world in the folders of a Worker, which does not answer yet.
func (w *leakWorld) reportFolders() {
	w.handler.notes, w.handler.live.refuse = nil, nil
	w.handler.keepNotebooksIn(nil)
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", WebResearch: true, NotebookSources: true,
		Projects: []FolderProject{
			{Name: limitedNotebook, State: "ready", Versioned: true, Kind: projectsfolder.NotebookKind, Title: leakMarker},
			{Name: openNotebook, State: "ready", Versioned: true, Kind: projectsfolder.NotebookKind, Title: "Open notes"},
		}})
}

// inFolders is reportFolders with a Worker that answers.
func (w *leakWorld) inFolders() {
	w.reportFolders()
	w.worker = &leakWorker{pages: map[string]string{limitedNotebook: leakText, openNotebook: "# Open\n"}}
	w.t.Cleanup(serveNotebookWorker(w.handler, w.worker.answer))
}

func TestSearchOfLimitedFolders(t *testing.T) {
	w := newLeakWorld(t)
	w.inFolders()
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

func TestAgentOfOneProjectSearchesOnlyItsFolders(t *testing.T) {
	w := newLeakWorld(t)
	w.inFolders()
	w.limitedTo(ActingAgent{Project: w.group(adminHere, "Plan", "widget", openNotebook)}, func() {
		for _, caller := range []leakCaller{bobHere, aliceHere, adminHere} {
			w.must(caller, "GET", "/v1/folder/notebooks/search?q=paint", "")
			if calls := w.worker.asked(""); calls[len(calls)-1] != `search_pages {"notebooks":["`+openNotebook+`","widget"],"q":"paint"}` {
				t.Errorf("%s: the search asks %s", caller, calls[len(calls)-1])
			}
		}
	})
}

// The limited notebook moves to the database. Nobody who may not open it learns that from any answer.
func TestPostgresALimitedFolderMovesUnseen(t *testing.T) {
	store, db := openLeakDatabaseWithSQL(t)
	w, notes := newLeakWorldWithStore(t, store), store.(restjobs.NoteStore)
	_, err := db.Exec(`DELETE FROM factory_notebook_homes`)
	w.check(err)
	w.addOpenWork()
	w.inFolders()
	w.handler.keepNotebooksIn(notes)
	w.limit("alice")
	reads := []string{"/v1/folder/notebooks", "/v1/folder/notebooks/search?q=paint", "/v1/projects", secretNotes + "/pages"}
	type key struct{ caller, call string }
	answers := func(moment string) map[key]string {
		seen := map[key]string{}
		for _, caller := range outsiders {
			for _, path := range reads {
				path = strings.ReplaceAll(path, "{notebook}", limitedNotebook)
				seen[key{caller.String(), moment + path}] = w.answer(caller, "GET", path, "", leakTarget{}.filled(), "", limitedNotebook)
			}
		}
		return seen
	}
	compare := func(moment string, before map[key]string) {
		for of, answer := range answers(moment) {
			if before[of] != answer || strings.Contains(answer, leakMarker) {
				t.Errorf("%s: %s\nwas %s", of, answer, before[of])
			}
		}
	}
	fresh := answers("fresh ")
	old := func() { w.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) } }
	old()
	stale := answers("stale ")
	w.handler.folders.now = time.Now

	w.check(notes.CreateNotebook(t.Context(), limitedNotebook, leakMarker))
	_, err = notes.CreateNote(t.Context(), limitedNotebook, "pages/"+leakMarker+".md", leakText, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	w.check(err)
	compare("fresh ", fresh)
	old()
	compare("stale ", stale)
	w.handler.folders.now = time.Now
}

// newFolderListWorld is newListWorld with the notes in a folder.
func newFolderListWorld(t *testing.T) *leakWorld {
	w := newListWorld(t)
	w.reportFolders()
	t.Cleanup(serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind == "page_links" {
			return map[string]any{"links": []any{map[string]string{"file": "untitled.md", "title": "untitled.md", "snippet": "[[Plan the beds]]"}}}, true
		}
		if op.Kind != "list_pages" {
			return nil, false
		}
		return map[string]any{"pages": []any{
			map[string]any{"file": "plan.md", "title": "Plan the beds", "type": "decision", "updated_at": time.Now().Add(time.Hour)},
			map[string]any{"file": "untitled.md", "updated_at": time.Now().Add(-time.Hour)},
		}, "pictures": []any{map[string]any{"file": "map.png"}}}, true
	}))
	return w
}

func TestLinkedFromOlderWorker(t *testing.T) {
	w := newFolderListWorld(t)
	w.wantAssets(bobHere, "linked_from="+w.assetID(restjobs.AssetPage, openNotebook+"/plan.md"), true, "page: untitled.md")
}

func TestAssetsWhileANotebookDoesNotAnswer(t *testing.T) {
	w := newFolderListWorld(t)
	bob := leakCaller{"bob", true}
	page := w.assets(bob, "project=widget").Assets[0].AssetID
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: openNotebook, State: "missing", Kind: projectsfolder.NotebookKind, Title: "Open notes"}}})
	w.wantAssets(bob, "project=widget", true, "ticket: Order the soil done=false", "ticket: Clear the shed done=true", "code: widget")
	w.wantAssets(bob, "ids="+page, true, "page: plan.md")
}

// newMixedNoteServer is newNoteServer with a Worker that has the folders of two notebooks: "garden", and an old one of
// "plan", which the database keeps.
func newMixedNoteServer(t *testing.T) *noteServer {
	t.Helper()
	s := newNoteServer(t)
	s.report("plan", "garden")
	s.worker = &leakWorker{pages: map[string]string{"plan": "# Old folder\n", "garden": "# Garden\n"}}
	t.Cleanup(serveNotebookWorker(s.handler, s.worker.answer))
	return s
}

// report is what a Worker of any version says: its folders, with no word about the database.
func (s *noteServer) report(names ...string) {
	var folders []FolderProject
	for _, name := range names {
		folders = append(folders, FolderProject{Name: name, State: "ready", Kind: projectsfolder.NotebookKind, Versioned: true, Title: "Folder of " + name})
	}
	s.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: folders})
}

// noWorker fails when a call reached the Worker for the notebook of the database, or for no notebook at all.
func (s *noteServer) noWorker() {
	s.t.Helper()
	if calls := append(s.worker.asked("plan"), s.worker.asked("")...); len(calls) > 0 {
		s.t.Errorf("the Worker was asked %q", calls)
	}
}

func TestPostgresAFolderNotebookStaysOnItsWorker(t *testing.T) {
	s := newMixedNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	if body := s.want(200, "", "GET", "/v1/folder/notebooks", ""); !strings.Contains(body, `{"name":"garden","title":"Folder of garden"}`) {
		t.Errorf("notebooks = %s", body)
	}
	if live := s.handler.live.lookup("garden", "pages/a.md"); live != nil {
		t.Fatal("a live page is open before anyone opened it")
	}
	s.want(200, "", "GET", "/v1/folder/notebooks/garden/pages/a.md/live", "")
	s.want(200, "", "GET", "/v1/folder/notebooks/garden/pages?links=true", "")
	s.noWorker()
}

func TestPostgresRemindersOfBothHomes(t *testing.T) {
	s := newMixedNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("Pay rent @2026-12-29", ""))
	if due, complete := s.handler.dueReminders(t.Context(), "2026-12-29"); !complete || len(due) != 1 {
		t.Errorf("due = %+v, complete %v", due, complete)
	}
	if calls := s.worker.asked("garden"); len(calls) != 1 {
		t.Errorf("the Worker was asked %q", calls)
	}
	s.noWorker()
	// A Worker that reports its folders and then says nothing does not hold up the notes of the database.
	budget := reminderPassBudget
	reminderPassBudget = 300 * time.Millisecond
	defer func() { reminderPassBudget = budget }()
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	s.report("plan", "garden")
	notebookWorkerSync(s.handler)
	if due, complete := s.handler.dueReminders(t.Context(), "2026-12-29"); complete || len(due) != 1 {
		t.Errorf("silent Worker: due %+v, complete %v", due, complete)
	}
	s.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) }
	if due, complete := s.handler.dueReminders(t.Context(), "2026-12-29"); complete || len(due) != 1 {
		t.Errorf("stale Worker: due %+v, complete %v", due, complete)
	}
}

func TestPostgresSearchWithoutAnAnsweringWorkerIsCut(t *testing.T) {
	s := newNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("# Paint", ""))
	s.report("plan", openNotebook)
	if got := s.search("paint"); len(got.Results) != 1 || !got.Truncated {
		t.Errorf("offline: %+v", got)
	}
	s.report("plan")
	if got := s.search("paint"); len(got.Results) != 1 || got.Truncated {
		t.Errorf("database only: %+v", got)
	}
}

// A run queued before a move must not start in the old folder.
func TestPostgresNoRunStartsInTheOldFolder(t *testing.T) {
	s := newMixedNoteServer(t)
	s.report("plan", "garden", "moved")
	if created := principalRequest(s.handler, "POST", "/v1/threads", `{"repository":"moved","task":"Draft"}`, namedPrincipalToken("admin")); created.Code >= 300 {
		t.Fatalf("a run before the move = %d %s", created.Code, created.Body)
	}
	s.check(s.store.CreateNotebook(t.Context(), "moved", "Moved"))
	if claim := claimFolderJob(s.handler, "claim-one"); claim.Code != http.StatusNoContent {
		t.Fatalf("claim after the move = %d %s", claim.Code, claim.Body)
	}
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker' WHERE notebook='moved'`)
	s.check(err)
	if claim := claimFolderJob(s.handler, "claim-two"); claim.Code != http.StatusOK {
		t.Fatalf("claim of a Worker's notebook = %d %s", claim.Code, claim.Body)
	}
}

func TestPostgresANotebookBeingCopiedIsReadOnly(t *testing.T) {
	s := newMixedNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("half a copy", ""))
	for _, state := range []string{"copying", "frozen"} {
		_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state=$1 WHERE notebook='plan'`, state)
		s.check(err)
		if body := s.want(200, "", "GET", planPage, ""); !strings.Contains(body, "Old folder") {
			t.Errorf("read while %s = %s", state, body)
		}
		names, err := s.handler.claimableFolderNames(t.Context())
		s.check(err)
		if s.handler.repositoryAllowed("plan") || slices.Contains(names, "plan") || s.handler.assignmentAllowed("plan") {
			t.Errorf("an agent may write while %s", state)
		}
		s.want(200, "", "GET", planPages+"?links=true", "")
		asked := len(s.worker.asked("plan"))
		if asked != 2 {
			t.Errorf("reads while %s: %q", state, s.worker.asked("plan"))
		}
		s.want(409, "notebook_busy", "PUT", planPage, saveBody("late", textHash("# Old folder\n")))
		s.want(409, "notebook_busy", "PUT", planPages+"/new.md", saveBody("late", ""))
		s.want(409, "notebook_busy", "POST", planPage+"/history/"+strings.Repeat("a", 40)+"/restore", `{"base_hash":"`+textHash("x")+`"}`)
		for _, kind := range []string{"add_picture", "add_source", "keep", "discard", "restore_before", "tick_line", "one of a later version"} {
			if _, err := s.handler.backend.callNotebook(t.Context(), kind, "plan", map[string]string{}); !refusedAs(err, "notebook_busy") {
				t.Errorf("%s while %s: %v", kind, state, err)
			}
		}
		if got := len(s.worker.asked("plan")); got != asked {
			t.Errorf("a change while %s reached the Worker: %q", state, s.worker.asked("plan"))
		}
		if body := s.want(200, "", "GET", "/v1/folder/notebooks", ""); strings.Count(body, `"plan"`) != 1 || !strings.Contains(body, "Folder of plan") {
			t.Errorf("notebooks while %s = %s", state, body)
		}
		s.worker.mu.Lock()
		s.worker.calls = nil
		s.worker.mu.Unlock()
	}
	// It moved between the question where it is and the save.
	if _, err := (databasePages{s.store}).callNotebook(t.Context(), "read_page", "plan", map[string]string{"path": "pages/a.md"}); !refusedAs(err, "notebook_busy") {
		t.Errorf("a notebook that left the database: %v", err)
	}
}

// A Worker keeps reporting the folder of a notebook that moved, and may come back after a restart of either side.
func TestPostgresTheDatabaseOverrulesFolderReports(t *testing.T) {
	s := newMixedNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("in the database", ""))
	states := map[string]func(){
		"reported":           func() {},
		"not reported":       func() { s.report("garden") },
		"the report is old":  func() { s.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) } },
		"restart, no Worker": func() { s.handler = newPostgresRemoteWorkerHandler(t, s.store) },
		"restart, then a Worker": func() {
			s.handler = newPostgresRemoteWorkerHandler(t, s.store)
			s.report("plan", "garden")
		},
	}
	before := s.handler
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			s.t, s.handler, s.handler.folders.now = t, before, time.Now
			s.report("plan", "garden")
			state()
			if body := s.want(200, "", "GET", planPage, ""); !strings.Contains(body, "in the database") {
				t.Errorf("read = %s", body)
			}
			if body := s.want(200, "", "GET", "/v1/folder/notebooks", ""); strings.Count(body, `"plan"`) != 1 || !strings.Contains(body, `"title":"Plan"`) {
				t.Errorf("notebooks = %s", body)
			}
			names, err := s.handler.claimableFolderNames(t.Context())
			s.check(err)
			if !s.handler.repositoryAllowed("plan") || slices.Contains(names, "plan") || !s.handler.assignmentAllowed("plan") {
				t.Error("wrong admission or old folder still eligible")
			}
			s.want(202, "", "POST", "/v1/threads", `{"repository":"plan","task":"Draft"}`)
			s.noWorker()
		})
	}
}

func TestPostgresOpenEditorStopsWhenNotebookMoves(t *testing.T) {
	store, db := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	x := newFolderLiveHarness(t, "abc")
	x.handler.keepNotebooksIn(store)
	x.handler.pages = x.pages
	open := x.open("admin")
	x.mustStep("admin", open, 0, "first", `[3,[0,"d"]]`)
	if err := store.CreateNotebook(t.Context(), "plan", "Plan"); err != nil {
		t.Fatal(err)
	}
	x.handler.pages = x.handler.backend
	if _, err := x.handler.pages.Save(t.Context(), "plan", "pages/welcome.md", "abc", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE factory_notebook_homes SET home='worker',state='frozen' WHERE notebook='plan'`); err != nil {
		t.Fatal(err)
	}
	if status, data := x.step("admin", open, 1, "late", `[4,[0,"e"]]`); status != 409 {
		t.Errorf("typing while frozen: %d %s", status, data)
	}
	if _, err := x.handler.live.ensure(t.Context(), x.handler.pages, "plan", "pages/welcome.md"); !refusedAs(err, "notebook_busy") {
		t.Errorf("reusing the frozen session: %v", err)
	}
	if _, err := db.Exec(`UPDATE factory_notebook_homes SET home='database',state='ready' WHERE notebook='plan'`); err != nil {
		t.Fatal(err)
	}
	live := x.handler.live.lookup("plan", "pages/welcome.md")
	if _, err := x.handler.checkpointLive(t.Context(), live, false); !refusedAs(err, "not_available") {
		t.Errorf("delayed save after the switch: %v", err)
	}
	if _, text, err := store.ReadNote(t.Context(), "plan", "pages/welcome.md"); err != nil || text != "abc" {
		t.Errorf("database page after the delayed save: %q, %v", text, err)
	}
}

// While the Workers are away, a note must not go to another notebook of the project, nor be refused for good.
func TestPostgresNoteHomeWhileAWorkerIsAway(t *testing.T) {
	s := newMixedNoteServer(t)
	s.handler.manager = s.store
	person := s.handler.viewerOf(restserver.Principal{ID: "admin", Role: "operator"})
	project := func(name, main string, folders ...string) {
		t.Helper()
		s.check(s.store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
			id, err := tx.Create(ctx, name, "")
			for _, folder := range folders {
				err = errors.Join(err, tx.PlaceFolder(ctx, folder, id, folder == main))
			}
			return err
		}))
	}
	project("Away", "garden", "garden")
	project("Main away", "shed", "plan", "shed")
	s.check(s.store.CreateNotebook(t.Context(), "older", "Older"))
	s.check(s.store.CreateNotebook(t.Context(), "alone", "Alone"))
	project("Code first", "code", "code", "older", "newer")
	project("Only code away", "code-two", "code-two", "alone")
	s.report("garden", "shed", "newer")
	s.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{
		{Name: "code", State: "ready", Versioned: true}, {Name: "code-two", State: "ready", Versioned: true},
	}})
	home := func(folder, want string, unknown bool) {
		t.Helper()
		got, err := person.noteNotebook(t.Context(), folder)
		if got != want || errors.Is(err, errProjectsUnavailable) != unknown {
			t.Errorf("%s: %q, %v", folder, got, err)
		}
	}
	home("garden", "garden", false)
	home("plan", "shed", false)
	s.handler.folders.now = func() time.Time { return time.Now().Add(2 * folderReportTTL) }
	home("garden", "", true)
	home("plan", "", true)
	home("older", "", true)
	home("alone", "alone", false)
}

// Servers without PostgreSQL ask the Worker at once, as before.
func TestNotebooksStayWithTheWorkerInMemoryAndSQLite(t *testing.T) {
	memory, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1, MaxTaskBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, manager := range map[string]restjobs.Manager{"memory": memory, "SQLite": openLeakDatabase(t)} {
		handler := newPrincipalTestHandler(t, manager)
		if _, ok := handler.backend.(workerPages); !ok || handler.notes != nil || handler.live.refuse != nil {
			t.Errorf("%s keeps notebooks in %T", name, handler.backend)
		}
	}
}

func TestPostgresWorkingMove(t *testing.T) {
	s := newMixedNoteServer(t)
	s.report("moved")
	_, _, err := s.store.AdmitSessionThreadAs("moving", "admin", restjobs.Request{Repository: "moved", Task: "Write"})
	s.check(err)
	s.check(s.store.CreateNotebook(t.Context(), "moved", "Moved"))
	for _, state := range []string{"copying", "frozen"} {
		_, err := s.db.Exec("UPDATE factory_notebook_homes SET home='worker',state=$1 WHERE notebook='moved'", state)
		s.check(err)
		if workingClaim(s.handler, state, "east", "boot").Code != 204 || claimFolderJob(s.handler, "old-"+state).Code != 204 {
			t.Fatal(state)
		}
	}
	_, err = s.db.Exec("UPDATE factory_notebook_homes SET home='database',state='ready' WHERE notebook='moved'")
	s.check(err)
	if w := workingClaim(s.handler, "ready", "east", "boot"); w.Code != 200 || !strings.Contains(w.Body.String(), `"working_notes":true`) {
		t.Fatal(w.Code)
	}
}

// Without the database nobody knows where a notebook is. No folder stands in, and no one reads what PostgreSQL said.
func TestPostgresAFailedDatabaseIsNeverAFolder(t *testing.T) {
	s := newMixedNoteServer(t)
	s.want(200, "", "PUT", planPage, saveBody("start", ""))
	_, err := s.db.Exec(`ALTER TABLE factory_notebook_homes RENAME TO away`)
	s.check(err)
	for _, page := range []string{planPage, "/v1/folder/notebooks/garden/pages/a.md"} {
		for _, body := range []string{
			s.want(500, "notebook_failed", "GET", page, ""),
			s.want(500, "notebook_failed", "PUT", page, saveBody("late", textHash("start"))),
			s.want(500, "notebook_failed", "GET", page+"/history", ""),
			s.want(500, "notebook_failed", "GET", page+"/live", ""),
			s.want(500, "notebook_failed", "GET", "/v1/folder/notebooks/search?q=old", ""),
		} {
			if strings.Contains(body, "factory_notebook_homes") || strings.Contains(body, "SQLSTATE") {
				t.Errorf("a person reads %s", body)
			}
		}
	}
	s.want(503, "folder_unavailable", "GET", "/v1/folder/notebooks", "")
	if names, err := s.handler.claimableFolderNames(t.Context()); err == nil || s.handler.repositoryAllowed("garden") || len(names) > 0 {
		t.Error("an agent may work in a folder that may be an old one")
	}
	if _, complete := s.handler.knownProjects(); complete {
		t.Error("the list of projects reads as complete")
	}
	s.noWorker()
	if calls := s.worker.asked("garden"); len(calls) > 0 {
		t.Errorf("the Worker was asked %q", calls)
	}
	_, err = s.db.Exec(`ALTER TABLE away RENAME TO factory_notebook_homes`)
	s.check(err)
	s.want(200, "", "GET", planPage, "")
	s.want(200, "", "GET", "/v1/folder/notebooks/garden/pages/a.md", "")
}

func TestPostgresSearchBothHomes(t *testing.T) {
	s := newMixedNoteServer(t)
	s.check(s.store.CreateNotebook(t.Context(), limitedNotebook, "Moved"))
	s.report("plan", openNotebook, limitedNotebook)
	s.want(200, "", "PUT", planPage, saveBody("# Paint", ""))
	for _, old := range []bool{false, true} {
		s.worker.mu.Lock()
		s.worker.old = old
		s.worker.mu.Unlock()
		found := s.search("paint")
		if len(found.Results) != 2 || found.Results[0].Notebook != "plan" || found.Results[1].Notebook != openNotebook || found.Truncated != old {
			t.Errorf("old %v: search = %+v", old, found)
		}
	}
	// An equal match on the Worker is newer than the one in the database, so the order does not follow the home.
	s.want(200, "", "PUT", "/v1/folder/notebooks/plan/pages/body.md", saveBody("Some paint", ""))
	if _, err := s.db.Exec(`UPDATE factory_note_versions SET created_us=-62135596800000001 WHERE path='pages/body.md'`); err != nil {
		t.Fatal(err)
	}
	if found := s.search("paint"); len(found.Results) != 3 || found.Results[1].Notebook != openNotebook || found.Results[2].File != "body.md" {
		t.Errorf("newest first across homes: %+v", found)
	}
}

func TestPostgresSearchDatabaseAndTwoWorkers(t *testing.T) {
	s := newMixedNoteServer(t)
	s.report("plan", openNotebook)
	s.want(200, "", "PUT", planPage, saveBody("# Paint", ""))
	s.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-one", Projects: []FolderProject{
		{Name: limitedNotebook, State: "ready", Kind: projectsfolder.NotebookKind},
	}})
	second := &leakWorker{}
	t.Cleanup(serveNamedNotebookWorker(s.handler, "worker-two", second.answer))
	got := s.search("paint")
	if len(got.Results) != 4 || got.Results[0].Notebook != "plan" || got.Results[1].Notebook != openNotebook || got.Results[2].Notebook != limitedNotebook || got.Results[3].Notebook != limitedNotebook {
		t.Fatalf("database and two Workers: %+v", got)
	}
}

func TestPostgresSearchWhileCopying(t *testing.T) {
	s := newMixedNoteServer(t)
	s.report("plan", openNotebook)
	s.check(s.store.CreateNotebook(t.Context(), openNotebook, "Copy"))
	_, err := s.store.CreateNote(t.Context(), openNotebook, "pages/copy.md", "# Paint", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
	s.check(err)
	_, err = s.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state='copying' WHERE notebook=$1`, openNotebook)
	s.check(err)
	if got := s.search("paint"); len(got.Results) != 1 || got.Results[0].File != "open.md" || got.Truncated {
		t.Fatal(got)
	}
	if calls := s.worker.asked(""); len(calls) != 1 {
		t.Fatal(calls)
	}
}

// answerNotebookDownload sends a download request, lets the Worker answer its export call with result,
// and returns the browser's response. The Worker is an older one, which lists no pictures.
func answerNotebookDownload(t *testing.T, handler *Handler, result notebookResultDTO) *httptest.ResponseRecorder {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/download", "")
	}()
	call := awaitNotebookCall(t, handler)
	if call.Kind != "export_pages" || call.Notebook != "plan" {
		t.Fatalf("delivered call = %+v, want an export of plan", call)
	}
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	if result.OK && !strings.Contains(string(result.Data), "../") {
		call = awaitNotebookCall(t, handler)
		if call.Kind != "list_pages" || call.Notebook != "plan" {
			t.Fatalf("delivered call = %+v, want the list of plan", call)
		}
		notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Data: json.RawMessage(`{"pages":[],"skipped":[],"truncated":false}`)})
	}
	return <-answered
}

func TestNotebookDownloadRefusesWhatAWorkerRefuses(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	cases := []struct {
		name   string
		result notebookResultDTO
		status int
		code   string
	}{
		{"missing notebook", notebookResultDTO{OK: false, Code: "not_found", Message: "This page no longer exists. Reload the notebook."}, http.StatusNotFound, "not_found"},
		{"too large", notebookResultDTO{OK: false, Code: "notebook_too_large", Message: "This notebook is too large to download as one file."}, http.StatusRequestEntityTooLarge, "notebook_too_large"},
		{"bad page name from the Worker", notebookResultDTO{OK: true, Data: json.RawMessage(`{"pages":[{"file":"../x.md","content":"x"}]}`)}, http.StatusInternalServerError, "notebook_failed"},
	}
	for _, tc := range cases {
		response := answerNotebookDownload(t, handler, tc.result)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) {
			t.Fatalf("%s: status=%d body=%s, want %d %s", tc.name, response.Code, response.Body.String(), tc.status, tc.code)
		}
		if strings.Contains(response.Header().Get("Content-Type"), "zip") {
			t.Fatalf("%s: a zip was sent with the error", tc.name)
		}
	}
}

// answerPageDocx sends a Word download request, lets the Worker answer its read call with result, and returns the
// browser's response.
func answerPageDocx(t *testing.T, handler *Handler, result notebookResultDTO) *httptest.ResponseRecorder {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/house/download/plan.docx", "")
	}()
	call := awaitNotebookCall(t, handler)
	var args map[string]string
	if err := json.Unmarshal(call.Args, &args); err != nil || call.Kind != "read_page" || call.Notebook != "house" || args["path"] != "pages/plan.md" {
		t.Fatalf("delivered call = %+v, want a read of pages/plan.md in house", call)
	}
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	return <-answered
}

func TestNotebookPageDocxDownloadRefusesWhatAWorkerRefuses(t *testing.T) {
	clock := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	huge := "|" + strings.Repeat(" h |", docxMaxTableColumns) + "\n|" + strings.Repeat(" --- |", docxMaxTableColumns) + "\n" + strings.Repeat("|\n", 120000)
	hugeData, _ := json.Marshal(map[string]any{"page": map[string]string{"file": "plan.md", "title": "Plan"}, "content": huge})
	cases := []struct {
		name   string
		result notebookResultDTO
		status int
		code   string
	}{
		{"missing page", notebookResultDTO{OK: false, Code: "not_found", Message: "This page no longer exists. Reload the notebook."}, http.StatusNotFound, "not_found"},
		{"page over the read limit", notebookResultDTO{OK: false, Code: "page_too_large", Message: "This page is too large to open."}, http.StatusRequestEntityTooLarge, "page_too_large"},
		{"page that makes too large a file", notebookResultDTO{OK: true, Data: hugeData}, http.StatusRequestEntityTooLarge, "page_too_large"},
		{"another page from the Worker", notebookResultDTO{OK: true, Data: json.RawMessage(`{"page":{"file":"other.md","title":"Other"},"content":"x"}`)}, http.StatusInternalServerError, "notebook_failed"},
		{"an answer that is not a page", notebookResultDTO{OK: true, Data: json.RawMessage(`[]`)}, http.StatusInternalServerError, "notebook_failed"},
	}
	for _, tc := range cases {
		response := answerPageDocx(t, handler, tc.result)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) {
			t.Fatalf("%s: status=%d body=%s, want %d %s", tc.name, response.Code, response.Body.String(), tc.status, tc.code)
		}
		if strings.Contains(response.Header().Get("Content-Type"), "word") || response.Header().Get("Content-Disposition") != "" {
			t.Fatalf("%s: a Word file was sent with the error", tc.name)
		}
	}
}

// pageWorker is a Worker that keeps pages in memory. It answers a page that exists like a real one.
type pageWorker struct {
	sync.Mutex
	pages map[string]string // By notebook and file.
	saves int
	made  int
	// late is a page that appears just before the next save, as when an earlier call ended after its caller left.
	late func(op notebookOpDeliver)
	// lose makes the Worker save a page and then report a failure.
	lose bool
	// slow runs while the Worker lists the pages of a notebook.
	slow func()
	// The list leaves out the skipped files, and says so.
	skipped   []string
	truncated bool
	unread    string // A page that cannot be read now.
	lists     int
}

func (p *pageWorker) answer(op notebookOpDeliver) notebookResultDTO {
	p.Lock()
	defer p.Unlock()
	var args struct{ Path, Content, Title string }
	_ = json.Unmarshal(op.Args, &args)
	key := op.Notebook + "/" + strings.TrimPrefix(args.Path, "pages/")
	var data any
	switch op.Kind {
	case "list_pages", "search_pages":
		if op.Kind == "list_pages" {
			p.lists++
			if p.slow != nil {
				p.slow()
				p.slow = nil
			}
		}
		pages := []map[string]string{}
		for name, content := range p.pages {
			if notebook, file, _ := strings.Cut(name, "/"); notebook == op.Notebook {
				pages = append(pages, map[string]string{"file": file, "title": decisionTitle(content), "type": projectsfolder.PageType(content), "updated_at": "2026-12-01T00:00:00Z"})
			}
		}
		if op.Kind == "search_pages" {
			return notebookResultDTO{ID: op.ID, Code: "unsupported", Message: "Old."}
		}
		skipped := []projectsfolder.SkippedPage{}
		for _, file := range p.skipped {
			problem := "No page."
			if name, folder := strings.CutSuffix(file, "/"); folder {
				file, problem = name, "This is a folder, not a page."
			}
			skipped = append(skipped, projectsfolder.SkippedPage{File: file, Problem: problem})
		}
		data = map[string]any{"pages": pages, "skipped": skipped, "truncated": p.truncated}
	case "read_page":
		content, found := p.pages[key]
		if found && key == p.unread {
			return notebookResultDTO{ID: op.ID, Code: "internal", Message: "Busy."}
		}
		if !found {
			return notebookResultDTO{ID: op.ID, Code: "not_found", Message: "Gone."}
		}
		data = map[string]string{"content": content}
	case "save_page":
		if p.late != nil {
			p.late(op)
			p.late = nil
		}
		for name := range p.pages {
			if strings.EqualFold(name, key) {
				return notebookResultDTO{ID: op.ID, Code: "page_exists", Message: "There is one."}
			}
		}
		p.pages[key] = args.Content
		p.saves++
		if p.lose {
			p.lose = false
			return notebookResultDTO{ID: op.ID, Code: "internal", Message: "Lost."}
		}
		data = map[string]any{"page": map[string]string{"file": strings.TrimPrefix(args.Path, "pages/")}}
	case "create", notebookCreateNamedKind:
		p.made++
		return notebookResultDTO{ID: op.ID, Code: "unsupported", Message: "No."}
	default:
		return notebookResultDTO{ID: op.ID, Code: "unsupported", Message: "Old."}
	}
	raw, _ := json.Marshal(data)
	return notebookResultDTO{ID: op.ID, OK: true, Message: "Done.", Data: raw}
}

func (p *pageWorker) serve(t *testing.T, h *Handler) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	h.syncNotebooks(notebookSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	go func() {
		var results []notebookResultDTO
		for {
			select {
			case <-done:
				return
			default:
			}
			response := h.syncNotebooks(notebookSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Results: results})
			results = nil
			for _, op := range response.Ops {
				results = append(results, p.answer(op))
			}
			time.Sleep(time.Millisecond)
		}
	}()
	stop = func() { once.Do(func() { close(done) }) }
	t.Cleanup(stop)
	return stop
}

func TestRememberInFolder(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook)
	w.reportFolders()
	worker := &pageWorker{pages: map[string]string{}}
	worker.serve(t, w.handler)
	checkRemember(t, memoryAgent(t, w.handler, project, "bob"), false, func(id string) string {
		// A Worker finds the links in the text; this one only shows that the text has one of the form it reads.
		var found []string
		worker.Lock()
		defer worker.Unlock()
		for name, content := range worker.pages {
			restjobs.VisitAssetLinks(projectsfolder.PageBody(content), func(n int64) bool {
				if assetID(n) == id {
					found = append(found, `"`+w.assetID(restjobs.AssetPage, name)+`"`)
				}
				return true
			})
		}
		return strings.Join(found, " ")
	})
}

func TestRememberPartialFolderList(t *testing.T) {
	w := newLeakWorld(t)
	w.reportFolders()
	worker := &pageWorker{pages: map[string]string{}, skipped: []string{"archive.md/", "photo.png", "notes.txt"}}
	worker.serve(t, w.handler)
	bob := memoryAgent(t, w.handler, w.group(bobHere, "Garden Club", openNotebook), "bob")
	bob.keep("Blue", "Calm.", "")
	worker.skipped = append(worker.skipped, "Long list.MD")
	bob.refused(Decision{Title: "Green", Text: "Fresh."}, "Not kept.", "`Long list.MD`", "repair, rename or remove")
	worker.skipped, worker.truncated = nil, true
	bob.refused(Decision{Title: "Green", Text: "Fresh."}, "Not kept.", "more than 200 pages")
	if worker.saves != 1 {
		t.Errorf("%d pages", worker.saves)
	}
}
