package projectsfolder

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPageHead(t *testing.T) {
	// frontend/e2e/page-types.spec.ts reads the same pages.
	data, err := os.ReadFile("testdata/page-heads.json")
	if err != nil {
		t.Fatal(err)
	}
	var pages []struct{ Name, Content, Type, Text string }
	if err := json.Unmarshal(data, &pages); err != nil || len(pages) == 0 {
		t.Fatalf("%d pages, %v", len(pages), err)
	}
	for _, page := range pages {
		if kind := PageType(page.Content); kind != page.Type {
			t.Errorf("%s: type %q, want %q", page.Name, kind, page.Type)
		}
		if head, text := SplitPageHead(page.Content); text != page.Text || head+text != page.Content {
			t.Errorf("%s: head %q and text %q", page.Name, head, text)
		}
	}
	for _, kind := range PageTypes {
		if content := PageHead(kind) + "# Title\n"; PageType(content) != kind || pageTitle("pages/a.md", content) != "Title" {
			t.Errorf("a new %s: %q", kind, content)
		}
	}
	if head := PageHeadAs("---\r\nowner: Ana\r\nType: note \r\n---\r\n", "research"); head != "---\r\nowner: Ana\r\ntype: research \r\n---\r\n" {
		t.Errorf("a head with another type %q", head)
	}
	if title := pageTitle("pages/a.md", "---\n# remark\ntype: decision\n---\n# Title\n"); title != "Title" {
		t.Errorf("title %q", title)
	}
}

func TestListAndSearchNameThePageType(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	name := newNotebookForTest(t, folder, "Shop", "blank")
	if _, err := folder.SavePage(t.Context(), name, "pages/paint.md", "---\ntype: decision\nowner: Ana\n---\n\n# Paint\n\nBlue it is.\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	list, err := folder.ListPages(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, page := range list.Pages {
		kinds[page.Path] = page.Type
	}
	if kinds["pages/paint.md"] != "decision" || kinds["pages/welcome.md"] != "note" {
		t.Errorf("types %v", kinds)
	}
	found, err := folder.SearchPages(t.Context(), "blue", nil)
	if err != nil || len(found.Results) != 1 || found.Results[0].Type != "decision" || found.Results[0].Snippet != "Blue it is." {
		t.Errorf("search %+v, %v", found, err)
	}
	// The head is not text of the page.
	if found, err = folder.SearchPages(t.Context(), "ana", nil); err != nil || len(found.Results) != 0 {
		t.Errorf("search for a word of the head %+v, %v", found, err)
	}
}
