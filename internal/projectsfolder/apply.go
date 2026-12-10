package projectsfolder

import (
	"context"
	"strings"
)

// Apply merges a saved result into the project's checked-out branch with a
// merge commit. It refuses when the project has unsaved changes, when HEAD is
// detached, when the result is already in the branch, or when it conflicts. A
// conflicting merge is aborted, so nothing changes.
func (f *Folder) Apply(ctx context.Context, name, shortID string) error {
	dir, err := f.versionedProject(name)
	if err != nil {
		return err
	}
	if !validShortID(shortID) {
		return ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return ErrUnsupportedLayout
	}
	if tip == "" {
		return ErrNoResult
	}
	if _, err := git(ctx, dir, "symbolic-ref", "--quiet", "HEAD"); err != nil {
		return ErrDetached
	}
	if err := requireClean(ctx, dir); err != nil {
		return err
	}
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", tip, "HEAD"); err == nil {
		return ErrAlreadyApplied
	}
	args := append(gitIdentity(), "merge", "--quiet", "--no-ff", "--no-edit", "-m", "Apply Factory result factory/"+shortID, branchRef(shortID))
	if _, err := git(ctx, dir, args...); err != nil {
		_, _ = git(ctx, dir, "merge", "--abort")
		return ErrConflict
	}
	return nil
}

// Undo reverts the merge that Apply made, but only while that merge is still
// HEAD. Later commits are never rewritten.
func (f *Folder) Undo(ctx context.Context, name, shortID string) error {
	dir, err := f.versionedProject(name)
	if err != nil {
		return err
	}
	if !validShortID(shortID) {
		return ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return ErrUnsupportedLayout
	}
	if tip == "" {
		return ErrNoResult
	}
	out, err := git(ctx, dir, "rev-list", "--parents", "--max-count=1", "HEAD")
	if err != nil {
		return ErrUnsupportedLayout
	}
	fields := strings.Fields(out)
	if len(fields) != 3 || fields[2] != tip {
		return ErrNotLatest
	}
	if err := requireClean(ctx, dir); err != nil {
		return err
	}
	args := append(gitIdentity(), "revert", "--quiet", "--no-edit", "-m", "1", "HEAD")
	if _, err := git(ctx, dir, args...); err != nil {
		_, _ = git(ctx, dir, "revert", "--abort")
		return ErrConflict
	}
	return nil
}
