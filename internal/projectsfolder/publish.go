package projectsfolder

import (
	"context"
	"os"
	"path/filepath"
)

// Publish stores a job's commit in the project repository under
// factory/<shortID>. It fetches into the project repository, so the checked-out
// branch and the working tree are never touched. sourceRepo is the job's own
// repository, which Factory created and owns; it is not part of the projects folder.
func (f *Folder) Publish(ctx context.Context, name, sourceRepo, commit, shortID string) error {
	return f.PublishFrom(ctx, name, sourceRepo, commit, shortID, "")
}

// PublishFrom records the workspace start before making a job's branch visible.
func (f *Folder) PublishFrom(ctx context.Context, name, sourceRepo, commit, shortID, start string) error {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return err
	}
	if !objectIDPattern.MatchString(commit) || !validShortID(shortID) || !filepath.IsAbs(sourceRepo) {
		return ErrBadInput
	}
	info, err := os.Stat(sourceRepo)
	if err != nil || !info.IsDir() {
		return ErrBadInput
	}
	ref := branchRef(shortID)
	existing, err := revParse(ctx, dir, ref)
	if err != nil {
		return ErrUnsupportedLayout
	}
	if existing == commit {
		return nil
	}
	if existing != "" {
		return ErrBranchExists
	}
	if start != "" {
		if !objectIDPattern.MatchString(start) {
			return ErrBadInput
		}
		if _, err := git(ctx, dir, "update-ref", "--no-deref", "refs/factory/from/"+shortID, start); err != nil {
			return ErrUnsupportedLayout
		}
	}
	_, err = git(ctx, dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--", sourceRepo, commit+":"+ref)
	if err != nil {
		return ErrUnsupportedLayout
	}
	return nil
}

// HoldsCommit reports whether a branch or tag of the project already contains commit. It only reads, and any doubt is a
// no.
func (f *Folder) HoldsCommit(ctx context.Context, name, commit string) bool {
	unlock := f.lockProject(name)
	defer unlock()
	dir, err := f.versionedProject(name)
	if err != nil || !objectIDPattern.MatchString(commit) {
		return false
	}
	ref, err := git(ctx, dir, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", commit, "refs/heads", "refs/tags")
	return err == nil && ref != ""
}
