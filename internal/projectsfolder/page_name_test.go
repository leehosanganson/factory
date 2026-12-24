package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// humanNames are page file names a person writes. Each holds something that Git, a web address, Markdown or a shell
// could read as more than a letter.
var humanNames = []string{
	"Opening hours.md", "Café – Plan (2027).md", "100% [draft] #1.md", "日本語.md", "Q&A + Tom's list!.md", "Mr. Smith; notes, v1.2.md",
}

func TestPageNameRule(t *testing.T) {
	joined := string([]rune{0x1f469, 0x1f3fd, emojiJoiner, 0x1f373})
	valid := append([]string{
		"plan.md", "plan-2026.md", "a_b.c.md", "x.md", "_index.md", "(old).md", "#1.md", "Straße.md", "مرحبا.md", "Команда.md", "हिन्दी.md",
		"5 € & more.md", "Party " + string(rune(0x1f389)) + ".md", joined + ".md", "Love " + string([]rune{0x2764, emojiStyle}) + ".md",
		"Step 1" + string([]rune{emojiStyle, keycapMark}) + ".md", "icon.md", "console.md", "com10.md", "Community.md",
		strings.Repeat("a", 120) + ".md", strings.Repeat("é", 100) + ".md",
	}, humanNames...)
	for _, file := range valid {
		if !ValidPagePath("pages/"+file) || !ValidNewPagePath("pages/"+file) {
			t.Errorf("%q is refused", file)
		}
	}
	hidden := func(r rune) string { return "a" + string(r) + "b.md" }
	refused := []string{
		"", ".md", "..md", "...md", ". .md", " a.md", ".a.md", "-a.md", "~a.md", "a .md", "Plan..md", "a.MD", "a.txt", "a", "a/b.md", `a\b.md`, "a:b.md",
		"a*.md", "a?.md", `"a".md`, "<a>.md", "a|b.md", "a\nb.md", "a\tb.md", "a\x00b.md", "a\x1b[31mb.md", "a\xffb.md",
		norm.NFD.String("Café.md"), string([]rune{0x212b}) + ".md",
		hidden(0x202e), hidden(0x200b), hidden(0x200c), hidden(0x200e), hidden(0x2066), hidden(0xfeff), hidden(0x00ad), hidden(0x034f), hidden(0x3164), hidden(0x2800),
		hidden(0x00a0), hidden(0x2009), hidden(0x3000), hidden(0x2028), hidden(0x2029), hidden(0xe000), hidden(0x85), hidden(0xe0041), hidden(0x0378),
		hidden(emojiJoiner), hidden(emojiStyle), string([]rune{0x1f469, emojiJoiner}) + ".md",
		"CON.md", "Nul.md", "AUX.notes.md", "Com1.md", "LPT9.md",
		"id_Plan.md", "ID_rsa.md", "My.ENV.md", "Key.Pem.md", "a b.npmrc.md",
		strings.Repeat("a", 121) + ".md", strings.Repeat("é", 101) + ".md", strings.Repeat("日", 67) + ".md",
	}
	for _, file := range refused {
		if ValidPagePath("pages/"+file) || ValidNewPagePath("pages/"+file) {
			t.Errorf("%q is accepted", file)
		}
	}
	for _, path := range []string{"Opening hours.md", "Pages/Opening hours.md", "pages/sub/Opening hours.md", "/pages/Opening hours.md", "pages/../Opening hours.md"} {
		if ValidPagePath(path) {
			t.Errorf("%q is accepted", path)
		}
	}
	// These were page names before, so a page that has one stays a page. Factory makes no new ones.
	for _, file := range []string{"con.md", "com1.md", "plan..md", "aux.notes.md"} {
		if !ValidPagePath("pages/"+file) || ValidNewPagePath("pages/"+file) {
			t.Errorf("%q: valid %v, valid for a new page %v; want true and false", file, ValidPagePath("pages/"+file), ValidNewPagePath("pages/"+file))
		}
	}
}

func TestPageFileName(t *testing.T) {
	long := strings.Repeat("日", 80)
	for _, tc := range []struct {
		title   string
		attempt int
		want    string
	}{
		{"Opening hours", 1, "Opening hours.md"},
		{"Opening hours", 2, "Opening hours 2.md"},
		{"Opening hours.md", 3, "Opening hours 3.md"},
		{norm.NFD.String("Café – Plan (2027)"), 1, "Café – Plan (2027).md"},
		{"100% [draft] #1", 1, "100% [draft] #1.md"},
		{"日本語", 1, "日本語.md"},
		{"  Tea \t and\n cake  ", 1, "Tea and cake.md"},
		{"Kitchen: costs 9/10 at 10:30?", 1, "Kitchen costs 9-10 at 10-30.md"},
		{`..\..\etc/passwd`, 1, "etc-passwd.md"},
		{"-rf ~", 1, "rf ~.md"},
		{"The end...", 1, "The end.md"},
		{"a" + string(rune(0x202e)) + "b", 1, "ab.md"},
		{"Cook " + string([]rune{0x1f469, emojiJoiner, 0x1f373}), 1, "Cook " + string([]rune{0x1f469, emojiJoiner, 0x1f373}) + ".md"},
		{"con", 1, "Page con.md"},
		{"con", 2, "con 2.md"},
		{"id_card", 1, "Page id_card.md"},
		{"my.env", 1, "Untitled.md"},
		{"???", 1, "Untitled.md"},
		{"", 2, "Untitled 2.md"},
		{strings.Repeat("a", 200), 1, strings.Repeat("a", 120) + ".md"},
		{strings.Repeat("a", 200), 12, strings.Repeat("a", 117) + " 12.md"},
		{long, 1, strings.Repeat("日", 66) + ".md"},
		{long, 2, strings.Repeat("日", 66) + " 2.md"},
	} {
		if got := PageFileName(tc.title, tc.attempt); got != tc.want {
			t.Errorf("PageFileName(%q, %d) = %q, want %q", tc.title, tc.attempt, got, tc.want)
		}
	}
}

func fileOf(page Page) string { return strings.TrimPrefix(page.Path, "pages/") }

// Everything a notebook does with a page works with a name a person writes, for a page Factory makes and for a file
// that was put in the folder.
func TestPagesWithHumanNames(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Shop", "blank")
	dir := notebookDirFor(root, name)
	// Read as a pattern, "100% [draft] #1.md" is this page.
	if _, err := folder.SavePage(ctx, name, "pages/100% d #1.md", "# Other\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	for i, file := range humanNames {
		path := "pages/" + file
		first := "First\n"
		if i%2 == 0 {
			if _, err := folder.SavePage(ctx, name, path, first, "", ActorYou, "Start it"); err != nil {
				t.Fatalf("%s: create: %v", file, err)
			}
		} else {
			writeFile(t, filepath.Join(dir, path), first)
		}
		page, content, err := folder.ReadPage(ctx, name, path)
		if err != nil || content != first || page.Path != path || page.Title != strings.TrimSuffix(file, ".md") {
			t.Fatalf("%s: read = %+v %q %v", file, page, content, err)
		}
		saved, err := folder.SavePage(ctx, name, path, "Second needle @2027-01-02\n", page.Hash, ActorYou, "Change it")
		if err != nil {
			t.Fatalf("%s: save: %v", file, err)
		}
		if _, err := folder.SavePage(ctx, name, path, "Late\n", page.Hash, ActorYou, ""); !errors.Is(err, ErrPageChanged) {
			t.Fatalf("%s: save on an old version = %v", file, err)
		}
		if _, err := folder.SavePage(ctx, name, path, "New\n", "", ActorYou, ""); !errors.Is(err, ErrPageExists) {
			t.Fatalf("%s: make it again = %v", file, err)
		}
		history, err := folder.PageHistory(ctx, name, path)
		if err != nil || len(history.Versions) != 2 || history.Versions[0].Description != "Change it" {
			t.Fatalf("%s: history = %+v %v", file, history, err)
		}
		if _, old, err := folder.ReadVersion(ctx, name, path, history.Versions[1].ID); err != nil || old != first {
			t.Fatalf("%s: old version = %q %v", file, old, err)
		}
		restored, err := folder.RestoreVersion(ctx, name, path, history.Versions[1].ID, saved.Hash)
		if err != nil || restored.Hash != page.Hash {
			t.Fatalf("%s: restore = %+v %v", file, restored, err)
		}
		if _, err := folder.SavePage(ctx, name, path, "Second needle @2027-01-02\n", restored.Hash, ActorYou, ""); err != nil {
			t.Fatal(err)
		}
	}
	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Skipped) != 0 {
		t.Fatalf("list = %+v %v", list, err)
	}
	exported, err := folder.ExportPages(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	found, err := folder.SearchPages(ctx, "needle", nil)
	if err != nil {
		t.Fatal(err)
	}
	reminders, err := folder.PageReminders(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range humanNames {
		if !slices.ContainsFunc(list.Pages, func(page Page) bool { return fileOf(page) == file }) {
			t.Errorf("the list has no %q", file)
		}
		if !slices.ContainsFunc(exported, func(page PageText) bool { return page.File == file && strings.Contains(page.Content, "needle") }) {
			t.Errorf("the download has no %q", file)
		}
		if !slices.ContainsFunc(found.Results, func(result SearchResult) bool { return result.File == file }) {
			t.Errorf("the search has no %q", file)
		}
		if !slices.ContainsFunc(reminders.Reminders, func(reminder PageReminder) bool {
			return strings.HasSuffix(reminder.Page, file) && reminder.Date == "2027-01-02"
		}) {
			t.Errorf("the reminders have no %q: %+v", file, reminders)
		}
	}
	assertCleanTree(t, dir)
}

// Files whose names are refused are named as not shown, and stop nothing else.
func TestRefusedNamesLeaveTheNotebookWorking(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Mixed", "blank")
	dir := notebookDirFor(root, name)
	refused := []string{norm.NFD.String("Café.md"), "a" + string(rune(0x202e)) + "b.md", "-rf.md", "what?.md", "two\nlines.md", "..md"}
	for _, file := range refused {
		writeFile(t, filepath.Join(dir, "pages", file), "needle\n")
	}
	writeFile(t, filepath.Join(dir, "pages", "Opening hours.md"), "needle\n")
	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Pages) != 2 || len(list.Skipped) != len(refused) {
		t.Fatalf("list = %+v %v", list, err)
	}
	if found, err := folder.SearchPages(ctx, "needle", nil); err != nil || len(found.Results) != 1 {
		t.Fatalf("search = %+v %v", found, err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/Plan B.md", "# Plan B\n", "", ActorYou, ""); err != nil {
		t.Fatalf("save beside refused names: %v", err)
	}
	for _, file := range refused {
		if _, _, err := folder.ReadPage(ctx, name, "pages/"+file); !errors.Is(err, ErrBadPageName) {
			t.Errorf("read %q = %v", file, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "pages", file)); err != nil {
			t.Errorf("%q is gone: %v", file, err)
		}
	}
	// Making the page would replace the file with the other form of the accent on a Mac.
	if _, err := folder.SavePage(ctx, name, "pages/Café.md", "x", "", ActorYou, ""); !errors.Is(err, ErrPageExists) {
		t.Fatalf("make Café.md beside its other form = %v, want ErrPageExists", err)
	}
}

// Two names that are one file on a Mac cannot both be made in Factory. Where both are already there, both are pages.
func TestPageNamesThatDifferOnlyInCase(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Twins", "blank")
	dir := notebookDirFor(root, name)
	page, err := folder.SavePage(ctx, name, "pages/Opening hours.md", "one\n", "", ActorYou, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/opening Hours.md", "two\n", "", ActorYou, ""); !errors.Is(err, ErrPageExists) {
		t.Fatalf("make a twin = %v, want ErrPageExists", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/opening Hours.md", "two\n", page.Hash, ActorYou, ""); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("save to a twin that is not there = %v, want ErrPageNotFound", err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/opening Hours.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("read a twin that is not there = %v, want ErrPageNotFound", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/con.md", "x", "", ActorYou, ""); !errors.Is(err, ErrBadPageName) {
		t.Fatalf("make con.md = %v, want ErrBadPageName", err)
	}

	writeFile(t, filepath.Join(dir, "pages", "OPENING HOURS.md"), "two\n")
	if entries, err := os.ReadDir(filepath.Join(dir, "pages")); err != nil || len(entries) != 3 {
		t.Skip("this disk holds the two names as one file")
	}
	for file, want := range map[string]string{"Opening hours.md": "one\n", "OPENING HOURS.md": "two\n"} {
		page, content, err := folder.ReadPage(ctx, name, "pages/"+file)
		if err != nil || content != want {
			t.Fatalf("%s = %q %v", file, content, err)
		}
		if _, err := folder.SavePage(ctx, name, "pages/"+file, want+"more\n", page.Hash, ActorYou, ""); err != nil {
			t.Fatalf("save %s: %v", file, err)
		}
	}
	if list, err := folder.ListPages(ctx, name); err != nil || len(list.Pages) != 3 {
		t.Fatalf("list = %+v %v", list, err)
	}
}

func TestPageLinksToHumanNames(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Links", "blank")
	pages := filepath.Join(notebookDirFor(root, name), "pages")
	links := map[string][]string{
		"Opening hours.md":           {"[Hours](Opening%20hours.md)", "[Hours](<Opening hours.md>)", "[Hours](./Opening%20hours.md#monday)", "[[Opening hours]]", "[[opening hours#Monday|Hours]]"},
		"Café – Plan (2027).md":      {"[Plan](Caf%C3%A9%20%E2%80%93%20Plan%20%282027%29.md)", "[Plan](Caf%C3%A9%20%E2%80%93%20Plan%20(2027).md)", "[Plan](<Café – Plan (2027).md>)", "[Plan](<" + norm.NFD.String("Café – Plan (2027).md") + ">)"},
		"100% [draft] #1.md":         {"[Draft](100%25%20%5Bdraft%5D%20%231.md)", "[Draft](<100%25 [draft] %231.md>)", "[Draft](<100% [draft] #1.md>)", "[[100% [draft] #1]]"},
		"日本語.md":                     {"[Japanese](日本語.md)", "[Japanese](%E6%97%A5%E6%9C%AC%E8%AA%9E.md)"},
		"Q&A + Tom's list!.md":       {"[Q](Q%26A%20%2B%20Tom's%20list!.md)", "[Q](<Q&A + Tom's list!.md>)"},
		"Mr. Smith; notes, v1.2.md":  {"[Smith](Mr.%20Smith%3B%20notes%2C%20v1.2.md)"},
		"plain.md":                   {"[Plain](plain.md)", `[Plain](plain.md "A title")`, "[Plain](./plain.md#a-(b))"},
		"Nothing links here (1).md":  {},
		"Opening.md":                 {},
		"Q&A.md":                     {},
		"Something (else) at all.md": {},
	}
	i := 0
	want := map[string][]string{}
	for file, lines := range links {
		writeSearchPage(t, pages, file, "Text\n", 1)
		for _, line := range lines {
			i++
			from := "from " + strings.Repeat("i", i) + ".md"
			writeSearchPage(t, pages, from, "Before\n\nSee "+line+" for it.\n", 1)
			want[file] = append(want[file], from)
		}
	}
	for file := range links {
		got, err := folder.PageLinks(t.Context(), name, "pages/"+file)
		if err != nil {
			t.Fatal(err)
		}
		var from []string
		for _, match := range got {
			from = append(from, match.File)
			if !strings.HasPrefix(match.Snippet, "See ") || !strings.HasSuffix(match.Snippet, " for it.") || strings.Contains(match.Snippet, "](") {
				t.Errorf("%s: snippet %q", file, match.Snippet)
			}
		}
		slices.Sort(from)
		slices.Sort(want[file])
		if !slices.Equal(from, want[file]) {
			t.Errorf("%s is linked from %q, want %q", file, from, want[file])
		}
	}
}

// An agent's result with human names is reviewed, kept, chosen, combined and restored like any other.
func TestResultsWithHumanNames(t *testing.T) {
	ctx := t.Context()
	folder, name, dir := resultFixture(t)
	const changed, added, removed = "pages/Café – Plan (2027).md", "pages/日本語.md", "pages/100% [draft] #1.md"
	for _, path := range []string{changed, removed, "pages/100% d #1.md"} {
		if _, err := folder.SavePage(ctx, name, path, "one\ntwo\n", "", ActorYou, ""); err != nil {
			t.Fatal(err)
		}
	}
	edit := func() {
		writeFile(t, filepath.Join(dir, changed), "one\nTWO\n")
		writeFile(t, filepath.Join(dir, added), "# New\n")
		if err := os.Remove(filepath.Join(dir, removed)); err != nil {
			t.Fatal(err)
		}
	}
	publishTestResult(t, dir, testShortID, edit)
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil || len(review.Pages) != 3 {
		t.Fatalf("review = %+v %v", review, err)
	}
	for path, status := range map[string]string{changed: "changed", added: "added", removed: "removed"} {
		if page := reviewPageByPath(t, review, path); page.Status != status || page.Problem != "" || len(page.Regions) != 1 {
			t.Fatalf("%s = %+v", path, page)
		}
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Work"); err != nil {
		t.Fatalf("keep: %v", err)
	}
	if got := pageText(t, dir, "Café – Plan (2027).md"); got != "one\nTWO\n" {
		t.Fatalf("kept text = %q", got)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if pageText(t, dir, "Café – Plan (2027).md") != "one\ntwo\n" || pageText(t, dir, "日本語.md") != "" || pageText(t, dir, "100% [draft] #1.md") != "one\ntwo\n" {
		t.Fatal("restore did not put every page back")
	}
	assertCleanTree(t, dir)

	const second = "2b3c4d5e"
	publishTestResult(t, dir, second, edit)
	page, _, err := folder.ReadPage(ctx, name, changed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, changed, "ONE\ntwo\n", page.Hash, ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	var clash *ClashError
	if err := folder.KeepResult(ctx, name, second, "Work"); !errors.As(err, &clash) || !slices.Equal(clash.Pages, []string{changed}) {
		t.Fatalf("keep a clash = %v", err)
	}
	dest := t.TempDir()
	if err := folder.PrepareCombine(ctx, name, second, dest, "Work"); err != nil {
		t.Fatalf("combine: %v", err)
	}
	for file, want := range map[string]string{"before": "one\ntwo\n", "yours": "ONE\ntwo\n", "factory": "one\nTWO\n"} {
		if got, err := os.ReadFile(filepath.Join(dest, CombineDirName, "Café – Plan (2027)."+file+".md")); err != nil || string(got) != want {
			t.Fatalf("%s = %q %v", file, got, err)
		}
	}
	if err := folder.ChooseResult(ctx, name, second, ChooseBoth, "Work", ""); err != nil {
		t.Fatalf("choose both: %v", err)
	}
	if got := pageText(t, dir, "Café – Plan (2027).md"); !strings.HasPrefix(got, "ONE\ntwo\n") || !strings.HasSuffix(got, "one\nTWO\n") {
		t.Fatalf("both = %q", got)
	}
	assertCleanTree(t, dir)
}

// skipOneFileForTwoCases skips a test that needs two names that differ only in case, on a disk that has no such names.
func skipOneFileForTwoCases(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "")
	if _, err := os.Lstat(filepath.Join(dir, "A")); err == nil {
		t.Skip("this disk holds the two names as one file")
	}
}

// Going back to the version before a result does not bring a page back beside a new page with the same name in
// other capitals, because a Mac holds the two as one file.
func TestRestoreRefusesATakenName(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, func() {
		if err := os.Remove(filepath.Join(dir, "pages", "extra.md")); err != nil {
			t.Fatal(err)
		}
	})
	if err := folder.KeepResult(ctx, name, testShortID, "Work"); err != nil {
		t.Fatal(err)
	}
	page, err := folder.SavePage(ctx, name, "pages/Extra.md", "Mine\n", "", ActorYou, "")
	if err != nil {
		t.Fatal(err)
	}
	var changed *ChangedSinceKeepError
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); !errors.As(err, &changed) || !slices.Equal(changed.Pages, []string{"pages/Extra.md"}) {
		t.Fatalf("restore = %v, want a refusal that names Extra.md", err)
	}
	if now, content, err := folder.ReadPage(ctx, name, "pages/Extra.md"); err != nil || content != "Mine\n" || now.Hash != page.Hash {
		t.Fatalf("the new page = %q %v", content, err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/extra.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("the old page = %v, want ErrPageNotFound", err)
	}
	assertCleanTree(t, dir)
}

// Going back also undoes a result that only changed the capitals of a page's name.
func TestRestoreAChangeOfCapitals(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	skipOneFileForTwoCases(t)
	publishTestResult(t, dir, testShortID, func() {
		if err := os.Rename(filepath.Join(dir, "pages", "extra.md"), filepath.Join(dir, "pages", "Extra.md")); err != nil {
			t.Fatal(err)
		}
	})
	if err := folder.KeepResult(ctx, name, testShortID, "Work"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatal(err)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/extra.md"); err != nil || content != "# Extra\n" {
		t.Fatalf("the page = %q %v", content, err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/Extra.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("the renamed page = %v, want ErrPageNotFound", err)
	}
}

// A page an agent adds under a name that another page has on a Mac is left out, and the other pages can be kept.
func TestResultPagesWithATakenName(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	skipOneFileForTwoCases(t)
	if _, err := folder.SavePage(ctx, name, "pages/Opening hours.md", "Mine\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	publishTestResult(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "pages", "opening hours.md"), "Theirs\n")
		writeFile(t, filepath.Join(dir, "pages", "con.md"), "Device\n")
		writeFile(t, filepath.Join(dir, "pages", "Plan B.md"), "Good\n")
		writeFile(t, filepath.Join(dir, "pages", "plan b.md"), "Twin of a new page\n")
	})
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"pages/opening hours.md": problemPageTwin, "pages/con.md": problemPageNewName, "pages/Plan B.md": "", "pages/plan b.md": problemPageTwin} {
		if got := reviewPageByPath(t, review, path).Problem; got != want {
			t.Errorf("%s: problem %q, want %q", path, got, want)
		}
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Work"); !errors.Is(err, ErrResultUnsupported) {
		t.Fatalf("keep all = %v, want ErrResultUnsupported", err)
	}
	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Work", ""); err != nil {
		t.Fatal(err)
	}
	list, err := folder.ListPages(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, page := range list.Pages {
		files = append(files, fileOf(page))
	}
	if want := []string{"Opening hours.md", "Plan B.md", "extra.md", "welcome.md"}; !slices.Equal(files, want) {
		t.Fatalf("pages = %q, want %q", files, want)
	}
	if got := pageText(t, dir, "Opening hours.md"); got != "Mine\n" {
		t.Fatalf("the page was replaced: %q", got)
	}

	// A result may change the capitals of a page's own name.
	const renamed = "2b3c4d5e"
	publishTestResult(t, dir, renamed, func() {
		if err := os.Rename(filepath.Join(dir, "pages", "extra.md"), filepath.Join(dir, "pages", "Extra.md")); err != nil {
			t.Fatal(err)
		}
	})
	if err := folder.KeepResult(ctx, name, renamed, "Work"); err != nil {
		t.Fatalf("keep a page with new capitals: %v", err)
	}
}
