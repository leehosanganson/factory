package restapi

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (w *leakWorld) assets(caller leakCaller, query string) assetList {
	w.t.Helper()
	var list assetList
	decodeStrict(w.t, w.must(caller, "GET", "/v1/assets?"+query, "").Body.Bytes(), &list)
	return list
}

// shown writes each asset as its kind, title and what else a link shows of it.
func (l assetList) shown() []string {
	shown := []string{}
	for _, row := range l.Assets {
		text := row.Kind + ": " + row.Title
		if row.Type != "" {
			text += " (" + row.Type + ")"
		}
		if row.Done != nil {
			text += fmt.Sprintf(" done=%t", *row.Done)
		}
		shown = append(shown, text)
	}
	return shown
}

func (w *leakWorld) wantAssets(caller leakCaller, query string, incomplete bool, want ...string) assetList {
	w.t.Helper()
	list := w.assets(caller, query)
	if got := list.shown(); !slices.Equal(got, want) || list.Incomplete != incomplete {
		w.t.Errorf("%s: %s = %q incomplete=%t, want %q incomplete=%t", caller, query, got, list.Incomplete, want, incomplete)
	}
	return list
}

// newListWorld is a project of bob's with code, notes, a done ticket, an open ticket and a schedule.
func newListWorld(t *testing.T) *leakWorld {
	w := newLeakWorld(t)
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
	w.group(leakCaller{"bob", true}, "Garden", "widget", openNotebook)
	done, _ := w.run("bob", "widget", "Clear the shed")
	w.finish(restjobs.StatusSucceeded, "open")
	w.must(leakCaller{"bob", false}, "POST", "/v1/threads/"+done+"/complete", "")
	w.run("bob", "widget", "Order the soil")
	w.created(leakCaller{"bob", false}, "/v1/schedules", `{"repository":"widget","task":"Water the plants\nEvery week","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`)
	return w
}

func TestLinkedFrom(t *testing.T) {
	w := newLeakWorld(t)
	target := w.todo("bob", "widget", "Target")
	id := w.assetID(restjobs.AssetTicket, target)
	query := "linked_from=" + id
	link := "[Old title](#asset/" + id + ")"
	w.wantAssets(bobHere, query, false)
	source := w.todo("bob", "widget", "Source\n"+strings.Repeat(link, 5))
	w.todo("bob", "widget", "Example\n`"+link+"`")
	w.todo("alice", limitedProject, leakMarker+"\n"+link)
	w.limit("alice")
	w.wantAssets(bobHere, query, false, "ticket: Source done=false")
	w.wantAssets(danaHere, query, false)
	for _, ticket := range []string{target, source} {
		_, err := w.store.AddComment(t.Context(), restjobs.Comment{ThreadID: ticket, Author: "bob", Body: "> " + link, Key: w.key()})
		w.check(err)
	}
	w.wantAssets(danaHere, query, false, "ticket: Source done=false")
	graph := w.assets(danaHere, "links=widget")
	for _, row := range graph.Assets {
		if row.ID == source && !slices.Equal(row.Links, []string{id}) {
			t.Errorf("links = %v", row.Links)
		}
	}
	w.limitedTo(ActingAgent{ReadOnly: true}, func() { w.wantStatus(bobHere, "GET", "/v1/assets?"+query, http.StatusForbidden) })
}

func TestLinkedFromRun(t *testing.T)         { testLinkedFromRun(t) }
func TestPostgresLinkedFromRun(t *testing.T) { testLinkedFromRun(t) }
func testLinkedFromRun(t *testing.T) {
	w := newLeakWorld(t)
	id := w.assetID(restjobs.AssetTicket, w.todo("bob", "widget", "Target"))
	query := "linked_from=" + id
	source, _ := w.run("bob", "widget", "Run\n[x](#asset/"+id+")")
	w.wantAssets(bobHere, query, false, "ticket: Run done=false")
	w.wantAssets(danaHere, query, false)
	number, _ := assetNumber(id)
	_, err := w.store.AddThreadAssetAs(source, "bob", false, restjobs.ThreadAsset{Number: number, AddedByKind: "person"})
	w.check(err)
	w.wantAssets(danaHere, query, false, "ticket: Run done=false")
	w.check(w.store.RemoveThreadAssetAs(source, "bob", false, number))
	w.wantAssets(danaHere, query, false)
}

func TestLinkedFromUsesCurrentPages(t *testing.T) {
	w := newLeakWorld(t)
	w.group(bobHere, "Garden", "widget", openNotebook)
	target := w.assetID(restjobs.AssetTicket, w.todo("bob", "widget", "Order the soil"))
	number, _ := assetNumber(target)
	hidden := w.assetID(restjobs.AssetTicket, w.todo("alice", limitedProject, leakMarker))
	secret, _ := assetNumber(hidden)
	w.limit("alice")
	w.wantStatus(bobHere, "GET", "/v1/assets?linked_from="+hidden, http.StatusNotFound)
	w.limitedTo(ActingAgent{Project: "garden"}, func() {
		w.wantStatus(bobHere, "GET", "/v1/assets?linked_from="+target, http.StatusForbidden)
	})
	for _, file := range []string{"plan.md", "moved.md", "", "plan.md"} {
		var pages []any
		var want []string
		if file != "" {
			pages = append(pages, map[string]string{"file": file, "title": "Garden", "type": "research"})
			want = append(want, "page: Garden (research)")
		}
		stop := serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
			return map[string]any{"pages": pages, "asset_links": map[string][]int64{file: {number, secret}}}, true
		})
		w.wantAssets(bobHere, "linked_from="+target, false, want...)
		graph := w.must(bobHere, "GET", "/v1/assets?links=widget", "").Body.String()
		stop()
		if strings.Contains(graph, "/"+hidden) || strings.Contains(graph, `"`+hidden+`"`) {
			t.Fatal("canvas disclosed an inaccessible ID")
		}
	}
}

func TestLinkedFromOlderWorker(t *testing.T) {
	w := newListWorld(t)
	w.wantAssets(bobHere, "linked_from="+w.assetID(restjobs.AssetPage, openNotebook+"/plan.md"), true, "page: untitled.md")
}

func TestLinkedFromOldTicket(t *testing.T) {
	w := newLeakWorld(t)
	id := w.assetID(restjobs.AssetTicket, w.todo("bob", "widget", "Old"))
	for range maxListedTickets - 2 {
		w.todo("bob", "widget", "Other")
	}
	link := "[old](#asset/" + id + ")"
	w.todo("bob", "widget", "New\n"+strings.Repeat("z", 3000)+link)
	w.wantAssets(bobHere, "linked_from="+id, false, "ticket: New done=false")
	paths := func(leakCaller) []string { return []string{"/v1/assets?linked_from=" + id, "/v1/assets?links=widget"} }
	readers := []leakCaller{bobHere, bobToken}
	answers := func() map[string]string {
		got := w.read(readers, paths)
		for i, agent := range []ActingAgent{{ReadOnly: true}, {Project: "garden"}} {
			w.limitedTo(agent, func() {
				for _, path := range paths(bobHere) {
					response := w.wantStatus(bobHere, "GET", path, http.StatusForbidden)
					got[fmt.Sprintf("agent %d %s", i, path)] = response.Body.String()
				}
			})
		}
		return got
	}
	before := answers()
	// A source in this folder is hidden too if just one of its runs is private.
	mixed, _ := w.run("bob", "widget", leakMarker+"\n"+link)
	w.finish(restjobs.StatusSucceeded, leakMarker)
	_, _, _, err := w.store.AdmitThreadJobAs(mixed, w.key(), "bob", restjobs.Request{Repository: limitedProject, Task: link})
	w.check(err)
	w.limit("alice")
	w.same(answers(), before)
	w.todo("bob", "widget", "Overflow")
	w.wantAssets(bobHere, "linked_from="+id, true, "ticket: New done=false")
	w.todo("bob", "widget", "Over budget")
	w.wantAssets(bobHere, "linked_from="+id, true, "ticket: New done=false")
}

func TestTheAssetsOfAProject(t *testing.T) {
	w := newListWorld(t)
	dana, admin := leakCaller{"dana", true}, leakCaller{"admin", true}
	// Every folder of the project names the same assets, and other projects add nothing.
	w.run("bob", limitedProject, "Another project")
	want := []string{"page: Plan the beds (decision)", "ticket: Order the soil done=false", "ticket: Clear the shed done=true", "page: untitled.md", "code: widget", "picture: map.png"}
	list := w.wantAssets(dana, "project=widget", false, want...)
	w.wantAssets(dana, "project="+openNotebook, false, want...)
	w.wantAssets(admin, "project=widget", false, slices.Insert(slices.Clone(want), 1, "schedule: Water the plants")...)
	// A token of a member reads the tickets the person holds.
	w.wantAssets(leakCaller{"dana", false}, "project=widget", false, "page: Plan the beds (decision)", "page: untitled.md", "code: widget", "picture: map.png")
	w.wantAssets(leakCaller{"bob", false}, "project="+limitedProject, false, "ticket: Another project done=false", "code: "+limitedProject)

	// A link asks for the same assets by ID, in the order asked, each once.
	var ids []string
	for _, row := range list.Assets {
		ids = append(ids, row.AssetID)
	}
	named := w.wantAssets(dana, "ids="+strings.ToLower(strings.Join(ids, ","))+","+ids[0]+",A-999999", false, want...)
	for i, row := range named.Assets {
		if row.assetResponse != list.Assets[i].assetResponse {
			t.Errorf("by ID = %+v, in the list %+v", row, list.Assets[i])
		}
	}
	w.wantAssets(dana, "ids=A-999999", false)
}

func TestAssetsWhileANotebookDoesNotAnswer(t *testing.T) {
	w := newListWorld(t)
	bob := leakCaller{"bob", true}
	page := w.assets(bob, "project=widget").Assets[0].AssetID
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: openNotebook, State: "missing", Kind: projectsfolder.NotebookKind, Title: "Open notes"}}})
	w.wantAssets(bob, "project=widget", true, "ticket: Order the soil done=false", "ticket: Clear the shed done=true", "code: widget")
	w.wantAssets(bob, "ids="+page, true, "page: plan.md")
}

// A link to a page that somebody deleted leads nowhere.
func TestADeletedPageIsNoAsset(t *testing.T) {
	w := newListWorld(t)
	gone := w.assetID(restjobs.AssetPage, openNotebook+"/gone.md") + "," + w.assetID(restjobs.AssetPicture, openNotebook+"/gone.png")
	w.wantAssets(leakCaller{"bob", true}, "ids="+gone, false)
}

func TestAssetsWithoutIDsAreLeftOut(t *testing.T) {
	w := newListWorld(t)
	w.store.failAssets.Store(true)
	w.wantAssets(leakCaller{"bob", true}, "project=widget", true)
}

func TestAssetListRefusesAnotherQuestion(t *testing.T) {
	w := newLeakWorld(t)
	bob := leakCaller{"bob", true}
	many := strings.TrimSuffix(strings.Repeat("A-1,", maxAskedAssets+1), ",")
	for _, query := range []string{"", "project=", "ids=", "project=widget&ids=A-1", "project=widget&project=widget", "project=widget&more=1", "ids=A-1,", "ids=142", "ids=A-0", "ids=" + many, "project=%zz"} {
		assertError(t, w.ask(bob, "GET", "/v1/assets?"+query, ""), http.StatusBadRequest, "invalid_request")
	}
	assertError(t, w.ask(bob, "GET", "/v1/assets?project=unknown", ""), http.StatusNotFound, "not_found")
}

func TestAssetsOfLimitedProjects(t *testing.T) {
	w := newListWorld(t)
	alice := leakCaller{"alice", true}
	outsiders := []leakCaller{{"bob", true}, {"dana", true}, {"bob", false}, {"dana", false}}
	open := func(leakCaller) []string { return []string{"/v1/assets?project=widget"} }
	before := w.read(outsiders, open)

	thread, _ := w.run("alice", limitedProject, leakMarker)
	w.must(alice, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody(w.group(alice, "Hidden", limitedProject), ""))
	var hidden []string
	for kind, name := range map[string]string{restjobs.AssetTicket: thread, restjobs.AssetCode: limitedProject, restjobs.AssetPage: limitedNotebook + "/plan.md"} {
		hidden = append(hidden, w.assetID(kind, name))
	}
	w.limit("alice")

	w.same(w.read(outsiders, open), before)
	for _, caller := range outsiders {
		w.wantAssets(caller, "ids="+strings.Join(hidden, ","), false)
		for _, name := range []string{limitedProject, limitedNotebook} {
			got, want := w.ask(caller, "GET", "/v1/assets?project="+name, ""), w.ask(caller, "GET", "/v1/assets?project=unknown", "")
			if got.Code != http.StatusNotFound || got.Body.String() != want.Body.String() {
				t.Errorf("%s: %s = %d %s, want %s", caller, name, got.Code, got.Body, want.Body)
			}
		}
	}
	if got := w.assets(alice, "ids="+strings.Join(hidden, ",")); len(got.Assets) != len(hidden) {
		t.Errorf("a member's assets = %+v", got)
	}
}
