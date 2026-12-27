package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyAsksWhenAnotherBranchIsOpen(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	start := openBranch(ctx, dir)
	if err := folder.RememberBranch(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "checkout", "--quiet", "-b", "other")

	err := folder.Apply(ctx, "site", "ab12cd34")
	var mismatch *BranchMismatch
	if !errors.As(err, &mismatch) || mismatch.Open != "other" || mismatch.Expected != start {
		t.Fatalf("apply on another branch: %v", err)
	}
	if open, expected, ok := ParseBranchMismatch(err.Error()); !ok || open != "other" || expected != start {
		t.Fatalf("message %q parsed as %q %q %v", err, open, expected, ok)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("a refused apply changed the project")
	}
	if openBranch(ctx, dir) != "other" {
		t.Fatal("Factory switched branches")
	}

	if err := folder.ApplyHere(ctx, "site", "ab12cd34"); err != nil {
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
	if err := folder.RememberBranch(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatalf("undo: %v", err)
	}
}
