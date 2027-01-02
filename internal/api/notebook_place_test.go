package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const notebooksPath = "/v1/folder/notebooks"

func notebookIn(title, project string) string {
	return `{"title":"` + title + `","project":"` + project + `"}`
}

// madeIn makes a notebook in a project. It returns its folder name and whether the answer says that it is in there.
func (w *leakWorld) madeIn(caller leakCaller, title, project string) (string, bool) {
	w.t.Helper()
	var made struct {
		Name, Title string
		Placed      *bool
	}
	response := w.ask(caller, "POST", notebooksPath, notebookIn(title, project))
	if response.Code != http.StatusCreated {
		w.t.Fatalf("answer = %d %s", response.Code, response.Body)
	}
	w.check(json.Unmarshal(response.Body.Bytes(), &made))
	if made.Name == "" || made.Title != title || made.Placed == nil {
		w.t.Fatalf("answer = %s", response.Body)
	}
	return made.Name, *made.Placed
}

func (w *leakWorld) holds(project, folder string) bool {
	w.t.Helper()
	_, groups, err := w.store.StoredProjectGroups(w.t.Context())
	w.check(err)
	return slices.ContainsFunc(groups, func(group restjobs.ProjectGroup) bool {
		return group.ID == project && slices.Contains(group.Folders, folder) && group.Main != folder
	})
}

func TestANewNotebookIsPutInItsProject(t *testing.T) {
	w, notes := newNotesWorld(t)
	shared, empty := w.group(aliceHere, "Plan", "widget"), w.group(aliceHere, "Empty")
	// It leaves the project of an older notebook with this name, which was deleted.
	notes.making = func(name string, _ bool) error {
		notes.making = nil
		return w.store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
			return tx.PlaceFolder(ctx, name, empty, true)
		})
	}

	garden, placed := w.madeIn(bobHere, "Garden", shared)
	if !placed || !w.holds(shared, garden) {
		t.Errorf("%s placed %t", garden, placed)
	}
	w.wantSees(danaHere, "Plan: widget(main) "+garden)
	// The first folder of an empty project is not its main folder until somebody says so.
	shed, placed := w.madeIn(aliceHere, "Shed", empty)
	if !placed || !w.holds(empty, shed) {
		t.Errorf("%s placed %t", shed, placed)
	}
	w.wantSees(danaHere, "Plan: widget(main) "+garden)
	w.wantSees(aliceHere, "Empty*: "+shed, "Plan*: widget(main) "+garden)

	// Once something is limited, the notebook is its maker's. The others see the project as before.
	w.limit("alice")
	before := w.must(danaHere, "GET", groupsPath, "").Body.String()
	name, placed := w.madeIn(bobHere, "Private", shared)
	if !placed || !w.holds(shared, name) {
		t.Errorf("%s placed %t", name, placed)
	}
	w.opensOnlyFor(name, "bob", "admin")
	if after := w.must(danaHere, "GET", groupsPath, "").Body.String(); after != before {
		t.Errorf("dana's projects changed from %s to %s", before, after)
	}
	w.wantSees(bobHere, "Plan: widget(main) "+garden+" "+name)
}

func TestAHiddenProjectTakesNoNewNotebook(t *testing.T) {
	w, notes := newNotesWorld(t)
	hidden, gone := w.group(aliceHere, leakMarker, limitedProject), w.group(aliceHere, "Gone")
	w.must(aliceHere, "DELETE", groupsPath+"/"+gone, "")
	w.limit("alice")
	access, err := w.store.ProjectAccess(t.Context())
	w.check(err)
	refused := func(caller leakCaller, project string) string {
		t.Helper()
		response := w.ask(caller, "POST", notebooksPath, notebookIn("Garden", project))
		assertError(t, response, http.StatusNotFound, "not_found")
		return response.Body.String()
	}
	want := refused(bobHere, unknownID)
	for _, project := range []string{hidden, gone, ""} {
		if got := refused(bobHere, project); got != want {
			t.Errorf("%q answers %s, want %s", project, got, want)
		}
	}
	// An API token has no projects, so its answer is that of every other address of them.
	for _, person := range []string{"admin", "alice"} {
		refused(leakCaller{person, false}, hidden)
	}
	for _, body := range []string{`{"title":"Garden","project":7}`, `{"title":"Garden","project":["` + hidden + `"]}`} {
		assertError(t, w.ask(aliceHere, "POST", notebooksPath, body), http.StatusBadRequest, "invalid_request")
	}
	w.store.failGroups.Store(true)
	assertError(t, w.ask(aliceHere, "POST", notebooksPath, notebookIn("Garden", hidden)), http.StatusServiceUnavailable, "projects_unavailable")
	w.store.failGroups.Store(false)
	now, err := w.store.ProjectAccess(t.Context())
	w.check(err)
	if len(notes.made) != 0 || len(now.Projects) != len(access.Projects) {
		t.Errorf("a refused notebook left something: %q, access %+v", notes.made, now)
	}
}

// The notebook is there whatever happens to its project, so the answer is a success that says it stands alone.
func TestANewNotebookThatCouldNotBePlaced(t *testing.T) {
	for name, during := range map[string]func(w *leakWorld, project string){
		"the project is deleted": func(w *leakWorld, project string) { w.must(aliceHere, "DELETE", groupsPath+"/"+project, "") },
		"the project is hidden":  func(w *leakWorld, _ string) { w.limit("alice") },
		"the store is away":      func(w *leakWorld, _ string) { w.store.failGroups.Store(true) },
	} {
		t.Run(name, func(t *testing.T) {
			w, notes := newNotesWorld(t)
			project := w.group(aliceHere, "Plan", limitedProject)
			notes.making = func(string, bool) error { during(w, project); return nil }
			made, placed := w.madeIn(bobHere, "Garden", project)
			w.store.failGroups.Store(false)
			if placed || w.holds(project, made) || len(notes.made) != 1 {
				t.Errorf("placed %t, made %q", placed, notes.made)
			}
			w.must(bobHere, "GET", notebooksPath+"/"+made+"/pages", "")
			// The way to try again is to move it there, which makes nothing.
			if name == "the store is away" {
				w.must(bobHere, "PUT", "/v1/project-folders/"+made, moveBody(project, ""))
				if !w.holds(project, made) || len(notes.made) != 1 {
					t.Errorf("the second try made %q", notes.made)
				}
			}
		})
	}
}

// A request that failed made nothing. Sent again with its key it makes one notebook.
func TestARepeatedNotebookIsPutInItsProject(t *testing.T) {
	w, notes := newNotesWorld(t)
	project := w.group(aliceHere, "Plan", "widget")
	w.limit("alice")
	ask := func() *httptest.ResponseRecorder {
		return w.askWith(bobHere, "POST", notebooksPath, notebookIn("Garden", project), "one-key", 1)
	}
	notes.making = func(string, bool) error { return errors.New("the database is away") }
	if response := ask(); response.Code < 500 {
		t.Errorf("without the database = %d %s", response.Code, response.Body)
	}
	notes.making = nil
	response := ask()
	var made notebookSummary
	w.check(json.Unmarshal(response.Body.Bytes(), &made))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"placed":true`) || len(notes.made) != 1 || !w.holds(project, made.Name) {
		t.Errorf("answer = %d %s, made %q", response.Code, response.Body, notes.made)
	}
}

// The store decides who sees a project while the notebook is put in it, so PostgreSQL answers these too.
func TestPostgresNewNotebookInAProject(t *testing.T) {
	t.Run("placed", TestANewNotebookIsPutInItsProject)
	t.Run("hidden", TestAHiddenProjectTakesNoNewNotebook)
	t.Run("not placed", TestANewNotebookThatCouldNotBePlaced)
	t.Run("repeated", TestARepeatedNotebookIsPutInItsProject)
}
