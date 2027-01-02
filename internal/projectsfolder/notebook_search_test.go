package projectsfolder

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// linksTo lists the pages that link to target, as the notes of the database answer for the page.
func (notes notesOf) linksTo(t *testing.T, target string) []PageMatch {
	t.Helper()
	title := ""
	for _, page := range notes.list.Pages {
		if page.Path == target {
			title = page.Title
		}
	}
	links, err := notes.list.PageLinks(t.Context(), notes.contents, target, title)
	if err != nil {
		t.Fatal(err)
	}
	return links
}

func TestSearchNamesThePageTypeAndLeavesOutTheTitle(t *testing.T) {
	notes := pagesOf(map[string]string{
		"pages/paint.md":   "---\ntype: decision\nowner: Ana\n---\n\n# Paint\n\nBlue it is.\n",
		"pages/budget.md":  "# Budget\n\nRent is 900.",
		"pages/welcome.md": "# Welcome\n",
	})
	kinds := map[string]string{}
	for _, page := range notes.list.Pages {
		kinds[page.Path] = page.Type
	}
	if kinds["pages/paint.md"] != "decision" || kinds["pages/welcome.md"] != "note" {
		t.Errorf("types %v", kinds)
	}
	for q, want := range map[string]PageMatch{"blue": {File: "paint.md", Title: "Paint", Type: "decision", Snippet: "Blue it is."}, "budget": {File: "budget.md", Title: "Budget", Type: "note", Snippet: "Rent is 900."}} {
		search := NewPageSearch(q)
		for _, page := range notes.list.Pages {
			search.Add("shop", "Shop", page, notes.contents[page.Path])
		}
		if found := search.Finish(); len(found.Results) != 1 || found.Results[0].PageMatch != want {
			t.Errorf("%s: %+v", q, found)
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
	pages := map[string]string{"pages/budget.md": "# House budget\n[[budget]]"}
	for file, body := range map[string]string{"a.md": "See [Budget](budget.md) now.\n[[budget]]", "b.md": "[[House budget]]", "c.md": "[[budget]]", "d.md": "[Money](./budget.md#costs)", "e.md": "[Budget](budget.md#costs)", "skip.md": "`[[budget]]`\n~~~go\n[[budget]]\n~~~\n```\n[Budget](budget.md)\n```\n    [[budget]]\n[Else](../budget.md)\n[Other](https://site/budget.md)"} {
		pages["pages/"+file] = body
	}
	links := pagesOf(pages).linksTo(t, "pages/budget.md")
	var files []string
	for _, link := range links {
		files = append(files, link.File)
	}
	if !slices.Equal(files, []string{"a.md", "b.md", "c.md", "d.md", "e.md"}) || links[0].Snippet != "See Budget now." {
		t.Fatalf("%+v", links)
	}
}

// The canvas and Linked from agree on the page a name means, also when two pages have the same name.
func TestLinksToASharedNameGoToOnePage(t *testing.T) {
	notes := pagesOf(map[string]string{
		"pages/beds.md": "# Beds", "pages/a-plan.md": "# Beds", "pages/one.md": "# Twins", "pages/two.md": "# Twins",
		"pages/links.md": "# Links\n[[Beds]]", "pages/twins.md.md": "# Other\n[[Twins]]",
	})
	canvas, err := notes.list.FileLinks(t.Context(), notes.contents)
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
		links := notes.linksTo(t, "pages/"+target)
		incoming := notes.list
		if err := incoming.KeepIncoming(t.Context(), notes.contents, target, "", func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if len(links) != len(want) || len(incoming.Pages) != len(want) || len(want) > 0 && ("pages/"+links[0].File != want[0] || incoming.Pages[0].Path != want[0]) {
			t.Errorf("%s: canvas %q, page %+v, asset %+v", target, want, links, incoming.Pages)
		}
	}
}

func TestFileLinks(t *testing.T) {
	pages := map[string]string{
		"pages/budget.md":  "---\ntype: decision\n---\n# House budget\n[[budget]] itself, [no page](gone.md), [web](https://example.com/plan.md)",
		"pages/plan.md":    "# Plan\n[[House budget]] and [again](budget.md#costs), ![Kitchen](Kitchen%20plan.png), [[Tiles|the tiles]]\n```\n[[welcome]]\n```",
		"pages/tiles.md":   "# Budget\nSee [[budget]]. A file name comes before a title.\n[Up](../plan.md) `[[plan]]`",
		"pages/welcome.md": "# Welcome",
	}
	withPicture := func() notesOf {
		notes := pagesOf(maps.Clone(pages))
		notes.list.Pictures = []Picture{{File: "Kitchen plan.png"}}
		return notes
	}
	notes := withPicture()
	links, err := notes.list.FileLinks(t.Context(), notes.contents)
	want := map[string][]string{"pages/plan.md": {"budget.md", "Kitchen plan.png", "tiles.md"}, "pages/tiles.md": {"budget.md"}}
	if err != nil || notes.list.Truncated || !maps.EqualFunc(links, want, slices.Equal) {
		t.Fatalf("got %v, want %v, %v", links, want, err)
	}

	var many strings.Builder
	for i := range maxListedLinks + 5 {
		file := fmt.Sprintf("n%d.md", i)
		pages["pages/"+file] = "# N"
		fmt.Fprintf(&many, "[[n%d]]\n", i)
	}
	pages["pages/many.md"] = many.String()
	notes = withPicture()
	if links, err = notes.list.FileLinks(t.Context(), notes.contents); err != nil || len(links["pages/many.md"]) != maxListedLinks || !notes.list.Truncated {
		t.Fatalf("got %d links, err %v", len(links["pages/many.md"]), err)
	}

	for i := range maxNotebookLinks/maxListedLinks + 1 {
		pages[fmt.Sprintf("pages/n%d.md", i)] = many.String()
	}
	notes = withPicture()
	if links, err = notes.list.FileLinks(t.Context(), notes.contents); err != nil {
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
