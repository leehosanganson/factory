package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func publishStarted(t *testing.T, folder *Folder, dir string) {
	t.Helper()
	ctx := t.Context()
	before, err := folder.ProjectHead(ctx, "site")
	if err != nil {
		t.Fatal(err)
	}
	start, err := folder.WorkspaceStart(ctx, "site", "ticket", testGit(t, dir, "rev-parse", "HEAD"), before)
	if err != nil {
		t.Fatal(err)
	}
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", start); err != nil {
		t.Fatal(err)
	}
}

func TestProjectMovedDuringCopy(t *testing.T) {
	for _, move := range []string{"branch", "commit"} {
		root := t.TempDir()
		dir := newProject(t, root, "site")
		folder := openFolder(t, root, plentyLimits())
		ctx := t.Context()
		before, err := folder.ProjectHead(ctx, "site")
		if err != nil {
			t.Fatal(err)
		}
		source := testGit(t, dir, "rev-parse", "HEAD")
		job, commit := jobRepo(t, dir, "result.txt")
		if move == "branch" {
			testGit(t, dir, "switch", "-qc", "topic/新")
		} else {
			testGit(t, dir, "commit", "--allow-empty", "-qm", "new work")
		}
		start, err := folder.WorkspaceStart(ctx, "site", "ticket", source, before)
		if err != nil {
			t.Error(err)
			continue
		}
		if err := folder.PublishFrom(ctx, "site", job, commit, "ab12cd34", start); err != nil {
			t.Fatal(err)
		}
		var mismatch *BranchMismatch
		if err := folder.Apply(ctx, "site", "ab12cd34"); !errors.As(err, &mismatch) || mismatch.Expected != "commit "+source[:8] {
			t.Errorf("%s moved: %v", move, err)
		}
	}
}

func TestDetachedOrDeletedStartNeedsConfirmation(t *testing.T) {
	for _, detached := range []bool{true, false} {
		root := t.TempDir()
		dir := newProject(t, root, "site")
		folder := openFolder(t, root, plentyLimits())
		ctx := t.Context()
		start := testGit(t, dir, "branch", "--show-current")
		if detached {
			testGit(t, dir, "switch", "--detach", "-q")
		}
		publishStarted(t, folder, dir)
		testGit(t, dir, "switch", "-qc", "other")
		testGit(t, dir, "branch", "-D", start)
		testGit(t, dir, "fsck")
		var mismatch *BranchMismatch
		if err := folder.Apply(ctx, "site", "ab12cd34"); !errors.As(err, &mismatch) || mismatch.Open != "other" || mismatch.Expected == "" {
			t.Fatalf("detached=%v: %v", detached, err)
		}
	}
}

func TestApplyAsksWhenAnotherBranchIsOpen(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	start := testGit(t, dir, "branch", "--show-current")
	publishStarted(t, folder, dir)
	testGit(t, dir, "checkout", "--quiet", "-b", "other")

	err := folder.Apply(ctx, "site", "ab12cd34")
	var mismatch *BranchMismatch
	if !errors.As(err, &mismatch) || mismatch.Open != "other" || mismatch.Expected != start {
		t.Fatalf("apply on another branch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("a refused apply changed the project")
	}
	if testGit(t, dir, "branch", "--show-current") != "other" {
		t.Fatal("Factory switched branches")
	}

	testGit(t, dir, "switch", "-qc", "other\u00a0")
	if err := folder.ApplyHere(ctx, "site", "ab12cd34", "other"); !errors.As(err, &mismatch) || mismatch.Open != "other\u00a0" {
		t.Fatalf("stale confirmation: %v", err)
	}
	testGit(t, dir, "switch", "-q", "other")
	if err := folder.ApplyHere(ctx, "site", "ab12cd34", "other"); err != nil {
		t.Fatalf("apply here: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); err != nil {
		t.Fatal("the result is missing on the open branch")
	}
	// Undo acts only where the change was applied.
	testGit(t, dir, "checkout", "--quiet", start)
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest {
		t.Fatalf("undo on the other branch: %v", err)
	}
	testGit(t, dir, "checkout", "--quiet", "other")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("undo where it was applied: %v", err)
	}
}

func TestApplyWithoutARememberedBranchWorksAsBefore(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "checkout", "--quiet", "-b", "other")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("apply: %v", err)
	}
}

func TestRememberedBranchStillAppliesWhereItStarted(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	publishStarted(t, folder, dir)
	lock := filepath.Join(dir, ".git", "refs", "factory", "applied", "ab12cd34.lock")
	writeFile(t, lock, "held")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err == nil {
		t.Fatal("applied without recording the branch")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "update-ref", "-d", "refs/factory/applied/ab12cd34")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest {
		t.Fatalf("undo without proof: %v", err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != ErrAlreadyApplied {
		t.Fatalf("retry: %v", err)
	}
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("undo: %v", err)
	}
}
