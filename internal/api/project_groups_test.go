package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const groupsPath = "/v1/project-groups"

// group makes a project of the caller. The first folder is its main folder.
func (w *leakWorld) group(caller leakCaller, name string, folders ...string) string {
	w.t.Helper()
	body := map[string]string{"name": name}
	if len(folders) > 0 {
		body["folder"] = folders[0]
	}
	encoded, err := json.Marshal(body)
	w.check(err)
	var made projectGroupView
	w.check(json.Unmarshal(w.must(caller, "POST", groupsPath, string(encoded)).Body.Bytes(), &made))
	for _, alias := range folders[min(1, len(folders)):] {
		w.must(caller, "PUT", "/v1/project-folders/"+alias, moveBody(made.ID, ""))
	}
	return made.ID
}

func moveBody(target, from string) string {
	id := func(id string) string {
		if id == "" {
			return "null"
		}
		return `"` + id + `"`
	}
	return `{"project":` + id(target) + `,"from":` + id(from) + `}`
}

// sees are the projects of the list, as "name: folder folder", with * for one the caller manages.
func (w *leakWorld) sees(caller leakCaller) []string {
	w.t.Helper()
	var list projectGroupsResponse
	w.check(json.Unmarshal(w.must(caller, "GET", groupsPath, "").Body.Bytes(), &list))
	if !list.Editable {
		w.t.Fatal("the list says that nothing can be changed")
	}
	rows := []string{}
	for _, project := range list.Projects {
		row := project.Name + ":"
		if project.CanManage {
			row = project.Name + "*:"
		}
		for _, alias := range project.Folders {
			if project.Main != nil && *project.Main == alias {
				alias += "(main)"
			}
			row += " " + alias
		}
		rows = append(rows, row)
	}
	return rows
}

func (w *leakWorld) wantSees(caller leakCaller, want ...string) {
	w.t.Helper()
	if got := w.sees(caller); !slices.Equal(got, append([]string{}, want...)) {
		w.t.Errorf("%s sees %q, want %q", caller, got, want)
	}
}

// addNotebooks tells the server about open notebooks besides those of newLeakWorld.
func (w *leakWorld) addNotebooks(names ...string) {
	var notebooks []FolderProject
	for _, name := range append([]string{limitedNotebook, openNotebook}, names...) {
		notebooks = append(notebooks, FolderProject{Name: name, State: "ready", Versioned: true, Kind: projectsfolder.NotebookKind, Title: name})
	}
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", WebResearch: true, NotebookSources: true, Projects: notebooks})
}

// limitKeeping is limit where the server also knows other open folders.
func (w *leakWorld) limitKeeping(open []string, members ...string) {
	w.t.Helper()
	_, err := w.store.SetProjectAccess(context.Background(), restjobs.ProjectAccessChange{Alias: "first", Limited: true, KnownAliases: open, ChangedBy: "admin"})
	w.check(err)
	w.limit(members...)
}

var (
	aliceHere = leakCaller{"alice", true}
	bobHere   = leakCaller{"bob", true}
	danaHere  = leakCaller{"dana", true}
	adminHere = leakCaller{"admin", true}
)

// What an outsider reads is, byte for byte, what it was before anything hidden happened: a project with a limited main
// folder, a limited folder in a project they see, a new name of the hidden project, and moves they cannot see.
func TestProjectGroupsOfLimitedFolders(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	open := w.group(aliceHere, "Plan", "widget")
	readers := []leakCaller{danaHere, bobHere}
	list := func(leakCaller) []string { return []string{groupsPath} }
	// The folder's own code is in the list until the folder is limited.
	before := w.read(readers, list)
	for name, body := range before {
		before[name] = regexp.MustCompile(`,\{"folder":"`+limitedProject+`","asset_id":"A-\d+"\}`).ReplaceAllString(body, "")
		if before[name] == body {
			t.Fatalf("%s does not list the folder's code: %s", name, body)
		}
	}

	hidden := w.group(bobHere, leakMarker, limitedProject, openNotebook)
	w.must(aliceHere, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody(open, ""))
	if body := w.must(danaHere, "GET", groupsPath, "").Body.String(); strings.Count(body, leakMarker) < 3 {
		t.Fatalf("dana's list shows no change, so this test shows nothing: %s", body)
	}
	w.limit("alice")
	w.same(w.read(readers, list), before)
	w.wantSees(aliceHere, "Plan*: widget(main) "+limitedNotebook, leakMarker+": "+limitedProject+"(main) "+openNotebook)

	// Naming the hidden folder says nothing either, to someone who may not choose the main folder and would hear that.
	assertError(t, w.ask(danaHere, "PUT", groupsPath+"/"+open, `{"name":"Plan","main":"`+limitedNotebook+`","revision":1}`), http.StatusNotFound, "not_found")

	for _, change := range []struct{ name, method, path, body string }{
		{"a new name", "PUT", groupsPath + "/" + hidden, `{"name":"` + leakMarker + `-2","revision":1}`},
		{"a picture", "PUT", groupsPath + "/" + hidden, `{"name":"` + leakMarker + `-2","picture":"rocket","revision":2}`},
		{"an open folder leaves the hidden project", "PUT", "/v1/project-folders/" + openNotebook, moveBody("", hidden)},
		{"an open folder joins the hidden project", "PUT", "/v1/project-folders/" + openNotebook, moveBody(hidden, "")},
		{"a hidden folder goes to the hidden project", "PUT", "/v1/project-folders/" + limitedNotebook, moveBody(hidden, open)},
		{"a hidden folder leaves", "PUT", "/v1/project-folders/" + limitedNotebook, moveBody("", hidden)},
	} {
		w.must(aliceHere, change.method, change.path, change.body)
		w.same(w.read(readers, list), before)
		if t.Failed() {
			t.Fatalf("after %s", change.name)
		}
	}
	// bob made the hidden project. Once its main folder is gone he would see it as its maker, with its new name.
	w.check(w.store.RemoveProjectAccess(t.Context(), limitedProject, "admin"))
	w.same(w.read(readers, list), before)
	w.must(adminHere, "DELETE", groupsPath+"/"+hidden, "")
	w.same(w.read(readers, list), before)
}

var anyGroupID = regexp.MustCompile(`[0-9a-f]{32}`)

// To an outsider a folder in a hidden project stands alone. Everything they can do with it answers as it does for a
// folder that is in no project, and a folder in a hidden project of someone else is no different.
func TestAFolderInAHiddenProjectMovesLikeOneThatStandsAlone(t *testing.T) {
	const alone = "alone-notes"
	w := newLeakWorld(t)
	w.addNotebooks(alone)
	hidden := w.group(aliceHere, leakMarker, limitedProject, openNotebook)
	w.limitKeeping([]string{alone, openNotebook, "widget"}, "alice")
	mine, other := w.group(danaHere, "Mine", "widget"), w.group(danaHere, "Other")
	folderIn := func(id, alias string) bool {
		_, groups, err := w.store.StoredProjectGroups(t.Context())
		w.check(err)
		return slices.ContainsFunc(groups, func(group restjobs.ProjectGroup) bool { return group.ID == id && slices.Contains(group.Folders, alias) })
	}
	answers := func(alias string) (all []string) {
		folder := "/v1/project-folders/" + alias
		ask := func(method, path, body string) string {
			response := w.ask(danaHere, method, path, body)
			answer := fmt.Sprint(method, " ", path, " ", body, " = ", response.Code, response.Header(), response.Body)
			all = append(all, anyGroupID.ReplaceAllString(strings.ReplaceAll(answer, alias, "{folder}"), "{id}"))
			return response.Body.String()
		}
		ask("GET", groupsPath, "")
		ask("PUT", folder, moveBody("", ""))
		if alias == openNotebook && !folderIn(hidden, alias) {
			t.Error("asking for no change took the folder out of the hidden project")
		}
		ask("PUT", folder, moveBody("", hidden))
		ask("PUT", folder, moveBody(mine, hidden))
		ask("PUT", folder, moveBody(hidden, ""))
		ask("PUT", groupsPath+"/"+mine, `{"name":"Mine","main":"`+alias+`","revision":1}`)
		ask("PUT", folder, moveBody(mine, ""))
		ask("GET", groupsPath, "")
		ask("PUT", folder, moveBody("", ""))
		ask("PUT", folder, moveBody(other, mine))
		ask("PUT", folder, moveBody("", other))
		var made projectGroupView
		w.check(json.Unmarshal([]byte(ask("POST", groupsPath, `{"name":"New","folder":"`+alias+`"}`)), &made))
		ask("POST", groupsPath, `{"name":"Again","folder":"`+alias+`"}`)
		ask("DELETE", groupsPath+"/"+made.ID, "")
		ask("GET", groupsPath, "")
		return all
	}
	inHidden, standsAlone := answers(openNotebook), answers(alone)
	if !reflect.DeepEqual(inHidden, standsAlone) {
		t.Errorf("a folder in a hidden project answers\n%s\n  and one that stands alone\n%s", strings.Join(inHidden, ""), strings.Join(standsAlone, ""))
	}
	for i, code := range []string{"200", "200", "409", "409", "404", "404", "200", "200", "409", "200", "200", "201", "409", "204", "200"} {
		if !strings.Contains(inHidden[i], " = "+code) {
			t.Errorf("answer %d = %s, want %s", i, inHidden[i], code)
		}
	}
	// The one edge that surprises: dana took it out of a project she cannot see.
	w.wantSees(aliceHere, "Mine: widget(main)", leakMarker+"*: "+limitedProject+"(main)")
}

// The main folder stays while the person who moves it sees others in the project. A hidden one does not stop it.
func TestTheMainFolderLeavesLast(t *testing.T) {
	w := newLeakWorld(t)
	w.addNotebooks("a-notes", "b-notes")
	first, second := w.group(danaHere, "First", "a-notes"), w.group(danaHere, "Second", "b-notes")
	w.must(aliceHere, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody(first, ""))
	w.limitKeeping([]string{"a-notes", "b-notes", openNotebook, "widget"}, "alice")
	// Without it dana's project is gone for others, so they may not take it out.
	for _, who := range []string{"", second} {
		assertError(t, w.ask(aliceHere, "PUT", "/v1/project-folders/a-notes", moveBody(who, first)), http.StatusForbidden, "forbidden")
	}
	// The same answer when it is the only folder left.
	assertError(t, w.ask(aliceHere, "PUT", "/v1/project-folders/b-notes", moveBody("", second)), http.StatusForbidden, "forbidden")
	answer := func(alias, id string) string {
		w.must(danaHere, "PUT", "/v1/project-folders/"+openNotebook, moveBody(id, ""))
		refused := w.ask(danaHere, "PUT", "/v1/project-folders/"+alias, moveBody("", id))
		assertError(t, refused, http.StatusConflict, "main_folder")
		w.must(danaHere, "PUT", "/v1/project-folders/"+openNotebook, moveBody("", id))
		moved := w.must(danaHere, "PUT", "/v1/project-folders/"+alias, moveBody("", id))
		return strings.ReplaceAll(fmt.Sprint(refused.Body, moved.Code, moved.Body), alias, "{folder}")
	}
	if withHidden, without := answer("a-notes", first), answer("b-notes", second); withHidden != without {
		t.Errorf("with a hidden folder left\n  %s\n  without\n  %s", withHidden, without)
	}
	// Without a main folder only its maker and the admin see a project, and nothing was made main in its place.
	w.wantSees(danaHere, "First*:", "Second*:")
	w.wantSees(adminHere, "First*: "+limitedNotebook, "Second*:")
	w.wantSees(aliceHere)
}

// A page that is old can still show a folder as the main one after it left and came back as an ordinary one. Only the
// answer to the move says whether that move took out the main folder, so its Undo does not choose it again.
func TestAMoveSaysWhetherItTookOutTheMainFolder(t *testing.T) {
	w := newLeakWorld(t)
	id := w.group(aliceHere, "Plan", "widget")
	move := func(target, from string) string {
		return strings.TrimSpace(w.must(aliceHere, "PUT", "/v1/project-folders/widget", moveBody(target, from)).Body.String())
	}
	for _, step := range []struct{ name, target, from, want string }{
		{"the main folder leaves", "", id, `{"folder":"widget","project":null,"left_revision":2}`},
		{"it stands alone already", "", "", `{"folder":"widget","project":null,"left_revision":null}`},
		{"it comes back", id, "", `{"folder":"widget","project":"` + id + `","left_revision":null}`},
		{"it leaves as an ordinary folder", "", id, `{"folder":"widget","project":null,"left_revision":null}`},
	} {
		if got := move(step.target, step.from); got != step.want {
			t.Errorf("%s: %s, want %s", step.name, got, step.want)
		}
	}
}

// The number tells of a project, so it is null when the folder leaves one that is hidden from the person who moves it.
func TestAMoveOutOfAHiddenProjectSaysNothingOfIt(t *testing.T) {
	w := newLeakWorld(t)
	w.group(aliceHere, leakMarker, limitedProject, openNotebook)
	noMain := w.group(aliceHere, leakMarker+"-2")
	w.must(aliceHere, "PUT", "/v1/project-folders/widget", moveBody(noMain, ""))
	w.limit("alice")
	mine := w.group(danaHere, "Mine")
	w.wantSees(danaHere, "Mine*:")
	for _, alias := range []string{openNotebook, "widget"} {
		want := `{"folder":"` + alias + `","project":"` + mine + `","left_revision":null}`
		if got := strings.TrimSpace(w.must(danaHere, "PUT", "/v1/project-folders/"+alias, moveBody(mine, "")).Body.String()); got != want {
			t.Errorf("answer = %s, want %s", got, want)
		}
	}
	w.wantSees(danaHere, "Mine*: "+openNotebook+" widget")
	w.wantSees(aliceHere, leakMarker+"*: "+limitedProject+"(main)", leakMarker+"-2*:")
}

// Nobody chose the folder that is added next, and it can be open to more people than the main folder that left.
func TestAnAddedFolderNeverBecomesTheMainOne(t *testing.T) {
	for name, leave := range map[string]func(w *leakWorld, id string){
		"moved out": func(w *leakWorld, id string) {
			w.must(adminHere, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody("", id))
		},
		"removed": func(w *leakWorld, _ string) {
			w.check(w.store.RemoveProjectAccess(t.Context(), limitedNotebook, "admin"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLeakWorld(t)
			id := w.group(aliceHere, "Layoffs", limitedNotebook)
			w.limitKeeping([]string{openNotebook, "widget"}, "alice")
			w.wantSees(danaHere)
			leave(w, id)
			for _, who := range []leakCaller{aliceHere, adminHere} {
				w.must(who, "PUT", "/v1/project-folders/widget", moveBody(id, ""))
				w.wantSees(danaHere)
				w.wantSees(adminHere, "Layoffs*: widget")
				w.must(who, "PUT", "/v1/project-folders/widget", moveBody("", id))
			}
		})
	}
}

// An Undo sends the revision its own change left. A rename or a new main folder since then refuses it, so the people of
// the old main folder never get to see a name given after they lost the project.
func TestAnOldPageCannotPutTheMainFolderBack(t *testing.T) {
	for name, late := range map[string]struct {
		body string // What someone does after the main folder changed or left.
		sees []string
	}{
		"nothing":                {"", []string{"Plan: widget(main) " + openNotebook}},
		"a new name":             {`{"name":"` + leakMarker + `","revision":%d}`, nil},
		"another main folder":    {`{"name":"Plan","main":"` + limitedProject + `","revision":%d}`, nil},
		"the same folder, again": {`{"name":"Plan","main":"widget","revision":%d}`, []string{"Plan: widget(main) " + openNotebook}},
	} {
		for how, leave := range map[string]func(w *leakWorld, id string){
			"chosen": func(w *leakWorld, id string) {
				w.must(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"Plan","main":"`+limitedNotebook+`","revision":1}`)
			},
			"moved": func(w *leakWorld, id string) {
				for _, alias := range []string{limitedNotebook, limitedProject, openNotebook, "widget"} {
					w.must(aliceHere, "PUT", "/v1/project-folders/"+alias, moveBody("", id))
				}
				for _, alias := range []string{limitedNotebook, limitedProject, openNotebook, "widget"} {
					w.must(aliceHere, "PUT", "/v1/project-folders/"+alias, moveBody(id, ""))
				}
			},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				w := newLeakWorld(t)
				id := w.group(aliceHere, "Plan", "widget", openNotebook, limitedNotebook, limitedProject)
				w.limitKeeping([]string{openNotebook, "widget"}, "alice")
				leave(w, id)
				w.wantSees(danaHere)
				if late.body != "" {
					w.must(aliceHere, "PUT", groupsPath+"/"+id, fmt.Sprintf(late.body, 2))
				}
				undo := w.ask(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"Plan","main":"widget","revision":2}`)
				if late.body == "" {
					if undo.Code != http.StatusOK {
						t.Errorf("undo = %d %s, want 200", undo.Code, undo.Body)
					}
				} else {
					assertError(t, undo, http.StatusConflict, "revision_conflict")
				}
				w.wantSees(danaHere, late.sees...)
			})
		}
	}
}

func TestWhoMayChangeAProject(t *testing.T) {
	w := newLeakWorld(t)
	id := w.group(aliceHere, "Plan", "widget", openNotebook)
	path := groupsPath + "/" + id
	plan := func(name, main string, revision int) string {
		return fmt.Sprintf(`{"name":%q,"main":%q,"revision":%d}`, name, main, revision)
	}
	// Anyone who sees the project renames it and moves folders. Only its maker and the admin do more.
	w.must(danaHere, "PUT", path, plan(" Launch ", "widget", 1))
	assertError(t, w.ask(aliceHere, "PUT", path, plan("Late", "widget", 1)), http.StatusConflict, "revision_conflict")
	w.must(danaHere, "PUT", path, `{"name":"Launch","main":null,"revision":2}`)
	assertError(t, w.ask(danaHere, "PUT", path, plan("Taken", openNotebook, 2)), http.StatusForbidden, "forbidden")
	assertError(t, w.ask(danaHere, "DELETE", path, ""), http.StatusForbidden, "forbidden")
	w.wantSees(danaHere, "Launch: widget(main) "+openNotebook)
	w.must(adminHere, "PUT", path, plan("Launch", openNotebook, 2))
	w.wantSees(aliceHere, "Launch*: "+openNotebook+"(main) widget")
	// A page from before that choice does not put its own main folder, or its own name, over it.
	assertError(t, w.ask(aliceHere, "PUT", path, plan("Launch", "widget", 2)), http.StatusConflict, "revision_conflict")
	w.wantSees(aliceHere, "Launch*: "+openNotebook+"(main) widget")
	var answer projectGroupView
	w.check(json.Unmarshal(w.must(aliceHere, "PUT", path, plan("Launch", "widget", 3)).Body.Bytes(), &answer))
	if answer.Revision != 4 || answer.Main == nil || *answer.Main != "widget" || !answer.CanManage || !slices.Equal(answer.Folders, []string{"widget", openNotebook}) {
		t.Errorf("answer = %+v, want the project as the list shows it and a revision for each choice", answer)
	}
	w.must(danaHere, "PUT", "/v1/project-folders/"+openNotebook, moveBody("", id))
	w.must(adminHere, "DELETE", path, "")
	w.wantSees(adminHere)
	for _, call := range []struct{ method, path, body string }{
		{"POST", groupsPath, `{"name":" "}`}, {"POST", groupsPath, `{"name":"a\nb"}`}, {"POST", groupsPath, `{"name":"` + strings.Repeat("a", 81) + `"}`}, {"POST", groupsPath, `{"name":"Plan","more":1}`}, {"POST", groupsPath, `{"name":"Plan","picture":"House"}`},
		{"PUT", groupsPath + "/" + id, `{"name":"Plan"}`}, {"PUT", groupsPath + "/" + id, `{"name":"","revision":1}`}, {"PUT", groupsPath + "/" + id, `{"name":"Plan","picture":"<svg>","revision":1}`},
		{"PUT", "/v1/project-folders/widget", `{"project":null}`}, {"PUT", "/v1/project-folders/widget", `{"from":null}`}, {"PUT", "/v1/project-folders/widget", `{"project":"","from":null}`}, {"PUT", "/v1/project-folders/widget", `{"project":1,"from":null}`},
	} {
		if response := w.ask(aliceHere, call.method, call.path, call.body); response.Code != http.StatusBadRequest {
			t.Errorf("%s %s %s = %d %s, want 400", call.method, call.path, call.body, response.Code, response.Body)
		}
	}
}

// Who may rename a project may change its picture. An old page that sends none, or sends an old revision, takes nobody's away.
func TestAProjectHasAPicture(t *testing.T) {
	w := newLeakWorld(t)
	var made projectGroupView
	w.check(json.Unmarshal(w.must(aliceHere, "POST", groupsPath, `{"name":"Plan","picture":"house","folder":"widget"}`).Body.Bytes(), &made))
	path := groupsPath + "/" + made.ID
	for _, step := range []struct {
		body, picture string
		revision      int64
	}{
		{`{"name":"Plan","picture":"house","revision":1}`, "house", 1},
		{`{"name":"Plan","picture":"rocket","revision":1}`, "rocket", 2},
		{`{"name":"Launch","revision":2}`, "rocket", 3},
		{`{"name":"Launch","picture":null,"revision":3}`, "rocket", 3},
		{`{"name":"Launch","picture":"","revision":3}`, "", 4},
	} {
		var got projectGroupView
		w.check(json.Unmarshal(w.must(danaHere, "PUT", path, step.body).Body.Bytes(), &got))
		if got.Picture != step.picture || got.Revision != step.revision {
			t.Errorf("after %s: %+v, want picture %q and revision %d", step.body, got, step.picture, step.revision)
		}
	}
	assertError(t, w.ask(danaHere, "PUT", path, `{"name":"Launch","picture":"book","revision":3}`), http.StatusConflict, "revision_conflict")
	if made.Picture != "house" {
		t.Errorf("made %+v, want the picture it was made with", made)
	}
	if body := w.must(aliceHere, "GET", groupsPath, "").Body.String(); !strings.Contains(body, `"picture":""`) {
		t.Errorf("list = %s, want no picture", body)
	}
}

func TestTheAPIDescriptionListsThePictures(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi/rest-api-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas struct{ ProjectPicture struct{ Enum []string } }
		}
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	if got, want := spec.Components.Schemas.ProjectPicture.Enum, append([]string{""}, restjobs.ProjectPictures...); !slices.Equal(got, want) {
		t.Errorf("the description lists %q, want %q", got, want)
	}
}

// Someone loses the main folder after the request passed the check and before it reads or changes the projects. A name
// given after that must not reach them, and nothing of theirs is stored.
func TestAProjectIsDecidedWithTheAccessOfTheMoment(t *testing.T) {
	calls := map[string]struct{ method, path, body, answer string }{
		"list":    {"GET", groupsPath, "", `{"code":[{"folder":"widget"}],"editable":true,"projects":[]}`},
		"rename":  {"PUT", groupsPath + "/{group}", `{"name":"Mine","revision":2}`, ""},
		"picture": {"PUT", groupsPath + "/{group}", `{"name":"` + leakMarker + `","picture":"book","revision":2}`, ""},
		"delete":  {"DELETE", groupsPath + "/{group}", "", ""},
		"take":    {"PUT", "/v1/project-folders/" + limitedProject, `{"project":null,"from":"{group}"}`, ""},
		"put in":  {"PUT", "/v1/project-folders/widget", `{"project":"{group}","from":null}`, ""},
		"create":  {"POST", groupsPath, `{"name":"Mine","folder":"` + limitedProject + `"}`, ""},
		"new one": {"POST", groupsPath, `{"name":"Mine","folder":"` + limitedNotebook + `"}`, ""},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			w := newLeakWorld(t)
			id := w.group(bobHere, "Plan", limitedProject)
			w.must(bobHere, "GET", groupsPath, "")
			var stored []restjobs.ProjectGroup
			w.store.late = func() {
				w.limit("alice")
				w.must(aliceHere, "PUT", groupsPath+"/"+id, `{"name":"`+leakMarker+`","revision":1}`)
				_, groups, err := w.store.leakDatabase.StoredProjectGroups(t.Context())
				w.check(err)
				stored = groups
			}
			fill := strings.NewReplacer("{group}", id)
			response := w.ask(bobHere, call.method, fill.Replace(call.path), fill.Replace(call.body))
			if call.answer != "" {
				if body := withoutAssetIDs(t, response.Body.String()); response.Code != http.StatusOK || body != call.answer {
					t.Errorf("answer = %d %s, want %s", response.Code, body, call.answer)
				}
			} else {
				assertError(t, response, http.StatusNotFound, "not_found")
			}
			_, now, err := w.store.StoredProjectGroups(t.Context())
			w.check(err)
			if len(stored) != 1 || !reflect.DeepEqual(now, stored) {
				t.Errorf("stored = %+v, want %+v", now, stored)
			}
		})
	}
}

// Until something is limited every name is open, so a name that no folder has is refused, and also when a project the
// person does not see holds it.
func TestANameThatNoFolderHasIsNoFolder(t *testing.T) {
	w := newLeakWorld(t)
	mine := w.group(danaHere, "Mine")
	w.check(w.store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		id, err := tx.Create(ctx, "Hidden", "")
		return errors.Join(err, tx.PlaceFolder(ctx, "gone-hidden", id, false))
	}))
	w.check(w.store.ChangeProjectGroups(t.Context(), "dana", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		return tx.PlaceFolder(ctx, "gone-mine", mine, false)
	}))
	for _, body := range []string{moveBody("", ""), moveBody(mine, "")} {
		for _, alias := range []string{"gone-hidden", "never-was"} {
			assertError(t, w.ask(danaHere, "PUT", "/v1/project-folders/"+alias, body), http.StatusNotFound, "not_found")
			assertError(t, w.ask(danaHere, "POST", groupsPath, `{"name":"New","folder":"`+alias+`"}`), http.StatusNotFound, "not_found")
		}
	}
	// One that no Worker reports now stays listed where it was, and can leave.
	w.wantSees(danaHere, "Mine*: gone-mine")
	w.must(danaHere, "PUT", "/v1/project-folders/gone-mine", moveBody("", mine))
	w.wantSees(danaHere, "Mine*:")
}

// The limit counts what the person made and sees. Neither other people's projects nor one they lost count.
func TestTheLimitOfProjectsIsForOnePerson(t *testing.T) {
	w := newLeakWorld(t)
	fill := func(person, main string) {
		w.check(w.store.ChangeProjectGroups(t.Context(), person, func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
			for i := range maxProjectGroupsPerPerson {
				id, err := tx.Create(ctx, fmt.Sprintf("%s %d", person, i), "")
				if err == nil && i == 0 {
					err = tx.PlaceFolder(ctx, main, id, true)
				}
				if err != nil {
					return err
				}
			}
			return nil
		}))
	}
	fill("alice", limitedProject)
	w.must(danaHere, "POST", groupsPath, `{"name":"Mine"}`)
	w.must(adminHere, "POST", groupsPath, `{"name":"Mine"}`) // The admin sees all of them and made none.
	assertError(t, w.ask(aliceHere, "POST", groupsPath, `{"name":"More"}`), http.StatusConflict, "project_limit")
	w.limit("bob")
	w.must(aliceHere, "POST", groupsPath, `{"name":"More"}`)
	assertError(t, w.ask(aliceHere, "POST", groupsPath, `{"name":"More"}`), http.StatusConflict, "project_limit")
}

// A maker without an account changes nothing for the others, and the admin can still do everything.
func TestAProjectOutlivesItsMaker(t *testing.T) {
	w := newLeakWorld(t)
	shared, own := w.group(aliceHere, "Shared", "widget"), w.group(aliceHere, "Own")
	w.handler.config.People = slices.DeleteFunc(w.handler.config.People, func(person Person) bool { return person.ID == "alice" })
	w.wantSees(danaHere, "Shared: widget(main)")
	w.wantSees(adminHere, "Own*:", "Shared*: widget(main)")
	assertError(t, w.ask(danaHere, "DELETE", groupsPath+"/"+shared, ""), http.StatusForbidden, "forbidden")
	assertError(t, w.ask(danaHere, "DELETE", groupsPath+"/"+own, ""), http.StatusNotFound, "not_found")
	w.must(adminHere, "DELETE", groupsPath+"/"+own, "")
	w.must(adminHere, "DELETE", groupsPath+"/"+shared, "")
}

func TestUnreadProjectGroupsAreAnError(t *testing.T) {
	w := newLeakWorld(t)
	id := w.group(aliceHere, "Plan", "widget")
	w.store.failGroups.Store(true)
	for _, caller := range []leakCaller{aliceHere, adminHere} {
		for _, call := range []struct{ method, path, body string }{
			{"GET", groupsPath, ""}, {"POST", groupsPath, `{"name":"More"}`}, {"PUT", groupsPath + "/" + id, `{"name":"More","revision":1}`},
			{"DELETE", groupsPath + "/" + id, ""}, {"PUT", "/v1/project-folders/widget", moveBody("", id)},
		} {
			assertError(t, w.ask(caller, call.method, call.path, call.body), http.StatusServiceUnavailable, "projects_unavailable")
		}
	}
}

func TestAPITokensHaveNoProjectGroups(t *testing.T) {
	w := newLeakWorld(t)
	id := w.group(aliceHere, "Plan", "widget")
	for _, person := range []string{"admin", "alice"} {
		for _, call := range []struct{ method, path, body string }{
			{"GET", groupsPath, ""}, {"POST", groupsPath, `{"name":"More"}`}, {"PUT", groupsPath + "/" + id, `{"name":"More","revision":1}`},
			{"DELETE", groupsPath + "/" + id, ""}, {"PUT", "/v1/project-folders/widget", moveBody("", id)},
		} {
			assertError(t, w.ask(leakCaller{person, false}, call.method, call.path, call.body), http.StatusNotFound, "not_found")
		}
	}
	w.wantSees(aliceHere, "Plan*: widget(main)")
}

func TestTheMemoryStoreShowsNoProjectGroups(t *testing.T) {
	handler, _ := ticketHandler(t)
	w := &leakWorld{t: t, handler: handler}
	if body := withoutAssetIDs(t, w.must(aliceHere, "GET", groupsPath, "").Body.String()); body != `{"code":[{"folder":"widget"}],"editable":false,"projects":[]}` {
		t.Errorf("list = %s", body)
	}
	for _, call := range []struct{ method, path, body string }{
		{"POST", groupsPath, `{"name":"More"}`}, {"PUT", groupsPath + "/one", `{"name":"More","revision":1}`},
		{"DELETE", groupsPath + "/one", ""}, {"PUT", "/v1/project-folders/widget", moveBody("", "")},
	} {
		assertError(t, w.ask(aliceHere, call.method, call.path, call.body), http.StatusServiceUnavailable, "durable_store_required")
	}
}
