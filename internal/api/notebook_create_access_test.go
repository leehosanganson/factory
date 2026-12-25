package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// createWorker makes notebooks like the Worker, which numbers the names it picks itself.
type createWorker struct {
	made []notebookOpDeliver
	// making runs while the Worker makes a notebook.
	making func()
}

func (f *createWorker) answer(op notebookOpDeliver) (any, bool) {
	var args struct{ Title string }
	_ = json.Unmarshal(op.Args, &args)
	switch op.Kind {
	case "create":
		op.Notebook = strings.ToLower(args.Title) + "-2"
	case "create_named":
	default:
		return map[string]any{"pages": []any{}}, true
	}
	f.made = append(f.made, op)
	if f.making != nil {
		f.making()
	}
	return map[string]string{"name": op.Notebook, "title": args.Title}, true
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

// Once a project is limited, a new notebook is its maker's, and its name does not tell that a hidden one has the title.
func TestANewNotebookIsItsMakers(t *testing.T) {
	w, worker := newLeakWorld(t), &createWorker{}
	defer serveNotebookWorker(w.handler, worker.answer)()
	bob, alice, admin := leakCaller{"bob", true}, leakCaller{"alice", true}, leakCaller{"admin", true}

	// An older notebook of the same name was deleted on disk, which told nobody. The new one is not in its project.
	w.check(w.store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		id, err := tx.Create(ctx, "Old garden", "")
		_, placed := tx.PlaceCards(ctx, restjobs.FolderCanvas("garden-2"), []restjobs.CanvasPlace{{Folder: "garden-2", Item: "page:Old.md"}}, nil)
		return errors.Join(err, placed, tx.PlaceFolder(ctx, "garden-2", id, true))
	}))
	if name := w.made(bob, "Garden"); name != "garden-2" || worker.made[0].Kind != "create" || string(worker.made[0].Args) != `{"template":"blank","title":"Garden"}` {
		t.Errorf("with nothing limited: %q from %+v", name, worker.made[0])
	}
	w.opensOnlyFor("garden-2", "alice", "bob", "dana", "admin")
	if _, groups, err := w.store.StoredProjectGroups(t.Context()); err != nil || len(groups) != 1 || len(groups[0].Folders) != 0 {
		t.Errorf("projects = %+v, %v, want the new notebook in none", groups, err)
	}
	w.wantCanvas(bob, folderCanvas("garden-2")) // And it does not show the pages the older one had.
	if access, err := w.store.ProjectAccess(context.Background()); err != nil || !access.AllOpen {
		t.Errorf("a new notebook limited the projects: %+v, %v", access, err)
	}

	w.limit("alice")
	for _, test := range []struct {
		maker       leakCaller
		title, name string
		open        []string
	}{
		{bob, limitedNotebook, limitedNotebook, []string{"bob", "admin"}},
		{bob, "Nobody has this", "nobody-has-this", []string{"bob", "admin"}},
		{alice, strings.Repeat("Long ", 12), "long-long-long-long-long-long-lo", []string{"alice", "admin"}},
		{admin, "Accounts", "accounts", []string{"admin"}},
	} {
		name := w.made(test.maker, test.title)
		if !regexp.MustCompile(`^` + test.name + `-[a-z2-7]{6}$`).MatchString(name) {
			t.Errorf("%q is called %q", test.title, name)
		}
		w.opensOnlyFor(name, test.open...)
	}
	access, err := w.store.ProjectAccess(context.Background())
	w.check(err)
	for name, project := range access.Projects {
		if strings.HasPrefix(name, "accounts-") && (len(project.Members) != 0 || project.ChangedBy != "admin") {
			t.Errorf("the admin's notebook = %+v", project)
		}
	}
}

// The first project is limited while the Worker makes a notebook that was asked for before.
func TestANotebookMadeDuringTheFirstLimitIsItsMakers(t *testing.T) {
	w := newLeakWorld(t)
	worker := &createWorker{making: func() { w.limit("alice") }}
	defer serveNotebookWorker(w.handler, worker.answer)()
	w.opensOnlyFor(w.made(leakCaller{"bob", true}, "Garden"), "bob", "admin")
}

// lockedAccessStore reads who may open the projects but cannot change it.
type lockedAccessStore struct{ *leakStore }

func (lockedAccessStore) SetProjectAccess(context.Context, restjobs.ProjectAccessChange) (restjobs.ProjectAccess, error) {
	return restjobs.ProjectAccess{}, errors.New("the database is away")
}

func TestNoNotebookIsMadeWithoutItsAccess(t *testing.T) {
	w, worker := newLeakWorld(t), &createWorker{}
	defer serveNotebookWorker(w.handler, worker.answer)()
	refused := func(caller leakCaller) {
		t.Helper()
		assertError(t, w.ask(caller, "POST", "/v1/folder/notebooks", `{"title":"Garden"}`), http.StatusServiceUnavailable, "projects_unavailable")
	}
	w.store.fail.Store(true)
	refused(leakCaller{"bob", true})
	refused(leakCaller{"admin", true})
	w.store.fail.Store(false)
	w.limit("alice")
	w.handler.manager = lockedAccessStore{w.store}
	refused(leakCaller{"bob", true})
	if len(worker.made) != 0 {
		t.Errorf("made %+v", worker.made)
	}
}

// An old Worker would pick the numbered name itself, so it is asked in a way it refuses.
func TestAnOldWorkerIsUpdatedBeforeItAddsANotebook(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("alice")
	notebookWorkerSync(w.handler)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- w.ask(leakCaller{"bob", true}, "POST", "/v1/folder/notebooks", `{"title":"Garden"}`)
	}()
	call := awaitNotebookCall(t, w.handler)
	if call.Kind == "create" {
		t.Error("an old Worker would have made it")
	}
	notebookWorkerSync(w.handler, notebookResultDTO{ID: call.ID, Code: "invalid", Message: notebookKindUnknownMessage})
	response := <-answered
	assertError(t, response, http.StatusConflict, "worker_outdated")
	if !strings.Contains(response.Body.String(), createOutdatedMessage) {
		t.Errorf("answer = %s", response.Body)
	}
}
