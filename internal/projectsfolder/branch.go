package projectsfolder

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
)

type BranchMismatch struct {
	Open     string `json:"open"`
	Expected string `json:"expected"`
}

func (e *BranchMismatch) Error() string {
	if e.Expected == "" {
		return "The branch " + e.Open + " is open."
	}
	return "The branch " + e.Open + " is open, but this change started from " + e.Expected + "."
}

// Only the line ending is formatting. Unicode spaces can be part of a branch name.
func openBranch(ctx context.Context, dir string) (string, error) {
	name, err := gitRaw(ctx, dir, "branch", "--show-current")
	return strings.TrimSuffix(name, "\n"), err
}

// A symbolic ref to a deleted branch breaks git fsck. Keep the name as a Git blob
// instead. A detached start points directly at the commit.
func branchObject(ctx context.Context, dir, branch string) (string, error) {
	if branch == "" {
		return git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	}
	out, err := gitInput(ctx, dir, branch, "hash-object", "-w", "--stdin")
	return strings.TrimSpace(out), err
}

func privateRef(ctx context.Context, dir, ref string) (string, error) {
	oid, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", ref)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return oid, err
}

func branchName(ctx context.Context, dir, oid string) (string, error) {
	if oid == "" {
		return "", nil
	}
	kind, err := git(ctx, dir, "cat-file", "-t", oid)
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	if kind == "commit" {
		return "commit " + oid[:8], nil
	}
	if kind != "blob" {
		return "", nil
	}
	size, err := git(ctx, dir, "cat-file", "-s", oid)
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	n, err := strconv.Atoi(size)
	if err != nil || n < 1 || n > 1024 {
		return "", nil
	}
	name, err := gitRaw(ctx, dir, "cat-file", "blob", oid)
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	if checked, err := gitRaw(ctx, dir, "check-ref-format", "--branch", name); err != nil || checked != name+"\n" {
		return "", nil
	}
	return name, nil
}

type ProjectHead struct{ branch, commit string }

func (f *Folder) ProjectHead(ctx context.Context, name string) (*ProjectHead, error) {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return nil, err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return nil, err
	}
	return projectHead(ctx, dir)
}

func projectHead(ctx context.Context, dir string) (*ProjectHead, error) {
	branch, err := openBranch(ctx, dir)
	if err != nil {
		return nil, err
	}
	commit, err := git(ctx, dir, "rev-parse", "--verify", "HEAD")
	return &ProjectHead{branch, commit}, err
}

// WorkspaceStart saves the project's branch once for all runs sharing this copy.
// On resume before is nil. An older workspace may have only a source commit.
func (f *Folder) WorkspaceStart(ctx context.Context, name, id, source string, before *ProjectHead) (string, error) {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return "", err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return "", err
	}
	if !validShortID(id) || !objectIDPattern.MatchString(source) {
		return "", ErrBadInput
	}
	ref := "refs/factory/workspace/" + id
	if before == nil {
		oid, err := privateRef(ctx, dir, ref)
		if err != nil || oid != "" {
			return oid, err
		}
		return source, nil
	}
	after, err := projectHead(ctx, dir)
	if err != nil {
		return "", err
	}
	oid := source
	if *before == *after && after.commit == source && after.branch != "" {
		oid, err = branchObject(ctx, dir, after.branch)
		if err != nil {
			return "", err
		}
	}
	_, err = git(ctx, dir, "update-ref", "--no-deref", ref, oid)
	return oid, err
}
