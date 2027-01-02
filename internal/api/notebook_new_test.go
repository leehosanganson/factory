package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// newNotes is a database that keeps new notebooks, without PostgreSQL. Anything a test does not expect stops it.
type newNotes struct {
	restjobs.NoteStore
	mu    sync.Mutex
	homes []restjobs.NotebookHome
	pages map[string][]projectsfolder.NotebookTemplatePage
	// making runs before a notebook is made. An error is the answer instead.
	making func(name string) error
	// limit stores who may open a notebook, as the database does together with the notebook.
	limit func(context.Context, restjobs.ProjectAccessChange) (restjobs.ProjectAccess, error)
}

func (s *newNotes) CreateLimitedNotebook(ctx context.Context, title string, access restjobs.ProjectAccessChange, pages ...projectsfolder.NotebookTemplatePage) error {
	if _, err := s.limit(ctx, access); err != nil {
		return err
	}
	return s.CreateNotebook(ctx, access.Alias, title, pages...)
}

func (s *newNotes) CreateNotebook(_ context.Context, name, title string, pages ...projectsfolder.NotebookTemplatePage) error {
	if s.making != nil {
		if err := s.making(name); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.homes = append(s.homes, restjobs.NotebookHome{Notebook: name, Title: title})
	s.pages[name] = pages
	return nil
}

func (s *newNotes) NotebookHomes(_ context.Context, only ...string) (homes []restjobs.NotebookHome, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, home := range s.homes {
		if len(only) == 0 || home.Notebook == only[0] {
			homes = append(homes, home)
		}
	}
	return homes, nil
}

func (s *newNotes) ListNotes(_ context.Context, name string) (notes []restjobs.Note, _ error) {
	for _, page := range s.pages[name] {
		notes = append(notes, restjobs.Note{NoteRef: restjobs.NoteRef{Notebook: name, ID: "n1"}, Version: 1, Page: projectsfolder.Page{Path: page.Path, Title: "Welcome"}})
	}
	return notes, nil
}

func (s *newNotes) ReadNote(ctx context.Context, name, path string) (restjobs.Note, string, error) {
	notes, _ := s.ListNotes(ctx, name)
	for i, note := range notes {
		if note.Path == path {
			return note, s.pages[name][i].Content, nil
		}
	}
	return restjobs.Note{}, "", projectsfolder.ErrPageNotFound
}

func (s *newNotes) ReadyNoteFiles(context.Context, string) ([]restjobs.NoteFile, error) {
	return nil, nil
}

// newNotesWorld is a server with such a database. Its Worker has reported two folders and then went away.
func newNotesWorld(t *testing.T) (*leakWorld, *newNotes) {
	w, notes := newLeakWorld(t), &newNotes{pages: map[string][]projectsfolder.NotebookTemplatePage{}}
	notes.limit = func(ctx context.Context, change restjobs.ProjectAccessChange) (restjobs.ProjectAccess, error) {
		return w.handler.manager.(restjobs.ProjectAccessStore).SetProjectAccess(ctx, change)
	}
	w.handler.keepNotebooksIn(notes)
	t.Cleanup(serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
		t.Errorf("the Worker was asked to %s", op.Kind)
		return nil, false
	}))
	return w, notes
}

var (
	bobAsks   = leakCaller{"bob", true}
	aliceAsks = leakCaller{"alice", true}
	adminAsks = leakCaller{"admin", true}
)

func TestNewNotebooksStartInTheDatabase(t *testing.T) {
	w, notes := newNotesWorld(t)
	seen := map[string]bool{}
	for _, test := range []struct{ title, name string }{
		{"Garden", "garden"}, {"GARDEN", "garden"}, {" Open notes ", "open-notes"}, {"Ünïcode 🌱", "n-code"}, {"🌱", "notebook"},
		{strings.Repeat("Long ", 12), "long-long-long-long-long-long-lo"}, {"widget", "widget"},
	} {
		name := w.made(bobAsks, test.title)
		if !regexp.MustCompile(`^`+test.name+`-[a-z2-7]{6}$`).MatchString(name) || seen[name] {
			t.Errorf("%q is called %q", test.title, name)
		}
		seen[name] = true
		w.opensOnlyFor(name, "alice", "bob", "dana", "admin")
	}
	for name := range seen {
		if page := w.must(aliceAsks, "GET", "/v1/folder/notebooks/"+name+"/pages/welcome.md", "").Body.String(); !strings.Contains(page, "Write here") {
			t.Errorf("first page = %s", page)
		}
		break
	}
	body := w.must(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"House","template":"house-renovation"}`).Body.String()
	var house notebookSummary
	w.check(json.Unmarshal([]byte(body), &house))
	want, err := projectsfolder.NotebookTemplatePages("house-renovation")
	if err != nil || len(notes.pages[house.Name]) != len(want) {
		t.Errorf("template pages = %d of %d, %v", len(notes.pages[house.Name]), len(want), err)
	}
	made := len(notes.homes)
	for _, body := range []string{`{"title":" "}`, `{"title":"` + strings.Repeat("a", 81) + `"}`, `{"title":"A\nb"}`, `{"title":"A","template":"none"}`} {
		assertError(t, w.ask(bobAsks, "POST", "/v1/folder/notebooks", body), http.StatusBadRequest, "invalid_request")
	}
	if len(notes.homes) != made {
		t.Error("a refused title made a notebook")
	}
}

// The name of a notebook that this server finds taken is never used again, and two requests at once get two.
func TestANewNotebookTakesAFreeName(t *testing.T) {
	w, notes := newNotesWorld(t)
	tries := 0
	notes.making = func(string) error {
		if tries++; tries < 3 {
			return restjobs.ErrNotebookExists
		}
		return nil
	}
	if name := w.made(bobAsks, "Garden"); tries != 3 || notes.homes[0].Notebook != name {
		t.Errorf("%q after %d tries", name, tries)
	}
	notes.making = nil
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() { w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"Garden"}`) })
	}
	all.Wait()
	names := map[string]bool{}
	for _, home := range notes.homes {
		names[home.Notebook] = true
	}
	if len(names) != 9 {
		t.Errorf("names = %v", names)
	}
}

func TestANewDatabaseNotebookIsItsMakers(t *testing.T) {
	w, notes := newNotesWorld(t)
	group := w.group(aliceAsks, "Yard", openNotebook)
	if body := w.must(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"Shared","project":"`+group+`"}`).Body.String(); !strings.Contains(body, `"placed":true`) {
		t.Errorf("in a project: %s", body)
	}
	// Another process of the server limits the first project while this notebook is made.
	notes.making = func(string) error { w.limit("alice"); return nil }
	w.opensOnlyFor(w.made(bobAsks, "First"), "bob", "admin")
	notes.making = func(name string) error {
		if access, err := w.store.ProjectAccess(t.Context()); err != nil || !access.Limited(name) {
			t.Errorf("%s was made before its access: %v", name, err)
		}
		return nil
	}
	w.opensOnlyFor(w.made(bobAsks, limitedNotebook), "bob", "admin")
	w.opensOnlyFor(w.made(adminAsks, "Accounts"), "admin")
	notes.making = nil
	w.limitedTo(ActingAgent{}, func() { w.opensOnlyFor(w.made(bobAsks, "By an agent"), "bob", "admin") })

	made := len(notes.homes)
	assertError(t, w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"Lost","project":"`+unknownID+`"}`), http.StatusNotFound, "not_found")
	for _, agent := range []ActingAgent{{ReadOnly: true}, {Project: group}} {
		w.limitedTo(agent, func() {
			if code := w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"No"}`).Code; code != http.StatusForbidden {
				t.Errorf("%+v: %d", agent, code)
			}
		})
	}
	w.store.fail.Store(true)
	assertError(t, w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"No"}`), http.StatusServiceUnavailable, "projects_unavailable")
	w.store.fail.Store(false)
	w.handler.manager = lockedAccessStore{w.store}
	assertError(t, w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"No"}`), http.StatusInternalServerError, "notebook_failed")
	w.handler.manager = w.store
	if len(notes.homes) != made {
		t.Error("a refused request made a notebook")
	}
	notes.making = func(string) error { return errors.New("the database is away") }
	if answer := w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"No"}`); answer.Code < 500 || strings.Contains(answer.Body.String(), "database") {
		t.Errorf("without the database: %d %s", answer.Code, answer.Body)
	}
}

// A Worker comes back with a folder that has the name of a notebook of the database. The notebook stays the one that is
// shown, the folder is not touched, and the list of folders says why it is not used.
func TestAFolderWithTheNameOfADatabaseNotebook(t *testing.T) {
	w, _ := newNotesWorld(t)
	name := w.made(bobAsks, "Garden")
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{
		{Name: name, State: "ready", Versioned: true, Kind: projectsfolder.NotebookKind, Title: "An older garden"},
	}})
	if body := w.notebooks(bobAsks, ""); strings.Count(body, name) != 1 || strings.Contains(body, "older") {
		t.Errorf("notebooks = %s", body)
	}
	if page := w.must(bobAsks, "GET", "/v1/folder/notebooks/"+name+"/pages/welcome.md", "").Body.String(); !strings.Contains(page, "Write here") {
		t.Errorf("page = %s", page)
	}
	folders := w.must(adminAsks, "GET", "/v1/folder/projects", "").Body.String()
	if !strings.Contains(folders, `"state":"rename","reason":"Another project already uses this name. Rename this folder."`) {
		t.Errorf("folders = %s", folders)
	}
	assertError(t, w.ask(adminAsks, "POST", "/v1/folder/projects/new", `{"name":"`+name+`"}`), http.StatusConflict, "folder_state")
	// A folder without Git has the button that runs "git init" in it. Not with this name, and not when that is unknown.
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{
		{Name: name, State: string(projectsfolder.StateNeedsSetup)}, {Name: "site", State: string(projectsfolder.StateNeedsSetup)},
	}})
	folders = w.must(adminAsks, "GET", "/v1/folder/projects", "").Body.String()
	if !strings.Contains(folders, `"name":"`+name+`","versioned":false,"state":"rename"`) || !strings.Contains(folders, `"name":"site","versioned":false,"state":"needs_version_control"`) {
		t.Errorf("folders without Git = %s", folders)
	}
	assertError(t, w.ask(adminAsks, "POST", "/v1/folder/projects/"+name+"/setup", `{}`), http.StatusConflict, "folder_state")
	if len(w.handler.folders.actions) != 0 {
		t.Errorf("queued %+v", w.handler.folders.actions)
	}
	w.must(adminAsks, "POST", "/v1/folder/projects/site/setup", `{}`)
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{
		{Name: "old-garden", State: "ready", Versioned: true, Kind: projectsfolder.NotebookKind, Title: "An older garden"},
	}})
	if body := w.notebooks(bobAsks, ""); !strings.Contains(body, "old-garden") || !strings.Contains(body, name) {
		t.Errorf("after the folder has another name: %s", body)
	}
}

// workerSessions is a store that knows whether a Worker was ever connected.
type workerSessions struct {
	*leakStore
	sessions []restjobs.WorkerSessionSummary
}

func (s workerSessions) ListWorkerSessions(context.Context, *time.Time, string, int) (restjobs.WorkerSessionPage, error) {
	return restjobs.WorkerSessionPage{Sessions: s.sessions}, nil
}

// A server that never had a Worker has no notes yet. One whose Worker is away does not know, and says so.
func TestNotebooksOfAServerWithoutAWorker(t *testing.T) {
	w, _ := newNotesWorld(t)
	w.handler.folders = newFolderRegistry(time.Now)
	w.handler.manager = workerSessions{w.store, nil}
	if body := strings.TrimSpace(w.notebooks(bobAsks, "")); body != `{"notebooks":[]}` {
		t.Errorf("notebooks = %s", body)
	}
	w.handler.manager = workerSessions{w.store, make([]restjobs.WorkerSessionSummary, 1)}
	assertError(t, w.ask(bobAsks, "GET", "/v1/folder/notebooks", ""), http.StatusServiceUnavailable, "folder_unavailable")
	name := w.made(bobAsks, "Garden")
	if body := w.notebooks(bobAsks, ""); !strings.Contains(body, name) {
		t.Errorf("notebooks = %s", body)
	}
	all, folder, _, err := w.handler.ProjectNames(restserver.Principal{ID: "bob", Role: "submitter"})
	if err != nil || !strings.Contains(strings.Join(all, " "), name) || strings.Join(folder, " ") != name {
		t.Errorf("session names = %v %v %v", all, folder, err)
	}
}
