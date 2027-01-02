package restapi

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// newLinkWorld has the open notebook of bob's project in the database, and no Worker to ask.
func newLinkWorld(t *testing.T) (*leakWorld, func(name, text string) restjobs.Note) {
	w := newLeakWorld(t)
	notes := w.store.leakDatabase.(restjobs.NoteStore)
	w.group(bobHere, "Garden", "widget", openNotebook)
	w.check(notes.CreateNotebook(t.Context(), openNotebook, "Garden"))
	w.handler.keepNotebooksIn(notes)
	return w, func(name, text string) restjobs.Note {
		t.Helper()
		note, err := notes.CreateNote(t.Context(), openNotebook, "pages/"+name, text, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
		w.check(err)
		return note
	}
}

func TestPostgresLinksOfDatabaseNotes(t *testing.T) {
	w, write := newLinkWorld(t)
	target := w.assetID(restjobs.AssetTicket, w.todo("bob", "widget", "Order the soil"))
	hidden := w.assetID(restjobs.AssetTicket, w.todo("alice", limitedProject, leakMarker))
	w.limit("alice")
	plan := w.assetID(restjobs.AssetPage, openNotebook+"/plan.md")
	write("plan.md", "# Beds\n")
	w.wantAssets(bobHere, "linked_from="+plan, false)
	w.wantAssets(bobHere, "linked_from="+target, false)

	write("id.md", fmt.Sprintf("# By ID\n[x](#asset/%s) [y](#asset/%s) [z](#asset/%s)\n", plan, target, hidden))
	write("name.md", "# By name\n[[Beds]]\n")
	write("code.md", "# Only code\n```\n[[Beds]] [x](#asset/"+target+")\n```\n")
	names := func(query string) []string {
		list := w.assets(bobHere, query)
		if list.Incomplete {
			t.Errorf("%s says that links are missing", query)
		}
		shown := list.shown()
		slices.Sort(shown)
		return shown
	}
	if got := names("linked_from=" + plan); !slices.Equal(got, []string{"page: By ID (note)", "page: By name (note)"}) {
		t.Errorf("links to the note = %q", got)
	}
	// A file name goes before a title, as on the canvas.
	write("beds.md", "# Beds\n")
	beds := w.assetID(restjobs.AssetPage, openNotebook+"/beds.md")
	if got := names("linked_from=" + beds); !slices.Equal(got, []string{"page: By name (note)"}) {
		t.Errorf("links to the note with that file name = %q", got)
	}
	if got := names("linked_from=" + plan); !slices.Equal(got, []string{"page: By ID (note)"}) {
		t.Errorf("links to the note with only that title = %q", got)
	}
	if got := names("linked_from=" + target); !slices.Equal(got, []string{"page: By ID (note)"}) {
		t.Errorf("links to the ticket = %q", got)
	}
	links := map[string][]string{}
	for _, row := range w.assets(bobHere, "links=widget").Assets {
		links[row.File] = row.Links
	}
	if !slices.Equal(links["id.md"], []string{plan, target}) || !slices.Equal(links["name.md"], []string{beds}) || links["code.md"] != nil {
		t.Errorf("links between assets = %q", links)
	}
	if w.assets(bobHere, "links=widget").Incomplete {
		t.Error("the links of the project say that some are missing")
	}
	for _, query := range []string{"links=widget", "linked_from=" + plan} {
		if body := w.must(bobHere, "GET", "/v1/assets?"+query, "").Body.String(); strings.Contains(body, `"`+hidden+`"`) {
			t.Errorf("%s names an asset that bob may not open", query)
		}
	}
	w.wantStatus(bobHere, "GET", "/v1/assets?linked_from="+hidden, http.StatusNotFound)
}

// Links are missing when the text of some notes is not read.
func TestPostgresLinksOfManyDatabaseNotes(t *testing.T) {
	w, write := newLinkWorld(t)
	plan := w.assetID(restjobs.AssetPage, openNotebook+"/zz.md")
	text := strings.Repeat("a", projectsfolder.MaxPageBytes)
	for i := range projectsfolder.MaxSearchBytes / projectsfolder.MaxPageBytes {
		write(fmt.Sprintf("big%02d.md", i), text)
	}
	w.wantAssets(bobHere, "linked_from="+w.assetID(restjobs.AssetPage, openNotebook+"/big00.md"), false)
	write("zz.md", "# Last\n[[big00]]\n")
	w.wantAssets(bobHere, "linked_from="+plan, true)
	if !w.assets(bobHere, "links=widget").Incomplete {
		t.Error("the links of the project do not say that some are missing")
	}
}
