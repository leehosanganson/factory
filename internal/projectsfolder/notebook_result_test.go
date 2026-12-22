package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// testShortID is the short ID of the result published in these tests.
const testShortID = "1a2b3c4d"

// resultFixture makes a notebook with a welcome page and an extra page, both saved by You.
func resultFixture(t *testing.T) (*Folder, string, string) {
	t.Helper()
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Plan", "blank")
	dir := notebookDirFor(root, name)
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\none\ntwo\nthree\nfour\n", welcome.Hash, ActorYou, "Write the plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/extra.md", "# Extra\n", "", ActorYou, "Add extra"); err != nil {
		t.Fatal(err)
	}
	return folder, name, dir
}

// publishTestResult makes one commit on the notebook's current version, as a job would, and
// saves it as the result under factory/<short>. The notebook's checkout is left as it was.
func publishTestResult(t *testing.T, dir, short string, edit func()) string {
	t.Helper()
	branch := testGit(t, dir, "symbolic-ref", "--short", "HEAD")
	base := testGit(t, dir, "rev-parse", "HEAD")
	testGit(t, dir, "checkout", "-q", "--detach", base)
	edit()
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-q", "-m", "Job result")
	tip := testGit(t, dir, "rev-parse", "HEAD")
	testGit(t, dir, "checkout", "-q", branch)
	testGit(t, dir, "update-ref", branchRef(short), tip)
	return tip
}

// editWelcomeAndAddNew changes two lines of the welcome page, adds a page and removes the extra page.
func editWelcomeAndAddNew(t *testing.T, dir string) func() {
	return func() {
		writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\none\nTWO\nthree\nFOUR\n")
		writeFile(t, filepath.Join(dir, "pages", "new.md"), "# New\n")
		if err := os.Remove(filepath.Join(dir, "pages", "extra.md")); err != nil {
			t.Fatal(err)
		}
	}
}

func welcomeEdited() string { return "# Welcome\n\none\nTWO\nthree\nFOUR\n" }

func headSubjectAndAuthor(t *testing.T, dir string) (string, string, string) {
	t.Helper()
	out := testGit(t, dir, "log", "-n", "1", "--format=%an%x1f%s%x1f%b")
	fields := strings.SplitN(out, "\x1f", 3)
	if len(fields) != 3 {
		t.Fatalf("log = %q", out)
	}
	return fields[0], fields[1], fields[2]
}

func assertCleanTree(t *testing.T, dir string) {
	t.Helper()
	if got := testGit(t, dir, "status", "--porcelain", "--untracked-files=all"); got != "" {
		t.Fatalf("notebook is not clean: %q", got)
	}
}

func reviewPageByPath(t *testing.T, review ReviewResult, path string) ReviewPage {
	t.Helper()
	for _, page := range review.Pages {
		if page.Path == path {
			return page
		}
	}
	t.Fatalf("review has no page %s: %+v", path, review.Pages)
	return ReviewPage{}
}

func TestReviewListsEveryRegionAndEveryPageChange(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))

	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if review.Truncated || review.Kept || len(review.Pages) != 3 {
		t.Fatalf("review = %+v", review)
	}
	welcome := reviewPageByPath(t, review, "pages/welcome.md")
	if welcome.Status != "changed" || len(welcome.Regions) != 2 {
		t.Fatalf("welcome = %+v", welcome)
	}
	first, second := welcome.Regions[0], welcome.Regions[1]
	if first.BeforeStart != 4 || first.BeforeEnd != 4 || first.Before != "two" || first.AfterStart != 4 || first.AfterEnd != 4 || first.After != "TWO" {
		t.Fatalf("first region = %+v", first)
	}
	if second.BeforeStart != 6 || second.BeforeEnd != 6 || second.Before != "four" || second.After != "FOUR" {
		t.Fatalf("second region = %+v", second)
	}
	added := reviewPageByPath(t, review, "pages/new.md")
	if added.Status != "added" || added.Title != "New" || len(added.Regions) != 1 || added.Regions[0].After != "# New" || added.Regions[0].BeforeEnd != 0 {
		t.Fatalf("added page = %+v", added)
	}
	removed := reviewPageByPath(t, review, "pages/extra.md")
	if removed.Status != "removed" || removed.Title != "Extra" || len(removed.Regions) != 1 || removed.Regions[0].Before != "# Extra" || removed.Regions[0].AfterEnd != 0 {
		t.Fatalf("removed page = %+v", removed)
	}
	assertCleanTree(t, dir)
}

func TestParseRegionsReadsInsertionsAndDeletions(t *testing.T) {
	diff := "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -3,0 +4,2 @@\n+a\n+b\n@@ -6,2 +7,0 @@\n-x\n-y\n\\ No newline at end of file\n"
	regions := parseRegions(diff)
	if len(regions) != 2 {
		t.Fatalf("regions = %+v", regions)
	}
	insert, remove := regions[0], regions[1]
	if insert.BeforeStart != 4 || insert.BeforeEnd != 3 || insert.AfterStart != 4 || insert.AfterEnd != 5 || insert.Before != "" || insert.After != "a\nb" {
		t.Fatalf("insertion = %+v", insert)
	}
	if remove.BeforeStart != 6 || remove.BeforeEnd != 7 || remove.AfterStart != 8 || remove.AfterEnd != 7 || remove.Before != "x\ny" || remove.After != "" {
		t.Fatalf("deletion = %+v", remove)
	}
}

func TestReviewTruncatesWhenTheChangedTextIsTooLong(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	long := func(c string) string { return strings.Repeat(c, 50000) }
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\n"+long("a")+"\nmiddle\n"+long("b")+"\n", welcome.Hash, ActorYou, "Long lines"); err != nil {
		t.Fatal(err)
	}
	publishTestResult(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\n"+long("c")+"\nmiddle\n"+long("d")+"\n")
	})

	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatal(err)
	}
	if !review.Truncated || review.TruncatedReason == "" {
		t.Fatalf("review not flagged as truncated: %+v", review)
	}
	page := reviewPageByPath(t, review, "pages/welcome.md")
	if len(page.Regions) != 1 || page.Regions[0].After != long("c") {
		t.Fatalf("regions before the cap = %d", len(page.Regions))
	}
}

func TestReviewFlagsFilesFactoryCannotKeep(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "notes.txt"), "outside the pages\n")
	})
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Pages) != 1 || review.Pages[0].Problem != problemOutsidePages {
		t.Fatalf("review = %+v", review)
	}
	before := testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.KeepResult(ctx, name, testShortID, "Notes"); !errors.Is(err, ErrResultUnsupported) {
		t.Fatalf("keep of outside-pages change = %v", err)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != before {
		t.Fatal("refused keep changed the notebook")
	}
}

// Each page Factory cannot keep is named with its own next step, and Keep refuses the whole result
// without changing the notebook.
func TestReviewNamesEachPageProblemAndKeepRefusesIt(t *testing.T) {
	cases := []struct {
		name string
		edit func(t *testing.T, dir string)
		want string
	}{
		{"link", func(t *testing.T, dir string) {
			if err := os.Symlink("welcome.md", filepath.Join(dir, "pages", "linked.md")); err != nil {
				t.Fatal(err)
			}
		}, problemPageLink},
		{"not text", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "pages", "binary.md"), "text\x00with a nul byte\n")
		}, problemPageNotText},
		{"too large", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "pages", "long.md"), strings.Repeat("a", MaxPageBytes+1))
		}, problemPageTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			folder, name, dir := resultFixture(t)
			ctx := context.Background()
			publishTestResult(t, dir, testShortID, func() { tc.edit(t, dir) })
			review, err := folder.ReviewResult(ctx, name, testShortID)
			if err != nil {
				t.Fatal(err)
			}
			var problems []string
			for _, page := range review.Pages {
				if page.Problem != "" {
					problems = append(problems, page.Problem)
				}
			}
			if len(problems) != 1 || problems[0] != tc.want {
				t.Fatalf("problems = %q, want [%q]", problems, tc.want)
			}
			before := testGit(t, dir, "rev-parse", "HEAD")
			if err := folder.KeepResult(ctx, name, testShortID, "Notes"); !errors.Is(err, ErrResultUnsupported) {
				t.Fatalf("keep = %v, want ErrResultUnsupported", err)
			}
			if testGit(t, dir, "rev-parse", "HEAD") != before {
				t.Fatal("refused keep changed the notebook")
			}
		})
	}
}

func TestKeepMergesACleanResultAsFactory(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))

	credits := EncodeContributors([]Contribution{{Person: "p1", Agent: "agent", Label: "Claude Code"}})
	if err := folder.KeepCombinedResult(ctx, name, testShortID, "Draft the plan", "", credits); err != nil {
		t.Fatal(err)
	}
	history, err := folder.PageHistory(ctx, name, "pages/welcome.md")
	if err != nil || history.Versions[0].Credits != credits {
		t.Fatalf("kept result: %+v %v", history, err)
	}
	author, subject, body := headSubjectAndAuthor(t, dir)
	if author != "Factory" || subject != "Kept Factory's changes: Draft the plan" || !strings.Contains(body, "Factory-Actor: factory") || !strings.Contains(body, "Factory-Kind: keep") {
		t.Fatalf("keep commit = %q %q %q", author, subject, body)
	}
	if parents := strings.Fields(testGit(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
		t.Fatalf("keep is not a merge: %v", parents)
	}
	page, content, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil || content != welcomeEdited() || page.Hash == "" {
		t.Fatalf("welcome after keep = %q %v", content, err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/extra.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("removed page after keep: %v", err)
	}
	assertCleanTree(t, dir)
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil || !review.Kept {
		t.Fatalf("review after keep = %+v, %v", review, err)
	}
}

func TestKeepCommitsOutsideEditsFirstAsYou(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	writeFile(t, filepath.Join(dir, "pages", "extra.md"), "# Extra edited outside\n")

	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err == nil {
		t.Fatal("keep over an outside edit of a page the result removes should refuse")
	} else if !errors.Is(err, ErrChangesClash) {
		t.Fatalf("keep = %v", err)
	}
	// The outside edit is committed as You even though the result is then refused as a clash.
	if got := testGit(t, dir, "log", "-n", "1", "--format=%an|%s"); got != "You|Edited outside Factory" {
		t.Fatalf("latest commit = %q", got)
	}
	assertCleanTree(t, dir)
}

func TestKeepWithOutsideEditsOnAnotherPage(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "pages", "new.md"), "# New\n")
	})
	writeFile(t, filepath.Join(dir, "pages", "extra.md"), "# Extra edited outside\n")

	if err := folder.KeepResult(ctx, name, testShortID, "Add a page"); err != nil {
		t.Fatalf("keep: %v", err)
	}
	if got := testGit(t, dir, "log", "--format=%an|%s", "-n", "3"); !strings.Contains(got, "You|Edited outside Factory") {
		t.Fatalf("history lacks the outside edit: %q", got)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/extra.md"); err != nil || content != "# Extra edited outside\n" {
		t.Fatalf("extra after keep = %q %v", content, err)
	}
	assertCleanTree(t, dir)
}

func TestKeepThatClashesLeavesTheTreeCleanAndRefuses(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	tip := publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\none\ntwo\nthree\nMINE\n", welcome.Hash, ActorYou, "My change"); err != nil {
		t.Fatal(err)
	}
	headBefore := testGit(t, dir, "rev-parse", "HEAD")

	err = folder.KeepResult(ctx, name, testShortID, "Draft the plan")
	var clash *ClashError
	if !errors.Is(err, ErrChangesClash) || !errors.As(err, &clash) {
		t.Fatalf("keep = %v", err)
	}
	if !slices.Equal(clash.Pages, []string{"pages/welcome.md"}) || clash.Theirs != tip || clash.Mine != headBefore || clash.Base == "" {
		t.Fatalf("clash = %+v", clash)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != headBefore {
		t.Fatal("refused keep moved the notebook")
	}
	assertCleanTree(t, dir)
	if _, content, _ := folder.ReadPage(ctx, name, "pages/welcome.md"); content != "# Welcome\n\none\ntwo\nthree\nMINE\n" {
		t.Fatalf("welcome changed by refused keep: %q", content)
	}
	if _, err := folder.ReviewResult(ctx, name, testShortID); err != nil {
		t.Fatalf("result gone after a refused keep: %v", err)
	}
}

func TestDiscardRemovesAnUnkeptResult(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))

	if err := folder.DiscardResult(ctx, name, testShortID); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if out, err := gitRaw(ctx, dir, "show-ref", "--verify", branchRef(testShortID)); err == nil {
		t.Fatalf("result ref still exists: %q", out)
	}
	if _, err := folder.ReviewResult(ctx, name, testShortID); !errors.Is(err, ErrResultMissing) {
		t.Fatalf("review after discard = %v", err)
	}
	if err := folder.DiscardResult(ctx, name, testShortID); !errors.Is(err, ErrResultMissing) {
		t.Fatalf("second discard = %v", err)
	}
}

func TestDiscardAfterKeepIsRefused(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatal(err)
	}
	if err := folder.DiscardResult(ctx, name, testShortID); !errors.Is(err, ErrResultKept) {
		t.Fatalf("discard after keep = %v", err)
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Again"); !errors.Is(err, ErrResultKept) {
		t.Fatalf("second keep = %v", err)
	}
	if err := folder.DiscardResult(ctx, name, testShortID); !errors.Is(err, ErrResultKept) || ErrResultKept.Error() != "This result is already kept. Use Restore instead." {
		t.Fatalf("discard message: %v", err)
	}
}

func TestRestoreBeforeResultPutsThePagesBackAsNewSave(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, content, _ := folder.ReadPage(ctx, name, "pages/welcome.md"); content != "# Welcome\n\none\ntwo\nthree\nfour\n" {
		t.Fatalf("welcome after restore = %q", content)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/new.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("added page after restore: %v", err)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/extra.md"); err != nil || content != "# Extra\n" {
		t.Fatalf("removed page after restore = %q %v", content, err)
	}
	author, subject, body := headSubjectAndAuthor(t, dir)
	if author != "You" || !strings.Contains(subject, "before Factory's result was kept") || !strings.Contains(body, "Factory-Restored: ") {
		t.Fatalf("restore commit = %q %q %q", author, subject, body)
	}
	if parents := strings.Fields(testGit(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 2 {
		t.Fatalf("restore rewrote history instead of adding a commit: %v", parents)
	}
	assertCleanTree(t, dir)
}

func TestRestoreBeforeResultRefusesWhenAPageChangedSinceTheKeep(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatal(err)
	}
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\nedited later\n", welcome.Hash, ActorYou, "Edit later"); err != nil {
		t.Fatal(err)
	}
	headBefore := testGit(t, dir, "rev-parse", "HEAD")

	err = folder.RestoreBeforeResult(ctx, name, testShortID)
	var changed *ChangedSinceKeepError
	if !errors.Is(err, ErrPagesChangedSince) || !errors.As(err, &changed) {
		t.Fatalf("restore = %v", err)
	}
	if !slices.Equal(changed.Pages, []string{"pages/welcome.md"}) {
		t.Fatalf("changed pages = %v", changed.Pages)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != headBefore {
		t.Fatal("refused restore changed the notebook")
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/new.md"); err != nil {
		t.Fatalf("a refused restore removed a page: %v", err)
	}
}

func TestRestoreBeforeResultNeedsAKeptResult(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); !errors.Is(err, ErrResultNotKept) {
		t.Fatalf("restore of an unkept result = %v", err)
	}
}

func TestResultIDsAndMissingResultsAreRefused(t *testing.T) {
	folder, name, _ := resultFixture(t)
	ctx := context.Background()
	if _, err := folder.ReviewResult(ctx, name, "../etc"); !errors.Is(err, ErrBadInput) {
		t.Fatalf("bad short id = %v", err)
	}
	if err := folder.KeepResult(ctx, name, "zz", "x"); !errors.Is(err, ErrBadInput) {
		t.Fatalf("keep with bad id = %v", err)
	}
	if err := folder.KeepResult(ctx, name, "ffffffff", "x"); !errors.Is(err, ErrResultMissing) {
		t.Fatalf("keep of a missing result = %v", err)
	}
	if err := folder.DiscardResult(ctx, name, "ffffffff"); !errors.Is(err, ErrResultMissing) {
		t.Fatalf("discard of a missing result = %v", err)
	}
}

func TestKeepSubjectIsPlainAndShort(t *testing.T) {
	if got := keepSubject("  Draft\n the   plan "); got != "Kept Factory's changes: Draft the plan" {
		t.Fatalf("subject = %q", got)
	}
	if got := keepSubject(""); got != keepSubjectPrefix {
		t.Fatalf("empty request subject = %q", got)
	}
	if got := keepSubject(strings.Repeat("é", 200)); len([]rune(got)) > keepSubjectMax || !strings.HasSuffix(got, "…") {
		t.Fatalf("long single word subject = %q", got)
	}
}

func TestKeepSubjectCutsAtAWordBoundary(t *testing.T) {
	got := keepSubject(strings.Repeat("alpha beta ", 20))
	if len([]rune(got)) > keepSubjectMax || !strings.HasSuffix(got, "…") {
		t.Fatalf("subject = %q", got)
	}
	whole := strings.TrimSuffix(got, "…")
	if !strings.HasSuffix(whole, " alpha") && !strings.HasSuffix(whole, " beta") && !strings.HasSuffix(whole, "changes") {
		t.Fatalf("subject cut inside a word: %q", got)
	}
	if got := keepSubject(strings.Repeat("x", 100)); got != "Kept Factory's changes…" {
		t.Fatalf("a word longer than the limit = %q", got)
	}
}

func TestReviewOverTwoHundredFilesStillShowsRegions(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, func() {
		for i := 0; i < MaxNotebookPages+1; i++ {
			writeFile(t, filepath.Join(dir, "pages", "many-"+strconv.Itoa(i+1000)+".md"), "# Many\nline\n")
		}
	})
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatal(err)
	}
	if !review.Truncated || !strings.Contains(review.TruncatedReason, strconv.Itoa(MaxNotebookPages)) || len(review.Pages) != MaxNotebookPages {
		t.Fatalf("review = truncated %v reason %q pages %d", review.Truncated, review.TruncatedReason, len(review.Pages))
	}
	for _, page := range []ReviewPage{review.Pages[0], review.Pages[len(review.Pages)-1]} {
		if len(page.Regions) == 0 {
			t.Fatalf("listed page %s has no regions", page.Path)
		}
	}
}

func TestRestoreBeforeRollsBackWhenAPageWriteFails(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatal(err)
	}
	restoreWriteFault = func(path string) error {
		if path == "pages/welcome.md" {
			return errors.New("disk full")
		}
		return nil
	}
	defer func() { restoreWriteFault = nil }()

	if err := folder.RestoreBeforeResult(ctx, name, testShortID); !errors.Is(err, ErrUnsupportedLayout) {
		t.Fatalf("restore with a failing write = %v", err)
	}
	assertCleanTree(t, dir)
	if _, content, err := folder.ReadPage(ctx, name, "pages/welcome.md"); err != nil || content != welcomeEdited() {
		t.Fatalf("welcome after rollback = %q %v", content, err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/extra.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("restored extra page survived the rollback: %v", err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/new.md"); err != nil {
		t.Fatalf("added page lost by the rollback: %v", err)
	}
}

func TestRestoreBeforeAfterLaterUnrelatedSaves(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/other.md", "# Other\n", "", ActorYou, "Add other"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore after an unrelated save: %v", err)
	}
	if _, content, _ := folder.ReadPage(ctx, name, "pages/welcome.md"); content != "# Welcome\n\none\ntwo\nthree\nfour\n" {
		t.Fatalf("welcome after restore = %q", content)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/other.md"); err != nil || content != "# Other\n" {
		t.Fatalf("unrelated page after restore = %q %v", content, err)
	}
	assertCleanTree(t, dir)
}

func TestKeptThenRestoredResultSaysSo(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatal(err)
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); !errors.Is(err, ErrResultRestored) {
		t.Fatalf("keep after restore = %v", err)
	}
	if err := folder.DiscardResult(ctx, name, testShortID); !errors.Is(err, ErrResultRestored) {
		t.Fatalf("discard after restore = %v", err)
	}
}

func TestKeepIgnoresLeftoverSaveFiles(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	writeFile(t, filepath.Join(dir, "pages", ".save-stale.tmp"), "half written")
	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); err != nil {
		t.Fatalf("keep with a leftover save file = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pages", ".save-stale.tmp")); err != nil {
		t.Fatalf("leftover save file was removed by keep: %v", err)
	}
}
