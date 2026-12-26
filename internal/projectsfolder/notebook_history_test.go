package projectsfolder

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// historyDescriptions is each version's who and description, newest first, for comparison.
func historyDescriptions(list VersionList) []string {
	out := make([]string, 0, len(list.Versions))
	for _, version := range list.Versions {
		out = append(out, version.Who+"|"+version.Description)
	}
	return out
}

// A history lists the saves by You and by Factory, newest first. Both trailer spellings that
// Factory writes are read: the first commit is Factory/created and a page Factory creates is
// factory/create. An unknown author has no name.
func TestPageHistoryReadsWhoMadeEachVersion(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "History", "blank")
	dir := notebookDirFor(root, name)

	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Pages) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	welcome := list.Pages[0]
	yours, err := folder.SavePage(ctx, name, welcome.Path, "# Mine\n", welcome.Hash, ActorYou, "You wrote the welcome")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, welcome.Path, "# Factory\n", yours.Hash, ActorFactory, "Factory tidied the welcome"); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/new.md", "# New\n", "", ActorFactory, ""); err != nil {
		t.Fatal(err)
	}
	if got := testGit(t, dir, "log", "--format=%B", "-n", "1", "--", "pages/new.md"); !strings.Contains(got, "Factory-Actor: factory") || !strings.Contains(got, "Factory-Kind: create") {
		t.Fatalf("factory create trailers = %q", got)
	}

	history, err := folder.PageHistory(ctx, name, welcome.Path)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	want := []string{"Factory|Factory tidied the welcome", BeforeNames + "|You wrote the welcome", "Factory|Notebook created"}
	if got := historyDescriptions(history); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("history = %q, want %q", got, want)
	}
	if history.Truncated {
		t.Fatal("a short history reported as truncated")
	}
	if history.Versions[0].Time.IsZero() || !ValidVersionID(history.Versions[0].ID) {
		t.Fatalf("version has no time or id: %+v", history.Versions[0])
	}

	created, err := folder.PageHistory(ctx, name, "pages/new.md")
	if err != nil || len(created.Versions) != 1 || created.Versions[0].Who != "Factory" {
		t.Fatalf("created page history = %+v err=%v", created, err)
	}
}

// A Keep is a merge. It shows once, as one version of the page, and the commits it brought in
// from the side branch do not appear as separate versions.
func TestPageHistoryShowsAMergeOnce(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Merged", "blank")
	dir := notebookDirFor(root, name)
	list, _ := folder.ListPages(ctx, name)
	welcome := list.Pages[0]

	testGit(t, dir, "checkout", "-q", "-b", "side")
	writeFile(t, dir+"/pages/welcome.md", "# Side\n")
	testGit(t, dir, "commit", "-q", "-am", "Side work")
	testGit(t, dir, "checkout", "-q", "main")
	writeFile(t, dir+"/pages/other.md", "# Other\n")
	testGit(t, dir, "add", "pages/other.md")
	testGit(t, dir, "commit", "-q", "-m", "Main work")
	testGit(t, dir, "merge", "-q", "--no-ff", "-m", "Kept the side work", "side")

	history, err := folder.PageHistory(ctx, name, welcome.Path)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	seen := map[string]int{}
	for _, version := range history.Versions {
		seen[version.Description]++
	}
	if seen["Kept the side work"] != 1 || seen["Side work"] != 0 {
		t.Fatalf("merge versions = %v in %+v", seen, history.Versions)
	}
	if history.Versions[0].Description != "Kept the side work" {
		t.Fatalf("newest version = %+v", history.Versions[0])
	}
	if history.Versions[0].Added != 1 || history.Versions[0].Removed != 3 {
		t.Fatalf("a merge does not count the lines it brought in: %+v", history.Versions[0])
	}
}

// Each version says how many lines it added and removed. Blank lines alone count as nothing, and the version still
// shows, with who made it.
func TestPageHistoryCountsLines(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Counted", "blank")
	hash, credit := "", EncodeContributors([]Contribution{{Person: "mira", Name: "Mira"}})
	for _, text := range []string{"One\nTwo\n", "One\nThree\nFour\n", "One\n\n\nThree\nFour\n", "One\n"} {
		saved, err := folder.SavePage(ctx, name, "pages/counted.md", text, hash, ActorYou, "", credit)
		if err != nil {
			t.Fatal(err)
		}
		hash = saved.Hash
	}
	history, err := folder.PageHistory(ctx, name, "pages/counted.md")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, version := range history.Versions {
		got = append(got, fmt.Sprintf("+%d -%d", version.Added, version.Removed))
		if credits := DecodeContributors(version.Credits); len(credits) != 1 || credits[0].Name != "Mira" {
			t.Errorf("the makers of %+v were lost", version)
		}
	}
	if len(got) != 4 || got[1] != "+0 -0" || got[2] != "+2 -1" || got[3] != "+2 -0" || history.Versions[0].Added != 0 || history.Versions[0].Removed < 2 {
		t.Fatalf("counts = %q", got)
	}
}

// A page's first version counts all its lines, in the notebook's first commit and under a name with a space.
func TestPageHistoryCountsTheFirstVersion(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "First", "blank")
	if _, err := folder.SavePage(ctx, name, "pages/Opening hours.md", "Monday\nTuesday\nFriday\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	for path, added := range map[string]int{"pages/welcome.md": 3, "pages/Opening hours.md": 3} {
		history, err := folder.PageHistory(ctx, name, path)
		if err != nil || len(history.Versions) != 1 {
			t.Fatalf("%s: history = %+v err=%v", path, history, err)
		}
		if first := history.Versions[0]; first.Added != added || first.Removed != 0 {
			t.Errorf("%s: counts = +%d -%d, want +%d -0", path, first.Added, first.Removed, added)
		}
	}
}

// Reading a version returns the page as it was then and changes nothing.
func TestReadVersionReturnsTheOldContent(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Reading", "blank")
	dir := notebookDirFor(root, name)
	list, _ := folder.ListPages(ctx, name)
	welcome := list.Pages[0]
	original := testGit(t, dir, "rev-parse", "HEAD")
	if _, err := folder.SavePage(ctx, name, welcome.Path, "# Changed\n", welcome.Hash, ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	before := testGit(t, dir, "rev-parse", "HEAD")

	version, content, err := folder.ReadVersion(ctx, name, welcome.Path, original)
	if err != nil {
		t.Fatalf("read version: %v", err)
	}
	if content == "# Changed\n" || version.ID != original {
		t.Fatalf("old version = %+v content=%q", version, content)
	}
	if after := testGit(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatal("reading a version changed the notebook")
	}
}

// Restoring a version saves its content as a new save by You, with a trailer naming the version.
func TestRestoreVersionSavesOldContentAsYou(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Restoring", "blank")
	dir := notebookDirFor(root, name)
	list, _ := folder.ListPages(ctx, name)
	welcome := list.Pages[0]
	original := testGit(t, dir, "rev-parse", "HEAD")
	_, oldContent, err := folder.ReadVersion(ctx, name, welcome.Path, original)
	if err != nil {
		t.Fatal(err)
	}
	edited, err := folder.SavePage(ctx, name, welcome.Path, "# Edited\n", welcome.Hash, ActorFactory, "Factory edited the welcome")
	if err != nil {
		t.Fatal(err)
	}

	restored, err := folder.RestoreVersion(ctx, name, welcome.Path, original, edited.Hash)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Hash != welcome.Hash {
		t.Fatalf("restored hash = %s, want the original %s", restored.Hash, welcome.Hash)
	}
	_, content, err := folder.ReadPage(ctx, name, welcome.Path)
	if err != nil || content != oldContent {
		t.Fatalf("content after restore = %q err=%v, want %q", content, err, oldContent)
	}
	message := testGit(t, dir, "log", "-1", "--format=%an <%ae>|%B")
	if !strings.HasPrefix(message, "You <you@localhost>|") || !strings.Contains(message, "Factory-Kind: restore") || !strings.Contains(message, "Factory-Restored: "+original) {
		t.Fatalf("restore commit = %q", message)
	}
	history, err := folder.PageHistory(ctx, name, welcome.Path)
	if err != nil || history.Versions[0].Who != BeforeNames {
		t.Fatalf("history after restore = %+v err=%v", history, err)
	}
}

// A restore made on a stale base is refused like a stale save, and the page is unchanged.
func TestRestoreVersionOnStaleBaseIsRefused(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Stale restore", "blank")
	dir := notebookDirFor(root, name)
	list, _ := folder.ListPages(ctx, name)
	welcome := list.Pages[0]
	original := testGit(t, dir, "rev-parse", "HEAD")
	if _, err := folder.SavePage(ctx, name, welcome.Path, "# Newer\n", welcome.Hash, ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	before := testGit(t, dir, "rev-parse", "HEAD")

	_, err := folder.RestoreVersion(ctx, name, welcome.Path, original, welcome.Hash)
	if !errors.Is(err, ErrPageChanged) {
		t.Fatalf("stale restore err = %v, want ErrPageChanged", err)
	}
	if after := testGit(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatal("a refused restore changed the notebook")
	}
	if _, content, _ := folder.ReadPage(ctx, name, welcome.Path); content != "# Newer\n" {
		t.Fatalf("page after refused restore = %q", content)
	}
	if _, err := folder.RestoreVersion(ctx, name, welcome.Path, original, ""); !errors.Is(err, ErrBadInput) {
		t.Fatalf("restore without a base = %v, want ErrBadInput", err)
	}
}

// Version ids must be full hex commit ids that touch the page. Anything else is not found, and
// a page name that is not valid is refused as a bad name.
func TestVersionIDsAndPagesAreValidated(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Validated", "house-renovation")
	dir := notebookDirFor(root, name)
	list, _ := folder.ListPages(ctx, name)
	if len(list.Pages) < 2 {
		t.Fatalf("template pages = %+v", list.Pages)
	}
	first, second := list.Pages[0], list.Pages[1]
	firstCommit := testGit(t, dir, "log", "-1", "--format=%H", "--", first.Path)
	secondOnly, err := folder.SavePage(ctx, name, second.Path, "# Only the second\n", second.Hash, ActorYou, "")
	if err != nil {
		t.Fatal(err)
	}
	otherCommit := testGit(t, dir, "rev-parse", "HEAD")

	badIDs := []string{
		"", "abc", strings.ToUpper(firstCommit), firstCommit[:12], "../../" + firstCommit,
		"0000000000000000000000000000000000000000", "zz" + firstCommit[2:],
		testGit(t, dir, "rev-parse", "HEAD^{tree}"),
		otherCommit,
	}
	for _, id := range badIDs {
		if _, _, err := folder.ReadVersion(ctx, name, first.Path, id); !errors.Is(err, ErrVersionNotFound) {
			t.Fatalf("ReadVersion(%q) err = %v, want ErrVersionNotFound", id, err)
		}
		if _, err := folder.RestoreVersion(ctx, name, first.Path, id, first.Hash); !errors.Is(err, ErrVersionNotFound) {
			t.Fatalf("RestoreVersion(%q) err = %v, want ErrVersionNotFound", id, err)
		}
	}
	if _, _, err := folder.ReadVersion(ctx, name, "pages/../plan.md", firstCommit); !errors.Is(err, ErrBadPageName) {
		t.Fatalf("bad page name err = %v", err)
	}
	if _, err := folder.PageHistory(ctx, name, "pages/.env.md"); !errors.Is(err, ErrBadPageName) {
		t.Fatalf("secret-looking page name err = %v", err)
	}
	if _, _, err := folder.ReadVersion(ctx, name, first.Path, secondOnly.Hash); !errors.Is(err, ErrVersionNotFound) {
		t.Fatalf("a page hash used as a version err = %v", err)
	}
}

// History is bounded: at most MaxHistoryVersions are returned, and Truncated says more exist.
func TestPageHistoryIsBounded(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Long", "blank")
	list, _ := folder.ListPages(ctx, name)
	page := list.Pages[0]
	hash := page.Hash
	for i := range MaxHistoryVersions + 4 {
		saved, err := folder.SavePage(ctx, name, page.Path, fmt.Sprintf("# Version %d\n", i), hash, ActorYou, "")
		if err != nil {
			t.Fatal(err)
		}
		hash = saved.Hash
	}
	history, err := folder.PageHistory(ctx, name, page.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Versions) != MaxHistoryVersions || !history.Truncated {
		t.Fatalf("bounded history: %d versions truncated=%v", len(history.Versions), history.Truncated)
	}
	if history.Versions[0].Description != fmt.Sprintf("Edited Version %d", MaxHistoryVersions+3) {
		t.Fatalf("newest first: %+v", history.Versions[0])
	}
}

// The new messages avoid the words the wording rules forbid.
func TestHistoryErrorsUsePlainWords(t *testing.T) {
	if got := ErrVersionNotFound.Error(); notebookWordings.MatchString(got) {
		t.Fatalf("message %q uses a banned word", got)
	}
}

func TestContributorsStayInOneTrailer(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	page, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	credits := EncodeContributors([]Contribution{{Person: "p1", Name: "Factory-Restored: forged"}, {Person: "p2", Agent: "agent", Label: "Claude Code"}})
	page, err = folder.SavePage(ctx, name, page.Path, "# Saved", page.Hash, ActorYou, "", credits)
	if err != nil {
		t.Fatal(err)
	}
	msg := testGit(t, dir, "log", "-1", "--format=%B")
	if credits == "" || !strings.Contains(msg, "Factory-Contributors: "+credits) || strings.Contains(msg, "Factory-Restored:") {
		t.Fatalf("message %q", msg)
	}
	for _, bad := range []string{"Mira\nFactory-Kind: keep", "a@b", strings.Repeat("x", 10000)} {
		if EncodeContributors([]Contribution{{Person: "p", Name: bad}}) != "" || EncodeContributors([]Contribution{{Person: bad}}) != "" {
			t.Fatal("accepted unsafe identity")
		}
	}
	for i, bad := range []string{credits + ", " + credits, credits + "\nFactory-Actor: factory", "bad!", strings.Repeat("x", 1<<18)} {
		page, err = folder.SavePage(ctx, name, page.Path, fmt.Sprintf("# Edit %d", i), page.Hash, ActorYou, "", bad)
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := folder.PageHistory(ctx, name, page.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list.Versions[:4] {
		if v.Credits != "" || v.Who != BeforeNames {
			t.Fatalf("unsafe version: %+v", v)
		}
	}
	v, _, err := folder.ReadVersion(ctx, name, page.Path, list.Versions[4].ID)
	if err != nil || v.Credits != credits {
		t.Fatalf("read version: %+v %v", v, err)
	}
}

func TestParseVersionRecordCapsLongDescriptions(t *testing.T) {
	long := strings.Repeat("é", 500)
	record := strings.Join([]string{strings.Repeat("a", 40), "2026-12-11T10:00:00Z", "Someone <s@example.com>", long}, "\x1f")
	version, err := parseVersionRecord(record)
	if err != nil {
		t.Fatalf("parseVersionRecord: %v", err)
	}
	if got := utf8.RuneCountInString(version.Description); got != 72 {
		t.Fatalf("description has %d characters, want 72", got)
	}
	if version.Who != BeforeNames {
		t.Fatalf("who = %q, want unknown", version.Who)
	}
}
