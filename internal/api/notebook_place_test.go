package restapi

import (
	"context"
	"encoding/json"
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
	w, worker := newLeakWorld(t), &createWorker{}
	defer serveNotebookWorker(w.handler, worker.answer)()
	shared, empty := w.group(aliceHere, "Plan", "widget"), w.group(aliceHere, "Empty")
	// It leaves the project of an older notebook with this name, which was deleted on disk.
	w.check(w.store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		return tx.PlaceFolder(ctx, "garden-2", empty, true)
	}))

	if name, placed := w.madeIn(bobHere, "Garden", shared); name != "garden-2" || !placed || !w.holds(shared, name) {
		t.Errorf("%s placed %t", name, placed)
	}
	w.wantSees(danaHere, "Plan: widget(main) garden-2")
	// The first folder of an empty project is not its main folder until somebody says so.
	if name, placed := w.madeIn(aliceHere, "Shed", empty); !placed || !w.holds(empty, name) {
		t.Errorf("%s placed %t", name, placed)
	}
	w.wantSees(danaHere, "Plan: widget(main) garden-2")
	w.wantSees(aliceHere, "Empty*: shed-2", "Plan*: widget(main) garden-2")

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
	w.wantSees(bobHere, "Plan: widget(main) garden-2 "+name)
}

func TestAHiddenProjectTakesNoNewNotebook(t *testing.T) {
	w, worker := newLeakWorld(t), &createWorker{}
	defer serveNotebookWorker(w.handler, worker.answer)()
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
	if len(worker.made) != 0 || len(now.Projects) != len(access.Projects) {
		t.Errorf("a refused notebook left something: the Worker made %+v, access %+v", worker.made, now)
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
			w := newLeakWorld(t)
			worker := &createWorker{}
			defer serveNotebookWorker(w.handler, worker.answer)()
			project := w.group(aliceHere, "Plan", limitedProject)
			worker.making = func() { during(w, project) }
			made, placed := w.madeIn(bobHere, "Garden", project)
			w.store.failGroups.Store(false)
			if placed || w.holds(project, made) || len(worker.made) != 1 {
				t.Errorf("placed %t, made %+v", placed, worker.made)
			}
			w.must(bobHere, "GET", notebooksPath+"/"+made+"/pages", "")
			// The way to try again is to move it there, which makes nothing.
			if name == "the store is away" {
				w.must(bobHere, "PUT", "/v1/project-folders/"+made, moveBody(project, ""))
				if !w.holds(project, made) || len(worker.made) != 1 {
					t.Errorf("the second try made %+v", worker.made)
				}
			}
		})
	}
}

// An old Worker refuses before anything is made. The same request, with the same key, works once it is updated.
func TestARepeatedNotebookIsPutInItsProject(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(aliceHere, "Plan", "widget")
	w.limit("alice")
	ask := func() *httptest.ResponseRecorder {
		return w.askWith(bobHere, "POST", notebooksPath, notebookIn("Garden", project), "one-key", 1)
	}
	notebookWorkerSync(w.handler)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() { answered <- ask() }()
	call := awaitNotebookCall(t, w.handler)
	notebookWorkerSync(w.handler, notebookResultDTO{ID: call.ID, Code: "invalid", Message: notebookKindUnknownMessage})
	assertError(t, <-answered, http.StatusConflict, "worker_outdated")

	worker := &createWorker{}
	defer serveNotebookWorker(w.handler, worker.answer)()
	response := ask()
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"placed":true`) || len(worker.made) != 1 || !w.holds(project, worker.made[0].Notebook) {
		t.Errorf("answer = %d %s, made %+v", response.Code, response.Body, worker.made)
	}
}

// The store decides who sees a project while the notebook is put in it, so PostgreSQL answers these too.
func TestPostgresNewNotebookInAProject(t *testing.T) {
	t.Run("placed", TestANewNotebookIsPutInItsProject)
	t.Run("hidden", TestAHiddenProjectTakesNoNewNotebook)
	t.Run("not placed", TestANewNotebookThatCouldNotBePlaced)
	t.Run("repeated", TestARepeatedNotebookIsPutInItsProject)
}
