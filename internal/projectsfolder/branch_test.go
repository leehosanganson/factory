package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mainBranch(t *testing.T, dir string) string {
	t.Helper()
	oid, err := branchObject(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	return oid
}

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

func TestApplyAsksWithoutAValidStart(t *testing.T) {
	for _, record := range []string{"", "not a branch\nprivate content", strings.Repeat("x", 1025)} {
		root := t.TempDir()
		dir := newProject(t, root, "site")
		folder := openFolder(t, root, plentyLimits())
		ctx := context.Background()
		job, commit := jobRepo(t, dir, "result.txt")
		if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
			t.Fatal(err)
		}
		if record != "" {
			oid, err := branchObject(ctx, dir, record)
			if err != nil {
				t.Fatal(err)
			}
			testGit(t, dir, "update-ref", "refs/factory/from/ab12cd34", oid)
		}
		const open = "topic/新\u00a0"
		testGit(t, dir, "switch", "-qc", open)
		var mismatch *BranchMismatch
		if err := folder.Apply(ctx, "site", "ab12cd34"); !errors.As(err, &mismatch) || mismatch.Open != open || mismatch.Expected != "" || mismatch.Error() != "The branch "+open+" is open." {
			t.Errorf("record length %d: expected only the open branch", len(record))
			continue
		}
		if err := folder.ApplyHere(ctx, "site", "ab12cd34", "topic/新"); !errors.As(err, &mismatch) {
			t.Fatal("stale confirmation accepted")
		}
		if err := folder.ApplyHere(ctx, "site", "ab12cd34", open); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUndoOldResultNeedsTheChange(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := t.Context()
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "switch", "-qc", "other")
	writeFile(t, filepath.Join(dir, "unrelated"), "keep")
	testGit(t, dir, "add", "unrelated")
	testGit(t, dir, "commit", "-qm", "(cherry picked from commit "+commit+")")
	head := testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest || testGit(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("undid an unrelated commit")
	}
	// A merge by hand that dropped the result and holds only the person's work.
	testGit(t, dir, "merge", "--no-ff", "--no-commit", commit)
	testGit(t, dir, "rm", "-qf", "result.txt")
	writeFile(t, filepath.Join(dir, "own"), "keep")
	testGit(t, dir, "add", "own")
	testGit(t, dir, "commit", "-q", "--no-edit")
	head = testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest || testGit(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("undid the person's own work")
	}
	testGit(t, dir, "switch", "-q", "main")
	testGit(t, dir, "merge", "--no-ff", "--no-commit", commit)
	// The person's own words in the agent's file are not Factory's to undo.
	writeFile(t, filepath.Join(dir, "result.txt"), "the person's words")
	testGit(t, dir, "add", "result.txt")
	testGit(t, dir, "commit", "-q", "--no-edit")
	head = testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest || testGit(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("undid a merge that a person edited")
	}
	testGit(t, dir, "switch", "-qc", "third", "HEAD^1")
	testGit(t, dir, "merge", "-q", "--no-ff", "--no-edit", commit)
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
}

func TestApplyDoesNotClaimACommitWithThePersonsWork(t *testing.T) {
	for name, step := range map[string][]string{
		"merge":       {"merge", "--no-ff", "--no-commit"},
		"cherry-pick": {"cherry-pick", "-x"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := newProject(t, root, "site")
			folder := openFolder(t, root, plentyLimits())
			ctx := t.Context()
			job, commit := jobRepo(t, dir, "result.txt")
			if err := folder.Publish(ctx, "site", job, commit, "ab12cd34"); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "before"), "x")
			testGit(t, dir, "add", "before")
			testGit(t, dir, "commit", "-qm", "before")
			testGit(t, dir, append(step, commit)...)
			writeFile(t, filepath.Join(dir, "own"), "keep")
			testGit(t, dir, "add", "own")
			if name == "merge" {
				testGit(t, dir, "commit", "-q", "--no-edit")
			} else {
				testGit(t, dir, "commit", "-q", "--amend", "--no-edit")
			}
			head := testGit(t, dir, "rev-parse", "HEAD")
			open := testGit(t, dir, "branch", "--show-current")
			if err := folder.ApplyHere(ctx, "site", "ab12cd34", open); err != ErrAlreadyApplied {
				t.Fatalf("apply: %v", err)
			}
			if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest || testGit(t, dir, "rev-parse", "HEAD") != head {
				t.Fatalf("undo took the person's file: %v", err)
			}
		})
	}
}

func TestUndoKeepsWorkAddedToTheAppliedCommit(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := t.Context()
	publishStarted(t, folder, dir)
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	applied := testGit(t, dir, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(dir, "own"), "keep")
	testGit(t, dir, "add", "own")
	testGit(t, dir, "commit", "-q", "--amend", "--no-edit")
	head := testGit(t, dir, "rev-parse", "HEAD")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != ErrNotLatest || testGit(t, dir, "rev-parse", "HEAD") != head {
		t.Fatalf("undo took the person's file: %v", err)
	}
	testGit(t, dir, "reset", "-q", "--hard", applied)
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
}

func TestApplyAgainKeepsWorkAddedToTheUndo(t *testing.T) {
	root := t.TempDir()
	dir := newProject(t, root, "site")
	folder := openFolder(t, root, plentyLimits())
	ctx := t.Context()
	publishStarted(t, folder, dir)
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	applied := testGit(t, dir, "rev-parse", "HEAD^{tree}")
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "own"), "keep")
	testGit(t, dir, "add", "own")
	testGit(t, dir, "commit", "-q", "--amend", "--no-edit")
	if err := folder.Apply(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	if got := testGit(t, dir, "diff", "--name-only", applied, "HEAD"); got != "own" {
		t.Fatalf("after applying again, only the person's file may differ: %q", got)
	}
	if err := folder.Undo(ctx, "site", "ab12cd34"); err != nil {
		t.Fatal(err)
	}
	if testGit(t, dir, "ls-files", "own") != "own" {
		t.Fatal("undo took the person's file")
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
