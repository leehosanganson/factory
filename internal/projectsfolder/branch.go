package projectsfolder

import (
	"context"
	"errors"
	"os/exec"
	"strings"
)

type BranchMismatch struct {
	Open     string `json:"open"`
	Expected string `json:"expected"`
}

func (e *BranchMismatch) Error() string {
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
	name, err := gitRaw(ctx, dir, "cat-file", "blob", oid)
	if err != nil || name == "" {
		return "", ErrUnsupportedLayout
	}
	return name, nil
}

// WorkspaceStart saves the project's branch once for all runs sharing this copy.
// An older workspace has only a source commit, so applying it needs confirmation.
func (f *Folder) WorkspaceStart(ctx context.Context, name, id, source string, resume bool) (string, error) {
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
	if resume {
		oid, err := privateRef(ctx, dir, ref)
		if err != nil || oid != "" {
			return oid, err
		}
		return source, nil
	}
	branch, err := openBranch(ctx, dir)
	if err != nil {
		return "", err
	}
	if head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD"); err != nil || head != source {
		return "", ErrUnsupportedLayout
	}
	oid, err := branchObject(ctx, dir, branch)
	if err != nil {
		return "", err
	}
	_, err = git(ctx, dir, "update-ref", "--no-deref", ref, oid)
	return oid, err
}
