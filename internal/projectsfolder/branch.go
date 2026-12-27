package projectsfolder

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// BranchMismatch means another branch is open than the one a result started from. Its message is plain words, and
// ParseBranchMismatch reads the two names back out of it, because the message is all that travels from a Worker.
type BranchMismatch struct{ Open, Expected string }

const (
	mismatchHead = "The branch "
	mismatchMid  = " is open, but this change started from "
)

func (e *BranchMismatch) Error() string {
	return mismatchHead + e.Open + mismatchMid + e.Expected + "."
}

// ParseBranchMismatch returns the branches named by a BranchMismatch message. Git branch names have no spaces and
// cannot end in a dot, so the words around them are unambiguous.
func ParseBranchMismatch(message string) (open, expected string, ok bool) {
	rest, found := strings.CutPrefix(message, mismatchHead)
	if !found {
		return "", "", false
	}
	open, rest, found = strings.Cut(rest, mismatchMid)
	expected, found2 := strings.CutSuffix(rest, ".")
	if !found || !found2 || !plainBranchName(open) || !plainBranchName(expected) {
		return "", "", false
	}
	return open, expected, true
}

func plainBranchName(name string) bool {
	return name != "" && len(name) <= 200 && !strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r == 0x7f })
}

// Each result's remembered branches are small files in the project's own .git, so they stay with the project on
// the Worker that holds it and survive a restart of either side.
func branchNote(dir, kind, shortID string) string {
	return filepath.Join(dir, ".git", "factory-"+kind, shortID)
}

func readBranchNote(dir, kind, shortID string) string {
	data, err := os.ReadFile(branchNote(dir, kind, shortID))
	if err != nil || !plainBranchName(strings.TrimSpace(string(data))) {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func writeBranchNote(dir, kind, shortID, branch string) error {
	path := branchNote(dir, kind, shortID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(branch+"\n"), 0o600)
}

// openBranch returns the checked-out branch, or "" when HEAD is detached.
func openBranch(ctx context.Context, dir string) string {
	out, err := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return out
}

// RememberBranch notes the branch that is open now as the one the job's work starts from. A project on no branch
// remembers nothing, and Apply then goes on as it always did.
func (f *Folder) RememberBranch(ctx context.Context, name, shortID string) error {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return err
	}
	if !validShortID(shortID) {
		return ErrBadInput
	}
	if branch := openBranch(ctx, dir); plainBranchName(branch) {
		return writeBranchNote(dir, "from", shortID, branch)
	}
	return nil
}

// checkBranch refuses a result when another branch than the remembered one is open.
func checkBranch(ctx context.Context, dir, shortID string) error {
	expected := readBranchNote(dir, "from", shortID)
	if open := openBranch(ctx, dir); expected != "" && open != expected {
		return &BranchMismatch{Open: open, Expected: expected}
	}
	return nil
}

