package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// peopleStore can fail to forget who could open a project.
type peopleStore struct {
	*leakStore
	failRemove atomic.Bool
}

func (s *peopleStore) RemoveProjectAccess(ctx context.Context, alias, actor string) error {
	if s.failRemove.Load() {
		return errors.New("the database is away")
	}
	return s.leakStore.RemoveProjectAccess(ctx, alias, actor)
}

// peopleWorld is a server with a connected GitHub and one Worker that has the sandbox and the projects folder.
type peopleWorld struct {
	*leakWorld
	store *peopleStore
	at    time.Time
}

var dashboardAdminCaller = leakCaller{"admin", true}

func newPeopleWorld(t *testing.T) *peopleWorld {
	t.Helper()
	base := newLeakWorld(t)
	w := &peopleWorld{leakWorld: base, store: &peopleStore{leakStore: base.store}, at: time.Now()}
	w.handler.manager = w.store
	w.handler.now = func() time.Time { return w.at }
	w.handler.folders.now = w.handler.now
	connected := newGitHubTestHandler(t, newFakeGitHub(t).URL)
	w.handler.github, w.handler.gitLinks = connected.github, connected.gitLinks
	w.handler.config.GitHubProjectsRemote = true
	connectGitHub(t, w.handler, githubTestToken)
	w.worker("worker-one", true, true)
	w.reports("worker-one", false)
	return w
}

func (w *peopleWorld) worker(id string, sandboxed, folders bool) {
	w.handler.harness.mu.Lock()
	defer w.handler.harness.mu.Unlock()
	w.handler.recordSandboxedLocked(id, sandboxed, folders, nil)
}

func (w *peopleWorld) reports(id string, truncated bool, names ...string) {
	request := folderSyncRequest{WorkerID: id, BootID: "boot", Truncated: truncated}
	for _, name := range names {
		request.Projects = append(request.Projects, FolderProject{Name: name, State: "ready", Versioned: true})
	}
	w.handler.folders.sync(request)
}

func (w *peopleWorld) read() ProjectPeopleResponse {
	w.t.Helper()
	var answer ProjectPeopleResponse
	w.check(json.Unmarshal(w.must(dashboardAdminCaller, "GET", "/v1/projects/access", "").Body.Bytes(), &answer))
	return answer
}

func (w *peopleWorld) project(alias string) ProjectPeopleView {
	w.t.Helper()
	for _, project := range w.read().Projects {
		if project.Project == alias {
			return project
		}
	}
	w.t.Fatalf("the list has no %s", alias)
	return ProjectPeopleView{}
}

// save sends a change from the revision the list has now, and returns the status and error code.
func (w *peopleWorld) save(alias string, limited bool, members ...string) string {
	w.t.Helper()
	return w.saveFrom(w.project(alias).Revision, alias, limited, members...)
}

func (w *peopleWorld) saveFrom(revision int64, alias string, limited bool, members ...string) string {
	w.t.Helper()
	body, err := json.Marshal(map[string]any{"limited": limited, "members": append([]string{}, members...), "revision": revision})
	w.check(err)
	return routeAnswer(w.ask(dashboardAdminCaller, "PUT", "/v1/projects/"+alias+"/access", string(body)))
}

func (w *peopleWorld) opens(person, alias string) bool {
	w.t.Helper()
	state, err := w.store.leakDatabase.ProjectAccess(context.Background())
	w.check(err)
	return state.CanOpen(alias, person)
}

func (w *peopleWorld) expect(what, got, want string) {
	w.t.Helper()
	if got != want {
		w.t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func TestProjectPeople(t *testing.T)         { runProjectPeople(t) }
func TestPostgresProjectPeople(t *testing.T) { runProjectPeople(t) }

func runProjectPeople(t *testing.T) {
	t.Run("only an admin on the dashboard", func(t *testing.T) {
		w := newPeopleWorld(t)
		body := `{"limited":true,"members":["dana"],"revision":0}`
		for caller, want := range map[leakCaller]string{
			{"alice", true}: "404 not_found", {"alice", false}: "404 not_found", {"admin", false}: "404 not_found", signedOut: "401 unauthenticated",
		} {
			w.expect(caller.String()+" reads", routeAnswer(w.ask(caller, "GET", "/v1/projects/access", "")), want)
			w.expect(caller.String()+" writes", routeAnswer(w.ask(caller, "PUT", "/v1/projects/"+limitedProject+"/access", body)), want)
		}
		if project := w.project(limitedProject); project.Limited {
			t.Fatalf("a refused write changed the project: %+v", project)
		}
	})

	t.Run("what the admin sees", func(t *testing.T) {
		w := newPeopleWorld(t)
		answer := w.read()
		var names []string
		for _, project := range answer.Projects {
			names = append(names, project.Project)
			if project.Limited || len(project.Members) != 0 || project.Members == nil {
				t.Errorf("before any limit %+v", project)
			}
		}
		if want := []string{openNotebook, "widget", limitedProject, limitedNotebook}; !slices.Equal(names, want) {
			t.Errorf("projects = %q, want %q", names, want)
		}
		if notebook := w.project(openNotebook); !notebook.Notebook || notebook.Title != "Open notes" {
			t.Errorf("notebook = %+v", notebook)
		}
		if want := (ProjectPersonView{ID: "admin", Name: "Admin", Admin: true}); len(answer.People) != 4 || answer.People[0] != want {
			t.Errorf("people = %+v, want the admin first", answer.People)
		}
		if !answer.Limiting.Offered || answer.Limiting.Reason != "" {
			t.Errorf("limiting = %+v", answer.Limiting)
		}
	})

	t.Run("when limiting is offered", func(t *testing.T) {
		w := newPeopleWorld(t)
		reason := func(when, want string) {
			t.Helper()
			if got := w.read().Limiting; got.Reason != want || got.Offered != (want == "") {
				t.Errorf("%s: %+v, want %q", when, got, want)
			}
			if want != "" {
				w.expect(when+": a limit", w.save("widget", true, "alice"), "409 limiting_unavailable")
			}
		}
		reason("one Worker with the sandbox", "")
		w.worker("worker-two", false, false)
		reason("a second Worker without it", limitNeedsSandbox)
		w.at = w.at.Add(workerIsolationLifetime)
		reason("no Worker for a while", limitNeedsWorker)
		w.worker("worker-one", true, true)
		reason("the first Worker is back", "")
		w.handler.config.HelperInProcess = true
		reason("the server runs agents itself", limitNeedsSandbox)
		w.handler.config.HelperInProcess = false
		w.worker("worker-three", true, true)
		reason("a Worker with a folder has not reported", limitNeedsNames)
		w.reports("worker-three", true, "site")
		reason("a Worker left some folders out", limitNeedsNames)
		w.reports("worker-three", false, "site")
		reason("it reported all", "")
		if !w.opens("dana", "widget") {
			t.Error("a refused limit closed a project")
		}
		// A new server that is set up with a folder waits for its first report.
		w.handler.folders.lastKnown, w.handler.folders.configured = map[string]folderReport{}, true
		w.worker("worker-one", true, false)
		w.worker("worker-three", true, false)
		reason("a configured folder nobody reported", limitNeedsNames)
	})

	t.Run("a Worker that cannot run yet counts", func(t *testing.T) {
		w := newPeopleWorld(t)
		body := `{"claim_id":"c","worker_id":"worker-new","boot_id":"b","repositories":["widget"],"execution_ready":false}`
		if claim := remoteRequest(w.handler, "/v1/worker/claims", body, remoteTestSecret); claim.Code != http.StatusNoContent {
			t.Fatalf("claim = %d %s", claim.Code, claim.Body)
		}
		w.expect("limiting", w.read().Limiting.Reason, limitNeedsSandbox)
	})

	t.Run("the first limit keeps every known project open", func(t *testing.T) {
		w := newPeopleWorld(t)
		if response := addGitHubProject(w.handler, "octo/gadgets"); response.Code != http.StatusCreated {
			t.Fatalf("add = %d %s", response.Code, response.Body)
		}
		if response := githubCall(w.handler, "DELETE", "/v1/github", ""); response.Code != http.StatusOK {
			t.Fatalf("disconnect = %d %s", response.Code, response.Body)
		}
		w.reports("worker-two", false, "away")
		w.at = w.at.Add(time.Hour) // worker-two and its folder are offline now.
		w.worker("worker-one", true, true)
		w.reports("worker-one", false, openNotebook)
		if err := w.store.SetProjectCheckPreset("old-site", "none"); err != nil { // Only stored settings name it.
			t.Fatal(err)
		}
		w.check(w.store.SaveLivePageState("old-notes", "plan.md", 0, json.RawMessage(`{}`)))
		w.expect("the first limit", w.save("widget", true, "alice"), "200")
		for _, alias := range []string{"away", "gadgets", openNotebook, "old-site", "old-notes", limitedProject} {
			if !w.opens("dana", alias) {
				t.Errorf("the first limit closed %s", alias)
			}
		}
		if w.opens("dana", "widget") || !w.opens("alice", "widget") {
			t.Error("the limited project is not open to alice only")
		}
		if project := w.project("away"); project.Limited {
			t.Errorf("the offline project = %+v", project)
		}
		// A project that appears later starts closed to all but the admin.
		w.reports("worker-one", false, openNotebook, "brand-new")
		if project := w.project("brand-new"); !project.Limited || len(project.Members) != 0 || project.Revision != 0 {
			t.Errorf("a new project = %+v", project)
		}
		w.expect("open the new project", w.save("brand-new", false), "200")
		if !w.opens("dana", "brand-new") {
			t.Error("the opened project stayed closed")
		}
	})

	t.Run("members and revisions", func(t *testing.T) {
		w := newPeopleWorld(t)
		w.expect("someone without an account", w.save("widget", true, "eve"), "400 unknown_person")
		w.handler.config.People = append(w.handler.config.People, Person{ID: "off", Name: "Off", Role: "submitter"})
		w.expect("someone switched off", w.save("widget", true, "off"), "400 unknown_person")
		w.expect("a limit", w.save("widget", true, "admin", "alice", "alice"), "200")
		project := w.project("widget")
		if !project.Limited || !slices.Equal(project.Members, []string{"alice"}) {
			t.Fatalf("project = %+v, want alice and never the admin", project)
		}
		w.expect("the same revision again", w.saveFrom(project.Revision-1, "widget", true, "alice", "bob"), "409 revision_conflict")
		if w.opens("bob", "widget") {
			t.Error("an old page let bob in")
		}
		w.expect("the new revision", w.save("widget", true, "alice", "bob"), "200")
		w.expect("a project nobody knows", w.saveFrom(0, "ghost", true), "404 not_found")
		for name, body := range map[string]string{
			"no revision":           `{"limited":true,"members":[]}`,
			"no choice":             `{"members":[],"revision":0}`,
			"open with members":     `{"limited":false,"members":["bob"],"revision":0}`,
			"a revision below zero": `{"limited":true,"members":[],"revision":-1}`,
			"an unknown field":      `{"limited":true,"members":[],"revision":0,"force":true}`,
		} {
			w.expect(name, routeAnswer(w.ask(dashboardAdminCaller, "PUT", "/v1/projects/widget/access", body)), "400 invalid_request")
		}
		// alice loses her account. She stays a member until an admin takes her out.
		w.handler.config.People = slices.DeleteFunc(w.handler.config.People, func(person Person) bool { return person.ID == "alice" })
		if !slices.Contains(w.read().People, ProjectPersonView{ID: "alice", Name: "alice", Off: true}) {
			t.Errorf("people = %+v, want alice marked", w.read().People)
		}
		w.expect("take bob out", w.save("widget", true, "alice"), "200")
		w.expect("take alice out", w.save("widget", true), "200")
		w.expect("let alice in again", w.save("widget", true, "alice"), "400 unknown_person")
	})

	t.Run("without the sandbox a limited project only opens further to nobody", func(t *testing.T) {
		w := newPeopleWorld(t)
		w.expect("a limit", w.save("widget", true, "alice", "bob"), "200")
		w.expect("another limit", w.save(limitedProject, true, "alice"), "200")
		w.worker("worker-two", false, false)
		w.expect("let dana in", w.save("widget", true, "alice", "bob", "dana"), "409 limiting_unavailable")
		w.expect("swap bob for dana", w.save("widget", true, "alice", "dana"), "409 limiting_unavailable")
		w.expect("take bob out", w.save("widget", true, "alice"), "200")
		w.expect("open it", w.save("widget", false), "200")
		w.expect("limit it again", w.save("widget", true, "alice"), "409 limiting_unavailable")
		if !w.opens("dana", "widget") || w.opens("bob", limitedProject) {
			t.Error("the wrong project opened")
		}
	})

	t.Run("a folder no Worker told about since the start", func(t *testing.T) {
		w := newPeopleWorld(t)
		w.reports("worker-one", false, "site")
		w.expect("a limit", w.save("site", true, "alice", "bob"), "200")
		w.handler.folders = newFolderRegistry(w.handler.now)
		w.expect("take bob out", w.save("site", true, "alice"), "200")
		if w.opens("bob", "site") || !w.opens("alice", "site") {
			t.Error("the members did not change")
		}
	})

	t.Run("the access cannot be read", func(t *testing.T) {
		w := newPeopleWorld(t)
		w.store.fail.Store(true)
		w.expect("the list", routeAnswer(w.ask(dashboardAdminCaller, "GET", "/v1/projects/access", "")), "503 projects_unavailable")
		w.expect("a change", w.saveFrom(0, "widget", true, "alice"), "503 projects_unavailable")
	})

	t.Run("a removed and added name starts closed", func(t *testing.T) {
		w := newPeopleWorld(t)
		add := map[string]func() int{
			"gadgets": func() int { return addGitHubProject(w.handler, "octo/gadgets").Code },
			"site":    func() int { return addGitLink(w.handler, "https://gitlab.com/group/site").Code },
		}
		remove := map[string]string{"gadgets": "/v1/github/projects/gadgets", "site": "/v1/git/projects/site"}
		for alias, create := range add {
			if code := create(); code != http.StatusCreated {
				t.Fatalf("add %s = %d", alias, code)
			}
		}
		w.expect("the first limit", w.save("widget", true, "alice"), "200")
		w.expect("a limit", w.save("site", true, "bob"), "200")
		for alias, person := range map[string]string{"gadgets": "dana", "site": "bob"} {
			if !w.opens(person, alias) {
				t.Fatalf("%s cannot open %s", person, alias)
			}
			// A failure keeps the project, and its people as they were.
			w.store.failRemove.Store(true)
			w.expect("remove "+alias+" while the store is away", routeAnswer(w.ask(dashboardAdminCaller, "DELETE", remove[alias], "")), "503 projects_unavailable")
			if !w.opens(person, alias) || w.project(alias).Project != alias {
				t.Errorf("%s is gone after a failed removal", alias)
			}
			w.store.failRemove.Store(false)
			w.must(dashboardAdminCaller, "DELETE", remove[alias], "")
			if w.opens(person, alias) {
				t.Errorf("%s can open the removed %s", person, alias)
			}
			if names := fmt.Sprint(w.read().Projects); strings.Contains(names, alias) {
				t.Errorf("the list still has %s: %s", alias, names)
			}
			if code := add[alias](); code != http.StatusCreated {
				t.Fatalf("add %s again = %d", alias, code)
			}
			if project := w.project(alias); !project.Limited || len(project.Members) != 0 || w.opens(person, alias) {
				t.Errorf("%s again = %+v, want only the admin", alias, project)
			}
		}
	})

	t.Run("a project that cannot be removed is closed", func(t *testing.T) {
		w := newPeopleWorld(t)
		addGitLink(w.handler, "https://gitlab.com/group/site")
		w.expect("the first limit", w.save("widget", true, "alice"), "200")
		path := w.handler.gitLinks.path
		w.handler.gitLinks.path = path + "/missing/file"
		w.expect("remove", routeAnswer(w.ask(dashboardAdminCaller, "DELETE", "/v1/git/projects/site", "")), "500 git_links_save_failed")
		if w.opens("dana", "site") {
			t.Error("the project a removal failed on is open")
		}
		w.expect("open it again", w.save("site", false), "200")
	})

	t.Run("a name with old work starts closed when it is added", func(t *testing.T) {
		w := newPeopleWorld(t)
		// An old ticket names site, so the first limit keeps that name open.
		w.run("bob", "site", "Old work")
		w.expect("the first limit", w.save("widget", true, "alice"), "200")
		if !w.opens("dana", "site") {
			t.Fatal("the first limit closed old work")
		}
		w.store.failRemove.Store(true)
		if response := addGitLink(w.handler, "https://gitlab.com/group/site"); response.Code != http.StatusServiceUnavailable {
			t.Errorf("add while the store is away = %d %s", response.Code, response.Body)
		}
		if len(w.handler.gitLinks.list()) != 0 {
			t.Error("a project was added with the people of an old one")
		}
		w.store.failRemove.Store(false)
		addGitLink(w.handler, "https://gitlab.com/group/site")
		if project := w.project("site"); !project.Limited || w.opens("dana", "site") {
			t.Errorf("the added project = %+v, want only the admin", project)
		}
	})

	t.Run("a new folder", func(t *testing.T) {
		w := newPeopleWorld(t)
		w.run("bob", "site", "Old work")
		w.expect("the first limit", w.save("widget", true, "alice"), "200")
		create := func(name string) string {
			return routeAnswer(w.ask(dashboardAdminCaller, "POST", "/v1/folder/projects/new", `{"name":"`+name+`"}`))
		}
		w.store.failRemove.Store(true)
		w.expect("while the store is away", create("site"), "503 projects_unavailable")
		w.store.failRemove.Store(false)
		w.expect("a new folder", create("site"), "202")
		if w.opens("dana", "site") {
			t.Error("a new folder is open to the people of old work")
		}
		// The Worker refuses a folder that is there, so its people stay.
		create(openNotebook)
		if !w.opens("dana", openNotebook) {
			t.Error("asking for a folder that is there closed it")
		}
	})
}

func TestProjectPeopleNeedsStorage(t *testing.T) {
	handler := newPrincipalTestHandlerWithPeople(t, newTestManager(t, managerConfig(4, 8, 8)), ownerTestPeople)
	handler.config.DashboardOperatorID = "admin"
	handler.harness.mu.Lock()
	handler.recordSandboxedLocked("worker", true, false, nil)
	handler.harness.mu.Unlock()
	w := &peopleWorld{leakWorld: &leakWorld{t: t, handler: handler}}
	if got := w.read().Limiting; got.Offered || got.Reason != limitNeedsStorage {
		t.Errorf("limiting = %+v", got)
	}
	w.expect("a limit", w.save("widget", true), "409 limiting_unavailable")
	w.expect("open", w.save("widget", false), "200")
}

// Folder names that cannot be a project, and names another project uses, are left out.
func TestKnownFolders(t *testing.T) {
	registry := newFolderRegistry(time.Now)
	registry.sync(folderSyncRequest{WorkerID: "one", Projects: []FolderProject{{Name: "site", State: "ready"}, {Name: "Bad Name", State: "rename"}}})
	registry.sync(folderSyncRequest{WorkerID: "two", Projects: []FolderProject{{Name: "site", State: "ready"}, {Name: "notes", State: "ready", Kind: projectsfolder.NotebookKind}}})
	registry.sync(folderSyncRequest{WorkerID: "one", Projects: []FolderProject{{Name: "blog", State: "ready"}}})
	known, complete := registry.known([]string{"one", "two"})
	var names []string
	for _, project := range known {
		names = append(names, project.Name)
	}
	slices.Sort(names)
	if want := []string{"blog", "notes", "site"}; !slices.Equal(names, want) || !complete {
		t.Errorf("known = %q %v, want %q", names, complete, want)
	}
	if _, complete := registry.known([]string{"three"}); complete {
		t.Error("a Worker that did not report is not missing")
	}
}
