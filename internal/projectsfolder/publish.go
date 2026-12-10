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
	_, err = git(ctx, dir, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--", sourceRepo, commit+":"+ref)
	if err != nil {
		return ErrUnsupportedLayout
	}
	return nil
}
