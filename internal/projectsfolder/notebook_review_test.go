package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A tracked page edited outside Factory must not break the next save. The porcelain path
// keeps its leading space, so the change is committed as You and the save succeeds.
func TestSaveAfterTrackedPageEditedOutside(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Tracked", "house-renovation")
	dir := notebookDirFor(root, name)
	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Pages) < 2 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	edited, other := list.Pages[0], list.Pages[1]
	writeFile(t, filepath.Join(dir, edited.Path), "# Edited outside\n")

	if _, err := folder.SavePage(ctx, name, other.Path, "# Changed\n", other.Hash, ActorYou, "Change the other page"); err != nil {
		t.Fatalf("save after an outside edit: %v", err)
	}
	if got := testGit(t, dir, "log", "--format=%an|%s|%b", "-n", "2"); !strings.Contains(got, "You|Edited outside Factory") {
		t.Fatalf("history does not keep the outside edit: %q", got)
	}
	if got := testGit(t, dir, "show", "HEAD~1:"+edited.Path); got != "# Edited outside" {
		t.Fatalf("outside edit content in history = %q", got)
	}
}

// A file in pages/ that is not a valid page is skipped with a plain reason. The valid pages
// still list, the save still works, and the skipped file stays on disk uncommitted.
func TestListSkipsInvalidEntriesAndSaveStillWorks(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Mixed", "blank")
	dir := notebookDirFor(root, name)
	writeFile(t, filepath.Join(dir, "pages", "Upper?.md"), "# Upper\n")
	writeFile(t, filepath.Join(dir, "pages", ".DS_Store"), "junk")
	writeFile(t, filepath.Join(dir, "pages", "binary.md"), "text\x00binary")
	writeFile(t, filepath.Join(dir, "pages", "big.md"), strings.Repeat("a", MaxPageBytes+1))
	if err := os.Mkdir(filepath.Join(dir, "pages", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	list, err := folder.ListPages(ctx, name)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Pages) != 1 || list.Pages[0].Path != "pages/welcome.md" {
		t.Fatalf("valid pages = %+v", list.Pages)
	}
	problems := map[string]string{}
	for _, skipped := range list.Skipped {
		problems[skipped.File] = skipped.Problem
	}
	want := map[string]string{
		"Upper?.md": problemPageName,
		".DS_Store": problemPageName,
		"binary.md": problemText,
		"big.md":    problemLarge,
		"sub":       problemFolder,
	}
	for file, problem := range want {
		if problems[file] != problem {
			t.Fatalf("skipped[%s] = %q, want %q (all: %+v)", file, problems[file], problem, list.Skipped)
		}
	}

	welcome := list.Pages[0]
	if _, err := folder.SavePage(ctx, name, welcome.Path, "# Still works\n", welcome.Hash, ActorYou, ""); err != nil {
		t.Fatalf("save with invalid entries present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pages", "Upper?.md")); err != nil {
		t.Fatalf("skipped file was removed: %v", err)
	}
	if got := testGit(t, dir, "ls-files", "pages"); strings.Contains(got, "Upper?.md") {
		t.Fatalf("skipped file was committed: %q", got)
	}
}

// A leftover save file older than a minute is removed and never blocks a save or counts
// toward the page limit. A fresh one is ignored, and it is not reported as a skipped page.
func TestLeftoverSaveFilesDoNotBlockOrCount(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Leftovers", "blank")
	dir := notebookDirFor(root, name)
	old := filepath.Join(dir, "pages", ".save-old.tmp")
	fresh := filepath.Join(dir, "pages", ".save-fresh.tmp")
	writeFile(t, old, "partial")
	writeFile(t, fresh, "partial")
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Skipped) != 0 || len(list.Pages) != 1 {
		t.Fatalf("list with leftovers: %+v err=%v", list, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old leftover was not removed: %v", err)
	}
	welcome := list.Pages[0]
	if _, err := folder.SavePage(ctx, name, welcome.Path, "# Saved\n", welcome.Hash, ActorYou, ""); err != nil {
		t.Fatalf("save with a fresh leftover present: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh leftover should be left alone: %v", err)
	}
}

// Saving the content a page already has succeeds without a commit, even when the base hash is
// stale. A retry after a lost answer must not show a false page-changed conflict.
func TestIdenticalSaveIsIdempotentWithStaleHash(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Idempotent", "blank")
	dir := notebookDirFor(root, name)
	list, _ := folder.ListPages(ctx, name)
	page := list.Pages[0]
	if _, err := folder.SavePage(ctx, name, page.Path, "# Final\n", page.Hash, ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	commits := testGit(t, dir, "rev-list", "--count", "HEAD")

	if _, err := folder.SavePage(ctx, name, page.Path, "# Final\n", page.Hash, ActorYou, ""); err != nil {
		t.Fatalf("retry with the stale hash and the same content: %v", err)
	}
	if got := testGit(t, dir, "rev-list", "--count", "HEAD"); got != commits {
		t.Fatalf("identical save made a commit: %s -> %s", commits, got)
	}
}

// A failure partway through creating a notebook removes the folder, so the same title can be
// used again without a numeric suffix.
func TestCreateRollsBackOnFailure(t *testing.T) {
	for _, step := range []string{"meta", "page", "commit"} {
		root := t.TempDir()
		folder := openFolder(t, root, plentyLimits())
		notebookCreateFailure = func(got string) error {
			if got == step {
				return errors.New("injected failure")
			}
			return nil
		}
		_, err := folder.NewNotebook(context.Background(), "Rollback", "house-renovation")
		notebookCreateFailure = nil
		if err == nil {
			t.Fatalf("step %s: create succeeded", step)
		}
		entries, _ := os.ReadDir(root)
		if len(entries) != 0 {
			t.Fatalf("step %s: left %d entries behind", step, len(entries))
		}
		if name := newNotebookForTest(t, folder, "Rollback", "blank"); name != "rollback" {
			t.Fatalf("step %s: retry name = %q, want rollback", step, name)
		}
	}
}

// The first commit names Factory as author and records the created kind.
func TestFirstCommitRecordsFactoryTrailers(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Trailers", "blank")
	got := testGit(t, notebookDirFor(root, name), "log", "-1", "--format=%an|%B")
	if !strings.Contains(got, "Factory-Actor: Factory") || !strings.Contains(got, "Factory-Kind: created") {
		t.Fatalf("first commit = %q", got)
	}
}

// Slugs go up to suffix -99. With everything before -99 taken, the create uses -99; once that
// is taken too, the next create reports the name as taken.
func TestSlugSuffixesStopAtNinetyNine(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	for n := 1; n < notebookSlugSuffixes; n++ {
		name := "crowded"
		if n > 1 {
			name += "-" + strconv.Itoa(n)
		}
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	name, err := folder.NewNotebook(ctx, "Crowded", "blank")
	if err != nil || name != "crowded-99" {
		t.Fatalf("create with -99 free: name=%q err=%v, want crowded-99", name, err)
	}
	if _, err := folder.NewNotebook(ctx, "Crowded", "blank"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("create with every suffix taken: err = %v, want ErrAlreadyExists", err)
	}
}

// A symlinked pages folder is refused, so no page is read or written through it.
func TestSymlinkedPagesFolderIsRefused(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Linked pages", "blank")
	dir := notebookDirFor(root, name)
	outside := t.TempDir()
	if err := os.RemoveAll(filepath.Join(dir, "pages")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "pages")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.ListPages(ctx, name); !errors.Is(err, ErrPageUnsupported) {
		t.Fatalf("list through a symlinked pages folder: err = %v", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/a.md", "# A\n", "", ActorYou, ""); err == nil {
		t.Fatal("save through a symlinked pages folder succeeded")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("a page was written outside the notebook: %d entries", len(entries))
	}
}

// A symlinked metadata folder means the project is not a notebook.
func TestSymlinkedMetadataFolderIsRefused(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Linked meta", "blank")
	dir := notebookDirFor(root, name)
	outside := t.TempDir()
	if err := os.Rename(filepath.Join(dir, ".factory"), filepath.Join(outside, "factory-copy")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "factory-copy"), filepath.Join(dir, ".factory")); err != nil {
		t.Fatal(err)
	}
	if _, err := folder.ListPages(ctx, name); err == nil {
		t.Fatal("list through a symlinked metadata folder succeeded")
	}
	if _, ok, _ := folder.ReadNotebookMeta(name); ok {
		t.Fatal("a symlinked metadata folder was read as a notebook")
	}
}
