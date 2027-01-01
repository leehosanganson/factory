package projectsfolder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeSearchPage(t *testing.T, dir, file, content string, stamp int64) {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	when := time.Unix(stamp, 0)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func TestSearchPages(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Search", "blank")
	dir := filepath.Join(root, name, "pages")
	other := newNotebookForTest(t, f, "Another plan", "blank")
	writeSearchPage(t, filepath.Join(root, other, "pages"), "best.md", "# Café Budget", 1)
	writeSearchPage(t, dir, "older.md", "# Café\n\nSee the **budget**.", 2)
	writeSearchPage(t, dir, "recent.md", "# Details\n"+strings.Repeat("水", 300)+" [Café](https://hidden.example) **BUDGET**", 3)
	for _, file := range []string{"ignore.txt", "id_secret.md", "invalid: name.md"} {
		writeSearchPage(t, dir, file, "Café budget", 4)
	}
	writeSearchPage(t, dir, "partial.md", "Café", 4)
	writeSearchPage(t, dir, "nul.md", "Café budget\x00", 4)
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("Café budget"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	// A pages folder, and a whole notebook, that are links lead out of the folder too.
	away := newNotebookForTest(t, f, "Linked pages", "blank")
	if err := os.RemoveAll(filepath.Join(root, away, "pages")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, away, "pages")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, name), filepath.Join(root, "linked-notebook")); err != nil {
		t.Fatal(err)
	}
	got, err := f.SearchPages(t.Context(), "  BUDGET  café  ", nil)
	if err != nil || got.Truncated || len(got.Results) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	data, err := json.Marshal(got.Results[1])
	var hit struct {
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err != nil || json.Unmarshal(data, &hit) != nil || !hit.UpdatedAt.Equal(time.Unix(3, 0)) {
		t.Fatalf("search result lacks the page modification time: %s (%v)", data, err)
	}
	for i, file := range []string{"best.md", "recent.md", "older.md"} {
		if got.Results[i].File != file {
			t.Fatalf("order: %+v", got)
		}
	}
	if got.Results[0].Notebook != other || got.Results[0].NotebookTitle != "Another plan" || !strings.HasSuffix(got.Results[1].Snippet, "Café BUDGET") || len([]rune(got.Results[1].Snippet)) > 162 {
		t.Fatalf("%+v", got)
	}
	late, stop := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer stop()
	if got, err := f.SearchPages(late, "budget", nil); err != nil || !got.Truncated || got.Results == nil {
		t.Fatalf("a search out of time answers with what it has: %+v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.SearchPages(ctx, "hi", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSearchPageLimits(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Search", "blank")
	dir := filepath.Join(root, name, "pages")
	for i := range 21 {
		writeSearchPage(t, dir, fmt.Sprintf("match%d.md", i), "# Needle", int64(i))
	}
	got, err := f.SearchPages(t.Context(), "needle", nil)
	if err != nil || !got.Truncated || len(got.Results) != 20 || got.Results[0].File != "match20.md" {
		t.Fatalf("%+v %v", got, err)
	}
	for i := range maxSearchBytes / MaxPageBytes {
		writeSearchPage(t, dir, fmt.Sprintf("big%d.md", i), strings.Repeat("x", MaxPageBytes), 1)
	}
	got, err = f.SearchPages(t.Context(), "needle", nil)
	if err != nil || !got.Truncated || len(got.Results) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	// The same limit holds for the links to a page. The page itself may come after it.
	writeSearchPage(t, dir, "a-first.md", "[[target]]", 1)
	writeSearchPage(t, dir, "target.md", "# Target", 1)
	writeSearchPage(t, dir, "z-last.md", "[[target]]", 1)
	links, err := f.PageLinks(t.Context(), name, "pages/target.md")
	if err != nil || len(links) != 1 || links[0].File != "a-first.md" {
		t.Fatalf("%+v %v", links, err)
	}
}

func TestSearchPassesByANotebookInUse(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	busy := newNotebookForTest(t, f, "A busy one", "blank")
	free := newNotebookForTest(t, f, "Free", "blank")
	for _, name := range []string{busy, free} {
		writeSearchPage(t, filepath.Join(root, name, "pages"), "plan.md", "# Needle", 1)
	}
	unlock := f.lockProject(busy)
	got, err := f.SearchPages(t.Context(), "needle", nil)
	if err != nil || !got.Truncated || len(got.Results) != 1 || got.Results[0].Notebook != free {
		t.Fatalf("%+v %v", got, err)
	}
	unlock()
	if got, err := f.SearchPages(t.Context(), "needle", nil); err != nil || got.Truncated || len(got.Results) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

// A search told where to look says nothing about any other notebook, also when that one alone would fill its limits.
func TestSearchLooksOnlyInTheNotebooksItIsGiven(t *testing.T) {
	root := t.TempDir()
	limits := plentyLimits()
	limits.MaxProjects = 1
	f := openFolder(t, root, limits)
	other := newNotebookForTest(t, f, "A first one", "blank")
	open := newNotebookForTest(t, f, "Open", "blank")
	for i := range maxSearchResults + 1 {
		writeSearchPage(t, filepath.Join(root, other, "pages"), fmt.Sprintf("match%d.md", i), "# Needle", 9)
	}
	writeSearchPage(t, filepath.Join(root, open, "pages"), "plan.md", "# Needle", 1)
	defer f.lockProject(other)()
	for _, tc := range []struct {
		only  []string
		files int
	}{{[]string{open, "missing"}, 1}, {[]string{}, 0}} {
		got, err := f.SearchPages(t.Context(), "needle", tc.only)
		if err != nil || got.Truncated || !got.Limited || got.Results == nil || len(got.Results) != tc.files {
			t.Errorf("only %q: %+v %v", tc.only, got, err)
		}
	}
	if got, err := f.SearchPages(t.Context(), "needle", nil); err != nil || !got.Truncated || got.Limited {
		t.Errorf("everywhere: %+v %v", got, err)
	}
}

// Links stay inside a notebook, so a page never lists the pages of another one, whose names and text may be hidden.
func TestPageLinksStayInTheirNotebook(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	open, other := newNotebookForTest(t, f, "Open", "blank"), newNotebookForTest(t, f, "Other", "blank")
	link := "[Budget](budget.md) [[Budget]] [There](../../" + other + "/pages/budget.md)"
	for _, name := range []string{open, other} {
		writeSearchPage(t, filepath.Join(root, name, "pages"), "budget.md", "# Budget", 1)
	}
	writeSearchPage(t, filepath.Join(root, open, "pages"), "plan.md", link, 1)
	writeSearchPage(t, filepath.Join(root, other, "pages"), "secret.md", link, 1)
	for name, want := range map[string]string{open: "plan.md", other: "secret.md"} {
		if links, err := f.PageLinks(t.Context(), name, "pages/budget.md"); err != nil || len(links) != 1 || links[0].File != want {
			t.Errorf("%s: %+v %v, want %s", name, links, err, want)
		}
	}
}

func TestPageSnippet(t *testing.T) {
	for _, tc := range []struct{ name, content, word, want string }{
		{"marks", "## Costs\n\n> - [ ] Pay *the* __deposit__ for ~~old~~ `due_date`", "deposit", "Costs Pay the deposit for old due_date"},
		{"links", "See [Budget](https://hidden.example/a) and ![Plan](x.png) and [[Paint]]", "budget", "See Budget and Plan and Paint"},
		{"table and divider", "Rent | Paid\n--- | :---:\n900 | yes\n\n---\n\nEnd", "rent", "Rent Paid 900 yes End"},
		{"code fence", "```go\nfmt.Println()\n```", "println", "fmt.Println()"},
		// The small letter of Ⱥ is a byte longer, so byte positions in the lower-case text do not fit the page.
		{"letters that change size", strings.Repeat("Ⱥ", 100) + "Näher", "näher", "…" + strings.Repeat("Ⱥ", 48) + "Näher"},
		{"long text", strings.Repeat("水", 400), "missing", strings.Repeat("水", 160) + "…"},
	} {
		if got := pageSnippet(tc.content, []string{tc.word}); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSearchSnippetLeavesOutTheTitle(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Search", "blank")
	writeSearchPage(t, filepath.Join(root, name, "pages"), "budget.md", "# Budget\n\nRent is 900.", 1)
	got, err := f.SearchPages(t.Context(), "budget", nil)
	if err != nil || len(got.Results) != 1 || got.Results[0].Title != "Budget" || got.Results[0].Snippet != "Rent is 900." {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestLinkLine(t *testing.T) {
	for _, tc := range []struct {
		content string
		linked  bool
	}{
		{"[Budget](budget.md)", true},
		{"[Budget](./budget.md#costs)", true},
		{"[Budget](budget.md \"Our costs\")", true},
		{"[[House Budget]]", true},
		{"[[budget#costs|the costs]]", true},
		{"- Money\n    - [[budget]]", true},
		{"- Money\n\n    [[budget]]", true},
		{"Some text\n    [[budget]]", true},
		{"`code` then [[budget]]", true},
		{"```\ncode\n```\n[[budget]]", true},
		{"```inline``` [[budget]]", true},
		{"```\n[[budget]]\n```", false},
		{"- item\n  ```\n  [[budget]]\n  ```", false},
		{"> ```\n> [[budget]]\n> ```", false},
		{"````\n```\n[[budget]]\n````", false},
		{"~~~\n```\n[[budget]]\n~~~", false},
		{"Text\n\n    [[budget]]\n\n    [[budget]]", false},
		{"\t[[budget]]", false},
		{"# Costs\n    [[budget]]", false},
		{"`[[budget]]` and ``[Budget](budget.md)``", false},
		{"![Budget](budget.md)", false},
		{"[Budget](../budget.md)", false},
		{"[Budget](https://example.com/budget.md)", false},
		{"[Budget](my-budget.md)", false},
		{"[[]] [[#costs]]", false},
	} {
		if line := linkLine(tc.content, "budget.md", PageList{}.linkNames("budget.md", "House budget")); (line != "") != tc.linked {
			t.Errorf("%q: got line %q, want linked=%v", tc.content, line, tc.linked)
		}
	}
}

func TestPageLinks(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Home", "blank")
	dir := filepath.Join(root, name, "pages")
	writeSearchPage(t, dir, "budget.md", "# House budget\n[[budget]]", 1)
	for file, body := range map[string]string{"a.md": "See [Budget](budget.md) now.\n[[budget]]", "b.md": "[[House budget]]", "c.md": "[[budget]]", "d.md": "[Money](./budget.md#costs)", "e.md": "[Budget](budget.md#costs)", "skip.md": "`[[budget]]`\n~~~go\n[[budget]]\n~~~\n```\n[Budget](budget.md)\n```\n    [[budget]]\n[Else](../budget.md)\n[Other](https://site/budget.md)"} {
		writeSearchPage(t, dir, file, body, 1)
	}
	links, err := f.PageLinks(t.Context(), name, "pages/budget.md")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, link := range links {
		files = append(files, link.File)
	}
	if !slices.Equal(files, []string{"a.md", "b.md", "c.md", "d.md", "e.md"}) || links[0].Snippet != "See Budget now." {
		t.Fatalf("%+v", links)
	}
	if _, err := f.PageLinks(t.Context(), name, "pages/missing.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatal(err)
	}
}

// The canvas and Linked from agree on the page a name means, also when two pages have the same name.
func TestLinksToASharedNameGoToOnePage(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Home", "blank")
	dir := filepath.Join(root, name, "pages")
	for file, body := range map[string]string{
		"beds.md": "# Beds", "a-plan.md": "# Beds", "one.md": "# Twins", "two.md": "# Twins",
		"links.md": "# Links\n[[Beds]]", "twins.md.md": "# Other\n[[Twins]]",
	} {
		writeSearchPage(t, dir, file, body, 1)
	}
	_, canvas, err := f.PagesWithLinks(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(canvas["pages/links.md"], []string{"beds.md"}) || !slices.Equal(canvas["pages/twins.md.md"], []string{"one.md"}) {
		t.Fatalf("canvas = %q", canvas)
	}
	for _, target := range []string{"beds.md", "a-plan.md", "one.md", "two.md"} {
		var want []string
		for from, to := range canvas {
			if slices.Contains(to, target) {
				want = append(want, from)
			}
		}
		links, err := f.PageLinks(t.Context(), name, "pages/"+target)
		if err != nil {
			t.Fatal(err)
		}
		incoming, err := f.IncomingPages(t.Context(), name, target, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		if len(links) != len(want) || len(incoming.Pages) != len(want) || len(want) > 0 && ("pages/"+links[0].File != want[0] || incoming.Pages[0].Path != want[0]) {
			t.Errorf("%s: canvas %q, page %+v, asset %+v", target, want, links, incoming.Pages)
		}
	}
}

func TestPagesWithLinks(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Home", "blank")
	dir := filepath.Join(root, name, "pages")
	mustAddPicture(t, f, name, uploadOne, "Kitchen plan.png", pngOf(100, "plan"))
	for file, body := range map[string]string{
		"budget.md": "---\ntype: decision\n---\n# House budget\n[[budget]] itself, [no page](gone.md), [web](https://example.com/plan.md)",
		"plan.md":   "# Plan\n[[House budget]] and [again](budget.md#costs), ![Kitchen](Kitchen%20plan.png), [[Tiles|the tiles]]\n```\n[[welcome]]\n```",
		"tiles.md":  "# Budget\nSee [[budget]]. A file name comes before a title.\n[Up](../plan.md) `[[plan]]`",
	} {
		writeSearchPage(t, dir, file, body, 1)
	}
	list, links, err := f.PagesWithLinks(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"pages/plan.md": {"budget.md", "Kitchen plan.png", "tiles.md"}, "pages/tiles.md": {"budget.md"}}
	if len(list.Pages) != 4 || !maps.EqualFunc(links, want, slices.Equal) {
		t.Fatalf("got %v, want %v", links, want)
	}

	var many strings.Builder
	for i := range maxListedLinks + 5 {
		file := fmt.Sprintf("n%d.md", i)
		writeSearchPage(t, dir, file, "# N", 1)
		fmt.Fprintf(&many, "[[n%d]]\n", i)
	}
	writeSearchPage(t, dir, "many.md", many.String(), 1)
	if _, links, err = f.PagesWithLinks(t.Context(), name); err != nil || len(links["pages/many.md"]) != maxListedLinks {
		t.Fatalf("got %d links, err %v", len(links["pages/many.md"]), err)
	}

	for i := range maxNotebookLinks/maxListedLinks + 1 {
		writeSearchPage(t, dir, fmt.Sprintf("n%d.md", i), many.String(), 1)
	}
	if _, links, err = f.PagesWithLinks(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, files := range links {
		total += len(files)
	}
	if total != maxNotebookLinks {
		t.Fatalf("got %d links in the notebook", total)
	}
}

// The text of a very large notebook is not all kept in memory. Every page is still listed.
func TestPagesWithLinksOfALargeNotebook(t *testing.T) {
	root := t.TempDir()
	f := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, f, "Large", "blank")
	dir := filepath.Join(root, name, "pages")
	link := "[[welcome]]\n"
	writeSearchPage(t, dir, "a-first.md", link, 1)
	for i := range maxSearchBytes / MaxPageBytes {
		writeSearchPage(t, dir, fmt.Sprintf("big%d.md", i), link+strings.Repeat("[", MaxPageBytes-len(link)), 1)
	}
	writeSearchPage(t, dir, "z-last.md", link, 1)
	list, links, err := f.PagesWithLinks(t.Context(), name)
	if err != nil || len(list.Pages) != maxSearchBytes/MaxPageBytes+3 || len(links["pages/a-first.md"]) != 1 || links["pages/z-last.md"] != nil {
		t.Fatalf("%d pages, %v %v", len(list.Pages), links, err)
	}
	if _, contents, err := f.scanPages(t.Context(), name, maxSearchBytes); err != nil || len(contents) != maxSearchBytes/MaxPageBytes {
		t.Fatalf("kept %d pages, %v", len(contents), err)
	}

	// A page that is not read still keeps its own name from a title that is the same.
	writeSearchPage(t, dir, "a-title.md", "# Z-last\n", 1)
	writeSearchPage(t, dir, "a-link.md", "[[Z-last]]\n", 1)
	for target, want := range map[string]int{"a-title.md": 0, "z-last.md": 1} {
		links, err := f.PageLinks(t.Context(), name, "pages/"+target)
		if err != nil || len(links) != want {
			t.Errorf("%s: %+v %v", target, links, err)
		}
	}
}
