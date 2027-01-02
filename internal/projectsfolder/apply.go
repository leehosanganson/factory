package projectsfolder

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// resultKind says how Factory's commits in HEAD relate to a saved result.
type resultKind int

const (
	resultNone      resultKind = iota // HEAD is not one of Factory's result commits
	resultMerged                      // HEAD is Factory's merge of the result (revert -m 1 undoes it)
	resultUndone                      // HEAD is Factory's revert of that merge
	resultReapplied                   // HEAD is Factory's revert of the undo
	resultPicked                      // HEAD is Factory's cherry-pick of the result or of its merge
)

// resultState classifies HEAD by the commits Factory writes. Each step is
// matched by parent shape and by the commit message naming the exact commit,
// so a commit a person wrote by hand is never mistaken for Factory's.
func resultState(ctx context.Context, dir, tip string) (resultKind, error) {
	headParents, err := commitParents(ctx, dir, "HEAD")
	if err != nil {
		return resultNone, err
	}
	if len(headParents) == 2 && headParents[1] == tip {
		return resultMerged, nil
	}
	if len(headParents) != 1 {
		return resultNone, nil
	}
	if messageMentions(ctx, dir, "HEAD", "(cherry picked from commit "+tip+")") {
		return resultPicked, nil
	}
	if merge, err := resultMerge(ctx, dir, tip); err != nil {
		return resultNone, err
	} else if merge != "" && messageMentions(ctx, dir, "HEAD", "(cherry picked from commit "+merge+")") {
		return resultPicked, nil
	}
	// HEAD has one parent: it may be an undo of the merge, or a re-apply of an undo.
	undo := headParents[0]
	if !revertsCommit(ctx, dir, "HEAD", undo) {
		return resultNone, nil
	}
	undoParents, err := commitParents(ctx, dir, undo)
	if err != nil {
		return resultNone, err
	}
	if len(undoParents) == 2 && undoParents[1] == tip {
		return resultUndone, nil
	}
	if len(undoParents) != 1 {
		return resultNone, nil
	}
	merge := undoParents[0]
	mergeParents, err := commitParents(ctx, dir, merge)
	if err != nil {
		return resultNone, err
	}
	if len(mergeParents) == 2 && mergeParents[1] == tip && revertsCommit(ctx, dir, undo, merge) {
		return resultReapplied, nil
	}
	return resultNone, nil
}

// resultMerge returns the merge in HEAD's history that brought the result in, or "" when there is none.
func resultMerge(ctx context.Context, dir, tip string) (string, error) {
	out, err := git(ctx, dir, "rev-list", "--merges", "--parents", "--ancestry-path", tip+"..HEAD", "--")
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	for _, line := range strings.Split(out, "\n") {
		if ids := strings.Fields(line); len(ids) == 3 && ids[2] == tip {
			return ids[0], nil
		}
	}
	return "", nil
}

// applyBase returns the commit whose difference to the result is what applying it brings. That is where the result
// left the project's history: for a result that is already merged, the history as it was before that merge.
func applyBase(ctx context.Context, dir, tip string) (string, error) {
	ours := "HEAD"
	merged, err := isAncestor(ctx, dir, tip, "HEAD")
	if err != nil {
		return "", err
	}
	if merged {
		merge, err := resultMerge(ctx, dir, tip)
		if err != nil {
			return "", err
		}
		// Without a merge of its own, as after a fast-forward by hand, only the result's own commit is known.
		ours = tip + "^"
		if merge != "" {
			ours = merge + "^1"
		}
	}
	base, err := git(ctx, dir, "merge-base", ours, tip)
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	return base, nil
}

// ApplyBase returns the commit whose difference to a saved result is what Apply would bring into the project now.
func (f *Folder) ApplyBase(ctx context.Context, name, shortID string) (string, error) {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return "", err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return "", err
	}
	if !validShortID(shortID) {
		return "", ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	if tip == "" {
		return "", ErrNoResult
	}
	return applyBase(ctx, dir, tip)
}

// resultPresent reports whether HEAD already holds every file change the
// result brings. It compares contents, not history, so a result that was merged,
// undone and re-applied is judged by what is in the project now.
func resultPresent(ctx context.Context, dir, tip string) (bool, error) {
	base, err := applyBase(ctx, dir, tip)
	if err != nil {
		return false, err
	}
	brings, err := gitRaw(ctx, dir, "diff", "-z", "--name-only", "--no-renames", base, tip, "--")
	if err != nil {
		return false, ErrUnsupportedLayout
	}
	differs, err := gitRaw(ctx, dir, "diff", "-z", "--name-only", "--no-renames", "HEAD", tip, "--")
	if err != nil {
		return false, ErrUnsupportedLayout
	}
	missing := nulSplit(differs)
	return !slices.ContainsFunc(nulSplit(brings), func(path string) bool { return slices.Contains(missing, path) }), nil
}

// onlyResult reports whether the commit at HEAD holds the result and nothing else. Factory must not take a commit for its
// own step when a person's work is in it: undoing it would remove that work.
func onlyResult(ctx context.Context, dir, tip string, kind resultKind) (bool, error) {
	if kind == resultMerged {
		want, err := git(ctx, dir, "merge-tree", "--write-tree", "HEAD^1", tip)
		if err != nil {
			return false, ErrUnsupportedLayout
		}
		have, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{tree}")
		if err != nil {
			return false, ErrUnsupportedLayout
		}
		return strings.TrimSpace(want) == strings.TrimSpace(have), nil
	}
	if present, err := resultPresent(ctx, dir, tip); err != nil || !present {
		return false, err
	}
	base, err := applyBase(ctx, dir, tip)
	if err != nil {
		return false, err
	}
	brings, err := gitRaw(ctx, dir, "diff", "-z", "--name-only", "--no-renames", base, tip, "--")
	if err != nil {
		return false, ErrUnsupportedLayout
	}
	changed, err := gitRaw(ctx, dir, "diff", "-z", "--name-only", "--no-renames", "HEAD^1", "HEAD", "--")
	if err != nil {
		return false, ErrUnsupportedLayout
	}
	own := nulSplit(brings)
	return !slices.ContainsFunc(nulSplit(changed), func(path string) bool { return !slices.Contains(own, path) }), nil
}

// onlyUndo reports whether the undo at HEAD puts back exactly what stood before the step it undid.
func onlyUndo(ctx context.Context, dir string) bool {
	_, err := git(ctx, dir, "diff", "--quiet", "HEAD~2", "HEAD", "--")
	return err == nil
}

// commitParents returns a commit's parent IDs.
func commitParents(ctx context.Context, dir, rev string) ([]string, error) {
	out, err := git(ctx, dir, "rev-list", "--parents", "--max-count=1", rev, "--")
	if err != nil {
		return nil, ErrUnsupportedLayout
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return nil, ErrUnsupportedLayout
	}
	return fields[1:], nil
}

// revertsCommit reports whether commit's message says it reverts target.
func revertsCommit(ctx context.Context, dir, commit, target string) bool {
	return messageMentions(ctx, dir, commit, "This reverts commit "+target)
}

func messageMentions(ctx context.Context, dir, commit, text string) bool {
	message, err := git(ctx, dir, "show", "--no-patch", "--format=%B", commit, "--")
	return err == nil && strings.Contains(message, text)
}

func nulSplit(out string) []string {
	var parts []string
	for _, part := range strings.Split(out, "\x00") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// Apply brings a saved result into the project's checked-out branch. It refuses
// with plain words when the project has unsaved changes, when HEAD is detached,
// when the result is already present, when the change would replace a file that
// version control does not hold (ignored files included), or when it conflicts.
// Normally it is a merge with --no-ff. When the result's merge is already in
// history but its changes were undone, Apply reverts the undo (or cherry-picks
// that merge if HEAD is not Factory's undo). A conflicting step is aborted.
//
// If the starting branch is unknown or another branch is open, Apply refuses with a
// *BranchMismatch and changes nothing. Factory never switches branches; ApplyHere adds the result to the open one.
func (f *Folder) Apply(ctx context.Context, name, shortID string) error {
	return f.ApplyHere(ctx, name, shortID, "")
}

// ApplyHere accepts a different branch only if the person confirmed that exact name.
func (f *Folder) ApplyHere(ctx context.Context, name, shortID, confirmed string) error {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return err
	}
	if err := refuseNotebook(dir); err != nil {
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
	open, err := openBranch(ctx, dir)
	if err != nil || open == "" {
		return ErrDetached
	}
	start, err := privateRef(ctx, dir, "refs/factory/from/"+shortID)
	if err != nil {
		return ErrUnsupportedLayout
	}
	expected, err := branchName(ctx, dir, start)
	if err != nil {
		return err
	}
	target := expected
	if confirmed != "" {
		target = confirmed
	}
	if target != open {
		return &BranchMismatch{Open: open, Expected: expected}
	}
	if err := requireClean(ctx, dir); err != nil {
		return err
	}
	present, err := resultPresent(ctx, dir, tip)
	if err != nil {
		return err
	}
	ref := "refs/factory/applied/" + shortID
	old, err := privateRef(ctx, dir, ref)
	if err != nil {
		return ErrUnsupportedLayout
	}
	kind, err := resultState(ctx, dir, tip)
	if err != nil {
		return err
	}
	// Repair missing proof only for a Factory step at HEAD. A copy on another branch must not move Undo.
	if present && (old != "" || kind == resultNone || kind == resultUndone) {
		return ErrAlreadyApplied
	}
	if present {
		if only, err := onlyResult(ctx, dir, tip, kind); err != nil || !only {
			return ErrAlreadyApplied
		}
	}
	if !present {
		if err := refuseOverwrites(ctx, dir, tip); err != nil {
			return err
		}
	}
	oid, err := branchObject(ctx, dir, open)
	if err != nil {
		return ErrUnsupportedLayout
	}
	if _, err := git(ctx, dir, "update-ref", "--no-deref", ref, oid); err != nil {
		return ErrUnsupportedLayout
	}
	if present {
		return ErrAlreadyApplied
	}
	err = applyStep(ctx, dir, tip, shortID, kind)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		args := []string{"update-ref", "--no-deref", ref, old}
		if old == "" {
			args = []string{"update-ref", "--no-deref", "-d", ref}
		}
		if _, restoreErr := git(cleanup, dir, args...); restoreErr != nil {
			return ErrUnsupportedLayout
		}
	}
	return err
}

func applyStep(ctx context.Context, dir, tip, shortID string, kind resultKind) error {
	// A person can amend the undo too. Then the change is picked again below, and their work stays.
	if kind == resultUndone && onlyUndo(ctx, dir) {
		return runStep(ctx, dir, "revert", nil, "--quiet", "--no-edit", "HEAD")
	}
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", tip, "HEAD"); err == nil {
		// Already in history but not in the tree: a merge would do nothing, so pick it again. The merge
		// holds every earlier change of the ticket that came with the result; the result's own commit may not.
		merge, err := resultMerge(ctx, dir, tip)
		if err != nil {
			return err
		}
		if merge != "" {
			return runStep(ctx, dir, "cherry-pick", nil, "--quiet", "-x", "--no-edit", "-m", "1", merge)
		}
		return runStep(ctx, dir, "cherry-pick", nil, "--quiet", "-x", "--no-edit", tip)
	}
	return runStep(ctx, dir, "merge", nil, "--quiet", "--no-ff", "--no-edit", "-m", "Apply Factory result factory/"+shortID, branchRef(shortID))
}

// Undo reverts the result. Right after a merge it reverts the merge with -m 1.
// Right after a re-apply, a cherry-pick, or a revert, it reverts that commit.
// Anything else is refused, and later commits are never rewritten. A result applied to one branch is not undone on another.
func (f *Folder) Undo(ctx context.Context, name, shortID string) error {
	unlock := f.lockProject(name)
	defer unlock()
	if err := f.checkUnsafe(ctx, name); err != nil {
		return err
	}
	dir, err := f.versionedProject(name)
	if err != nil {
		return err
	}
	if err := refuseNotebook(dir); err != nil {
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
	if err := requireClean(ctx, dir); err != nil {
		return err
	}
	applied, err := privateRef(ctx, dir, "refs/factory/applied/"+shortID)
	if err != nil {
		return ErrNotLatest
	}
	if applied == "" {
		if start, err := privateRef(ctx, dir, "refs/factory/from/"+shortID); err != nil || start != "" {
			return ErrNotLatest
		}
	} else {
		where, err := branchName(ctx, dir, applied)
		if err != nil {
			return ErrNotLatest
		}
		if open, err := openBranch(ctx, dir); err != nil || where == "" || where != open {
			return ErrNotLatest
		}
	}
	kind, err := resultState(ctx, dir, tip)
	if err != nil {
		return err
	}
	// The record names the branch, not the commit, and a person can amend the commit.
	if kind != resultNone && kind != resultUndone {
		if ok, err := onlyResult(ctx, dir, tip, kind); err != nil || !ok {
			return ErrNotLatest
		}
	}
	switch kind {
	case resultMerged:
		return runStep(ctx, dir, "revert", []string{"-m", "1"}, "--quiet", "--no-edit", "HEAD")
	case resultReapplied, resultPicked:
		return runStep(ctx, dir, "revert", nil, "--quiet", "--no-edit", "HEAD")
	}
	return ErrNotLatest
}

// runStep runs one history-changing git command with Factory's identity. On
// failure it aborts the command in progress, so no half-finished step is left.
func runStep(ctx context.Context, dir, command string, extra []string, args ...string) error {
	full := append(gitIdentity(), command)
	full = append(full, extra...)
	full = append(full, args...)
	if _, err := git(ctx, dir, full...); err != nil {
		_, _ = git(ctx, dir, command, "--abort")
		return ErrConflict
	}
	return nil
}

// refuseOverwrites refuses a step that would write a file the project does not
// track but that exists on disk, such as an ignored file. git merge refuses
// untracked files, but it silently replaces ignored ones. It covers applying
// again after an undo, too.
func refuseOverwrites(ctx context.Context, dir, tip string) error {
	base, err := applyBase(ctx, dir, tip)
	if err != nil {
		return err
	}
	out, err := gitRaw(ctx, dir, "diff", "-z", "--name-only", "--no-renames", base, tip, "--")
	if err != nil {
		return ErrUnsupportedLayout
	}
	for _, path := range nulSplit(out) {
		if _, err := git(ctx, dir, "cat-file", "-e", "HEAD:"+path); err == nil {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, path)); err == nil {
			return ErrWouldOverwrite
		}
	}
	return nil
}

// isAncestor reports whether ancestor is in descendant's history. Only git's "no" answer
// is false; any other failure is an error, so a result is never called unkept by mistake.
func isAncestor(ctx context.Context, dir, ancestor, descendant string) (bool, error) {
	_, err := git(ctx, dir, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrUnsafeGitConfig) {
		return false, err
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, ErrUnsupportedLayout
}
