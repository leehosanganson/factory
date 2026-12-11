package projectsfolder

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// CombineDirName is the folder a combine job's workspace gets its helper files in. The Worker
// removes it before a job's result is committed, so the helper files are never kept.
const CombineDirName = ".factory-combine"

// combineState is what a combine step works from, read under the notebook's lock. Base is the
// common ancestor of the result, Tip is the result and Head is the notebook's current version.
type combineState struct {
	base, tip, head string
	clash           []string
}

// combineStateLocked checks that a result can be combined now and returns the commits and the
// clashing pages. The result must be pending, usable by Factory, and clash with the notebook.
// Outside edits are committed as You first, as Keep does.
func combineStateLocked(ctx context.Context, dir, shortID string) (combineState, error) {
	if !validShortID(shortID) {
		return combineState{}, ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return combineState{}, ErrUnsupportedLayout
	}
	if tip == "" {
		return combineState{}, ErrResultMissing
	}
	if err := refuseIfKept(ctx, dir, tip, shortID); err != nil {
		return combineState{}, err
	}
	if err := commitOutsideEdits(ctx, dir); err != nil {
		return combineState{}, err
	}
	if err := requireNotebookClean(ctx, dir); err != nil {
		return combineState{}, err
	}
	base, err := resultBase(ctx, dir, tip)
	if err != nil {
		return combineState{}, err
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return combineState{}, ErrUnsupportedLayout
	}
	changes, err := diffEntries(ctx, dir, base, tip)
	if err != nil {
		return combineState{}, err
	}
	if len(changes) > MaxNotebookPages {
		return combineState{}, ErrResultUnsupported
	}
	for _, change := range changes {
		_, _, problem, err := changeProblem(ctx, dir, change, base, tip)
		if err != nil {
			return combineState{}, err
		}
		if problem != "" {
			return combineState{}, ErrResultUnsupported
		}
	}
	clash, err := clashingPages(ctx, dir, base, head, changes)
	if err != nil {
		return combineState{}, err
	}
	if len(clash) == 0 {
		return combineState{}, ErrNoClash
	}
	if err := checkRoomAfterKeep(ctx, dir, changes, head); err != nil {
		return combineState{}, err
	}
	return combineState{base: base, tip: tip, head: head, clash: clash}, nil
}

// CheckCombine answers whether a saved result can be combined with the notebook's current
// pages now. It changes nothing except committing outside edits, as Keep does. It returns
// ErrNoClash when Keep would apply cleanly, and the refusal of Keep for a result that is not pending.
func (f *Folder) CheckCombine(ctx context.Context, name, shortID string) error {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return err
	}
	_, err = combineStateLocked(ctx, dir, shortID)
	return err
}

// PrepareCombine writes the helper files for a combine job into the job's workspace at dest.
// For each clashing page it writes <stem>.before.md (the common base), <stem>.yours.md (the
// notebook's current text) and <stem>.factory.md (the result's text), where <stem> is the page's
// file name without .md. request.md holds the original request. A side the page does not have
// is an empty file.
func (f *Folder) PrepareCombine(ctx context.Context, name, shortID, dest, request string) error {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return err
	}
	state, err := combineStateLocked(ctx, dir, shortID)
	if err != nil {
		return err
	}
	helpers := filepath.Join(dest, CombineDirName)
	if err := os.RemoveAll(helpers); err != nil {
		return ErrUnsupportedLayout
	}
	if err := os.MkdirAll(helpers, 0o700); err != nil {
		return ErrUnsupportedLayout
	}
	sides := []struct{ suffix, rev string }{{".before.md", state.base}, {".yours.md", state.head}, {".factory.md", state.tip}}
	for _, pagePath := range state.clash {
		stem := strings.TrimSuffix(path.Base(pagePath), ".md")
		for _, side := range sides {
			content, err := sideOrEmpty(ctx, dir, side.rev, pagePath)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(helpers, stem+side.suffix), []byte(content), 0o600); err != nil {
				return ErrUnsupportedLayout
			}
		}
	}
	if err := os.WriteFile(filepath.Join(helpers, "request.md"), []byte(request), 0o600); err != nil {
		return ErrUnsupportedLayout
	}
	return nil
}

// sideOrEmpty returns a page's content at a commit, or "" when the page is absent there.
func sideOrEmpty(ctx context.Context, dir, rev, pagePath string) (string, error) {
	mode, err := pageFileMode(ctx, dir, rev, pagePath)
	if err != nil {
		return "", err
	}
	if mode == "" {
		return "", nil
	}
	return pageSideContent(ctx, dir, rev, pagePath)
}

// resultSuperseded reports whether a kept combine result names this result as the one it
// replaced. Such a kept merge carries a Factory-Supersedes trailer with the replaced result's
// short ID, on the notebook's first-parent history.
func resultSuperseded(ctx context.Context, dir, shortID string) (bool, error) {
	out, err := git(ctx, dir, "log", "--first-parent", "--format=%B", "HEAD", "--")
	if err != nil {
		return false, historyFailure(err)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "Factory-Supersedes: "+shortID {
			return true, nil
		}
	}
	return false, nil
}
