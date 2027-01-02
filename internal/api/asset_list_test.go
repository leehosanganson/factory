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
	w.writeNote(openNotebook, "untitled.md", "")
	w.writeNote(openNotebook, "plan.md", "---\ntype: decision\n---\n# Plan the beds\n")
	w.addPicture(openNotebook, "map.png", []byte(pngHead))
	// The database dates each page when it is written, so there plan.md is already the newer one.
	if memory, ok := w.handler.notes.(*memoryNotes); ok {
		memory.changed[openNotebook+"/pages/plan.md"], memory.changed[openNotebook+"/pages/untitled.md"] = time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	}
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
	hidden := w.assetID(restjobs.AssetTicket, w.todo("alice", limitedProject, leakMarker))
	w.limit("alice")
	w.wantStatus(bobHere, "GET", "/v1/assets?linked_from="+hidden, http.StatusNotFound)
	w.limitedTo(ActingAgent{Project: "garden"}, func() {
		w.wantStatus(bobHere, "GET", "/v1/assets?linked_from="+target, http.StatusForbidden)
	})
	notes := map[string]restjobs.Note{"plan.md": w.writeNote(openNotebook, "plan.md", "# Garden\n"), "moved.md": w.writeNote(openNotebook, "moved.md", "# Moved\n")}
	links := "---\ntype: research\n---\n# Garden\n[Soil](#asset/" + target + ") and [x](#asset/" + hidden + ")\n"
	moved := "# Moved\n[Soil](#asset/" + target + ")\n"
	for _, step := range []struct {
		file, text string
		want       []string
	}{
		{"plan.md", "# Garden\n", nil}, {"plan.md", links, []string{"page: Garden (research)"}}, {"plan.md", "# Garden\n", nil},
		{"moved.md", moved, []string{"page: Moved (note)"}}, {"moved.md", "# Moved\n", nil}, {"plan.md", links, []string{"page: Garden (research)"}},
	} {
		note, err := w.handler.notes.SaveNote(t.Context(), notes[step.file].NoteRef, step.text, notes[step.file].Hash, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
		w.check(err)
		notes[step.file] = note
		w.wantAssets(bobHere, "linked_from="+target, false, step.want...)
		graph := w.must(bobHere, "GET", "/v1/assets?links=widget", "").Body.String()
		if strings.Contains(graph, "/"+hidden) || strings.Contains(graph, `"`+hidden+`"`) {
			t.Fatal("canvas disclosed an inaccessible ID")
		}
	}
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
	want := []string{"page: Plan the beds (decision)", "ticket: Order the soil done=false", "ticket: Clear the shed done=true", "page: Untitled (note)", "code: widget", "picture: map.png"}
	list := w.wantAssets(dana, "project=widget", false, want...)
	w.wantAssets(dana, "project="+openNotebook, false, want...)
	w.wantAssets(admin, "project=widget", false, slices.Insert(slices.Clone(want), 1, "schedule: Water the plants")...)
	// A token of a member reads the tickets the person holds.
	w.wantAssets(leakCaller{"dana", false}, "project=widget", false, "page: Plan the beds (decision)", "page: Untitled (note)", "code: widget", "picture: map.png")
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
	w.writeNote(limitedNotebook, "plan.md", leakText)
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
