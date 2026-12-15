package projectsfolder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mixedResultEdit changes the welcome page, adds a page and removes the extra page, which Factory
// can keep, and adds a page that is a link to another file, which it cannot.
func mixedResultEdit(t *testing.T, dir string) func() {
	return func() {
		editWelcomeAndAddNew(t, dir)()
		if err := os.Symlink("welcome.md", filepath.Join(dir, "pages", "linked.md")); err != nil {
			t.Fatal(err)
		}
	}
}

// Keep of the pages that can be kept commits only those pages: the page with a problem keeps the
// notebook's version, which is none, and the result is one merge that counts as kept.
func TestKeepSupportedPagesCommitsOnlyThePagesThatCanBeKept(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, mixedResultEdit(t, dir))

	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); !errors.Is(err, ErrResultUnsupported) {
		t.Fatalf("whole-result keep of a mixed result = %v, want ErrResultUnsupported", err)
	}
	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", ""); err != nil {
		t.Fatalf("keep supported pages: %v", err)
	}

	author, subject, body := headSubjectAndAuthor(t, dir)
	if author != "Factory" || subject != "Kept Factory's changes: Draft the plan" || !strings.Contains(body, "Factory-Kind: keep") {
		t.Fatalf("keep commit = %q %q %q", author, subject, body)
	}
	if parents := strings.Fields(testGit(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
		t.Fatalf("keep is not a merge: %v", parents)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/welcome.md"); err != nil || content != welcomeEdited() {
		t.Fatalf("welcome after keep = %q %v", content, err)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/new.md"); err != nil || content != "# New\n" {
		t.Fatalf("new page after keep = %q %v", content, err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/extra.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("removed page after keep: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "pages", "linked.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("left-out link page was written: %v", err)
	}
	assertCleanTree(t, dir)

	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil || !review.Kept {
		t.Fatalf("review after partial keep = %+v, %v", review, err)
	}
	if got := reviewPageByPath(t, review, "pages/linked.md").Problem; got != problemPageLink {
		t.Fatalf("left-out page problem = %q", got)
	}
}

// Restore-before after a partial Keep puts back exactly the state before the Keep: the same tree.
func TestRestoreAfterKeepSupportedPagesReturnsToThePriorState(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, mixedResultEdit(t, dir))
	treeBefore := testGit(t, dir, "rev-parse", "HEAD^{tree}")

	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", ""); err != nil {
		t.Fatalf("keep supported pages: %v", err)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore before: %v", err)
	}
	if got := testGit(t, dir, "rev-parse", "HEAD^{tree}"); got != treeBefore {
		t.Fatalf("tree after restore = %s, want the tree before the keep %s", got, treeBefore)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/welcome.md"); err != nil || content != "# Welcome\n\none\ntwo\nthree\nfour\n" {
		t.Fatalf("welcome after restore = %q %v", content, err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/extra.md"); err != nil {
		t.Fatalf("extra after restore: %v", err)
	}
	assertCleanTree(t, dir)
	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", ""); !errors.Is(err, ErrResultRestored) {
		t.Fatalf("keep after restore = %v, want ErrResultRestored", err)
	}
}

// A result with no page that can be kept, or with more than MaxNotebookPages files, is refused, and
// the notebook does not change. A file outside pages/ is left out like a page with a problem, so it
// alone does not refuse the Keep, but it does not count as a page that can be kept.
func TestKeepSupportedPagesRefusesWhatCannotBeLeftOut(t *testing.T) {
	cases := []struct {
		name string
		edit func(t *testing.T, dir string) func()
	}{
		{"only a file outside pages", func(t *testing.T, dir string) func() {
			return func() {
				writeFile(t, filepath.Join(dir, "notes.txt"), "outside the pages\n")
			}
		}},
		{"too many files", func(t *testing.T, dir string) func() {
			return func() {
				writeFile(t, filepath.Join(dir, "pages", "new.md"), "# New\n")
				for i := range MaxNotebookPages {
					writeFile(t, filepath.Join(dir, "notes", fmt.Sprintf("note-%03d.txt", i)), "outside the pages\n")
				}
			}
		}},
		{"outside pages with a page with a problem", func(t *testing.T, dir string) func() {
			return func() {
				writeFile(t, filepath.Join(dir, "notes.txt"), "outside the pages\n")
				if err := os.Symlink("welcome.md", filepath.Join(dir, "pages", "linked.md")); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"only a page with a problem", func(t *testing.T, dir string) func() {
			return func() {
				if err := os.Symlink("welcome.md", filepath.Join(dir, "pages", "linked.md")); err != nil {
					t.Fatal(err)
				}
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			folder, name, dir := resultFixture(t)
			ctx := context.Background()
			publishTestResult(t, dir, testShortID, tc.edit(t, dir))
			before := testGit(t, dir, "rev-parse", "HEAD")
			if err := folder.KeepSupportedPages(ctx, name, testShortID, "Notes", ""); !errors.Is(err, ErrResultUnsupported) {
				t.Fatalf("keep supported pages = %v, want ErrResultUnsupported", err)
			}
			if testGit(t, dir, "rev-parse", "HEAD") != before {
				t.Fatal("refused keep changed the notebook")
			}
			assertCleanTree(t, dir)
		})
	}
}

// outsideResultEdit makes a result that changes files outside pages/ as well as pages: it changes the
// notebook's metadata, adds a note at the notebook's top, a combine helper file and a page in a
// folder under pages/, and makes the page edits of editWelcomeAndAddNew, which Factory can keep.
func outsideResultEdit(t *testing.T, dir string) func() {
	return func() {
		editWelcomeAndAddNew(t, dir)()
		writeFile(t, filepath.Join(dir, ".factory", "notebook.json"), "{\"kind\":\"changed by the agent\"}\n")
		writeFile(t, filepath.Join(dir, "notes.txt"), "outside the pages\n")
		writeFile(t, filepath.Join(dir, CombineDirName, "notes.md"), "# Helper\n")
		writeFile(t, filepath.Join(dir, "pages", "sub", "deep.md"), "# Deep\n")
	}
}

// A file outside pages/ is left out like a page with a problem: the plain Keep still refuses the
// result, and the partial Keep keeps only the pages, never writes an outside file, and is one version
// that restore-before undoes exactly.
func TestKeepSupportedPagesLeavesOutFilesOutsidePages(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, outsideResultEdit(t, dir))
	headBefore := testGit(t, dir, "rev-parse", "HEAD")
	treeBefore := testGit(t, dir, "rev-parse", "HEAD^{tree}")
	metaBefore, err := os.ReadFile(filepath.Join(dir, ".factory", "notebook.json"))
	if err != nil {
		t.Fatal(err)
	}

	if err := folder.KeepResult(ctx, name, testShortID, "Draft the plan"); !errors.Is(err, ErrResultUnsupported) {
		t.Fatalf("whole-result keep with a file outside pages = %v, want ErrResultUnsupported", err)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != headBefore {
		t.Fatal("refused whole-result keep changed the notebook")
	}
	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", ""); err != nil {
		t.Fatalf("keep supported pages: %v", err)
	}

	kept := testGit(t, dir, "diff", "--name-only", "--no-renames", "HEAD^1", "HEAD")
	if got, want := strings.Fields(kept), []string{"pages/extra.md", "pages/new.md", "pages/welcome.md"}; !slices.Equal(got, want) {
		t.Fatalf("files the keep changed = %v, want %v", got, want)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/welcome.md"); err != nil || content != welcomeEdited() {
		t.Fatalf("welcome after keep = %q %v", content, err)
	}
	if _, content, err := folder.ReadPage(ctx, name, "pages/new.md"); err != nil || content != "# New\n" {
		t.Fatalf("new page after keep = %q %v", content, err)
	}
	for _, left := range []string{"notes.txt", CombineDirName, filepath.Join("pages", "sub")} {
		if _, err := os.Lstat(filepath.Join(dir, left)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left-out %s was written: %v", left, err)
		}
	}
	if meta, err := os.ReadFile(filepath.Join(dir, ".factory", "notebook.json")); err != nil || string(meta) != string(metaBefore) {
		t.Fatalf("notebook metadata after keep = %q %v, want %q", meta, err, metaBefore)
	}
	assertCleanTree(t, dir)

	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil || !review.Kept {
		t.Fatalf("review after partial keep = %+v, %v", review, err)
	}
	for _, left := range []string{".factory/notebook.json", "notes.txt", CombineDirName + "/notes.md", "pages/sub/deep.md"} {
		if got := reviewPageByPath(t, review, left).Problem; got != problemOutsidePages {
			t.Fatalf("left-out %s problem = %q", left, got)
		}
	}

	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore before: %v", err)
	}
	if got := testGit(t, dir, "rev-parse", "HEAD^{tree}"); got != treeBefore {
		t.Fatalf("tree after restore = %s, want the tree before the keep %s", got, treeBefore)
	}
	assertCleanTree(t, dir)
}

// A clash on a file outside pages/ that Keep would leave out still refuses the whole Keep, as a clash
// on any changed file does.
func TestKeepSupportedPagesRefusesAClashOnALeftOutFile(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, outsideResultEdit(t, dir))
	writeFile(t, filepath.Join(dir, "notes.txt"), "my own notes\n")
	testGit(t, dir, "add", "notes.txt")
	testGit(t, dir, "commit", "-q", "-m", "My notes")
	headBefore := testGit(t, dir, "rev-parse", "HEAD")

	err := folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", "")
	var clash *ClashError
	if !errors.Is(err, ErrChangesClash) || !errors.As(err, &clash) {
		t.Fatalf("keep supported pages = %v, want a clash", err)
	}
	if !slices.Equal(clash.Pages, []string{"notes.txt"}) {
		t.Fatalf("clash pages = %v", clash.Pages)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != headBefore {
		t.Fatal("refused keep moved the notebook")
	}
	assertCleanTree(t, dir)
}

// A clash is still refused when Keep leaves pages out: a page of the result that changed in the
// notebook stops the whole Keep, as it does for a whole-result Keep.
func TestKeepSupportedPagesStillRefusesAClash(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	tip := publishTestResult(t, dir, testShortID, mixedResultEdit(t, dir))
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\none\ntwo\nthree\nMINE\n", welcome.Hash, ActorYou, "My change"); err != nil {
		t.Fatal(err)
	}
	headBefore := testGit(t, dir, "rev-parse", "HEAD")

	err = folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", "")
	var clash *ClashError
	if !errors.Is(err, ErrChangesClash) || !errors.As(err, &clash) {
		t.Fatalf("keep supported pages = %v, want a clash", err)
	}
	if !slices.Equal(clash.Pages, []string{"pages/welcome.md"}) || clash.Theirs != tip || clash.Mine != headBefore {
		t.Fatalf("clash = %+v", clash)
	}
	if testGit(t, dir, "rev-parse", "HEAD") != headBefore {
		t.Fatal("refused keep moved the notebook")
	}
	assertCleanTree(t, dir)
}

// A Keep of a result whose pages can all be kept is the whole-result Keep: one merge of the result.
func TestKeepSupportedPagesOfACleanResultIsTheWholeKeep(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))

	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Draft the plan", ""); err != nil {
		t.Fatalf("keep supported pages: %v", err)
	}
	if _, subject, _ := headSubjectAndAuthor(t, dir); subject != "Kept Factory's changes: Draft the plan" {
		t.Fatalf("subject = %q", subject)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/extra.md"); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("removed page after keep: %v", err)
	}
	assertCleanTree(t, dir)
}
