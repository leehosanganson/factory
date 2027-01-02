package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// newNotes are the notes of the world. made are the names of the notebooks this test made.
type newNotes struct {
	restjobs.NoteStore
	mu   sync.Mutex
	made []string
	// making runs before a notebook is made, and limited says whether who may open it is stored with it. An error is the
	// answer instead.
	making func(name string, limited bool) error
}

func (s *newNotes) make(name string, limited bool, create func() error) error {
	if s.making != nil {
		if err := s.making(name, limited); err != nil {
			return err
		}
	}
	err := create()
	if err == nil {
		s.mu.Lock()
		s.made = append(s.made, name)
		s.mu.Unlock()
	}
	return err
}

func (s *newNotes) CreateLimitedNotebook(ctx context.Context, title string, access restjobs.ProjectAccessChange, pages ...projectsfolder.NotebookTemplatePage) error {
	return s.make(access.Alias, true, func() error { return s.NoteStore.CreateLimitedNotebook(ctx, title, access, pages...) })
}

func (s *newNotes) CreateNotebook(ctx context.Context, name, title string, pages ...projectsfolder.NotebookTemplatePage) error {
	return s.make(name, false, func() error { return s.NoteStore.CreateNotebook(ctx, name, title, pages...) })
}

func newNotesWorld(t *testing.T) (*leakWorld, *newNotes) {
	w := newLeakWorld(t)
	notes := &newNotes{NoteStore: w.handler.notes}
	w.handler.keepNotebooksIn(notes)
	return w, notes
}

// made asks for a notebook and returns its folder name. The answer holds nothing but the name and the title.
func (w *leakWorld) made(caller leakCaller, title string) string {
	w.t.Helper()
	var notebook notebookSummary
	body := w.must(caller, "POST", "/v1/folder/notebooks", `{"title":"`+title+`"}`).Body.String()
	w.check(json.Unmarshal([]byte(body), &notebook))
	if want := fmt.Sprintf(`{"name":%q,"title":%q}`, notebook.Name, strings.TrimSpace(title)); strings.TrimSpace(body) != want {
		w.t.Errorf("a new notebook answers %s, want %s", body, want)
	}
	return notebook.Name
}

// opensOnlyFor checks who sees a notebook in the list and opens it.
func (w *leakWorld) opensOnlyFor(name string, people ...string) {
	w.t.Helper()
	for _, person := range []string{"alice", "bob", "dana", "admin"} {
		want := http.StatusNotFound
		if strings.Contains(" "+strings.Join(people, " ")+" ", " "+person+" ") {
			want = http.StatusOK
		}
		caller := leakCaller{person, true}
		if got := w.ask(caller, "GET", "/v1/folder/notebooks/"+name+"/pages", "").Code; got != want {
			w.t.Errorf("%s opens %s = %d, want %d", person, name, got, want)
		}
		if listed := strings.Contains(w.notebooks(caller, ""), `"`+name+`"`); listed != (want == http.StatusOK) {
			w.t.Errorf("%s sees %s = %t", person, name, listed)
		}
	}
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
	w.check(err)
	if pages, err := notes.ListNotes(t.Context(), house.Name); err != nil || len(pages) != len(want) {
		t.Errorf("template pages = %d of %d, %v", len(pages), len(want), err)
	}
	made := len(notes.made)
	for _, body := range []string{`{"title":" "}`, `{"title":"` + strings.Repeat("a", 81) + `"}`, `{"title":"A\nb"}`, `{"title":"A","template":"none"}`} {
		assertError(t, w.ask(bobAsks, "POST", "/v1/folder/notebooks", body), http.StatusBadRequest, "invalid_request")
	}
	if len(notes.made) != made {
		t.Error("a refused title made a notebook")
	}
}

// The name of a notebook that this server finds taken is never used again, and two requests at once get two.
func TestANewNotebookTakesAFreeName(t *testing.T) {
	w, notes := newNotesWorld(t)
	tries := 0
	notes.making = func(string, bool) error {
		if tries++; tries < 3 {
			return restjobs.ErrNotebookExists
		}
		return nil
	}
	if name := w.made(bobAsks, "Garden"); tries != 3 || notes.made[0] != name {
		t.Errorf("%q after %d tries", name, tries)
	}
	notes.making = nil
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() { w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"Garden"}`) })
	}
	all.Wait()
	names := map[string]bool{}
	for _, name := range notes.made {
		names[name] = true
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
	notes.making = func(string, bool) error { w.limit("alice"); return nil }
	w.opensOnlyFor(w.made(bobAsks, "First"), "bob", "admin")
	notes.making = func(name string, limited bool) error {
		if !limited {
			t.Errorf("%s was made before its access", name)
		}
		return nil
	}
	w.opensOnlyFor(w.made(bobAsks, limitedNotebook), "bob", "admin")
	accounts := w.made(adminAsks, "Accounts")
	w.opensOnlyFor(accounts, "admin")
	access, err := w.store.ProjectAccess(t.Context())
	w.check(err)
	if project := access.Projects[accounts]; len(project.Members) != 0 || project.ChangedBy != "admin" {
		t.Errorf("the admin's notebook = %+v", project)
	}
	notes.making = nil
	w.limitedTo(ActingAgent{}, func() { w.opensOnlyFor(w.made(bobAsks, "By an agent"), "bob", "admin") })

	made := len(notes.made)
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
	notes.making = func(_ string, limited bool) error {
		if limited {
			return errors.New("who may open it could not be stored")
		}
		return nil
	}
	assertError(t, w.ask(bobAsks, "POST", "/v1/folder/notebooks", `{"title":"No"}`), http.StatusInternalServerError, "notebook_failed")
	if len(notes.made) != made {
		t.Error("a refused request made a notebook")
	}
	notes.making = func(string, bool) error { return errors.New("the database is away") }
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

// withoutNotebooks is a server whose Worker never came and whose database has no notebook yet.
func withoutNotebooks(t *testing.T) *leakWorld {
	w, notes := newLeakWorld(t), newMemoryNotes(nil)
	notes.titles = map[string]string{}
	w.handler.keepNotebooksIn(notes)
	w.handler.folders = newFolderRegistry(time.Now)
	w.handler.manager = workerSessions{w.store, nil}
	return w
}

func TestTheFirstNotebookNeedsNoWorker(t *testing.T) {
	w := withoutNotebooks(t)
	if body := strings.TrimSpace(w.notebooks(bobAsks, "")); body != `{"notebooks":[]}` {
		t.Errorf("notebooks = %s", body)
	}
	name := w.made(bobAsks, "Garden")
	if body := w.notebooks(bobAsks, ""); !strings.Contains(body, name) {
		t.Errorf("notebooks = %s", body)
	}
	all, folder, _, err := w.handler.ProjectNames(restserver.Principal{ID: "bob", Role: "submitter"})
	if err != nil || !strings.Contains(strings.Join(all, " "), name) || strings.Join(folder, " ") != name {
		t.Errorf("session names = %v %v %v", all, folder, err)
	}
}

// A server whose Worker is away does not know whether it has folders, and says so.
func TestAnAwayWorkerMayHaveFolderNotebooks(t *testing.T) {
	w := withoutNotebooks(t)
	w.handler.manager = workerSessions{w.store, make([]restjobs.WorkerSessionSummary, 1)}
	assertError(t, w.ask(bobAsks, "GET", "/v1/folder/notebooks", ""), http.StatusServiceUnavailable, "folder_unavailable")
	name := w.made(bobAsks, "Garden")
	if body := w.notebooks(bobAsks, ""); !strings.Contains(body, name) {
		t.Errorf("notebooks = %s", body)
	}
}
