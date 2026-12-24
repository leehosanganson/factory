package projectsfolder

import (
	"context"
	"errors"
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
func (f *Folder) combineStateLocked(ctx context.Context, dir, shortID string) (combineState, error) {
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
	if _, _, err := splitByProblems(ctx, dir, changes, base, tip, head, false); err != nil {
		return combineState{}, err
	}
	clash, err := clashingPages(ctx, dir, base, head, changes)
	if err != nil {
		return combineState{}, err
	}
	if len(clash) == 0 {
		return combineState{}, ErrNoClash
	}
	if err := f.checkRoomAfterKeep(ctx, dir, changes, head, tip, nil); err != nil {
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
	_, err = f.combineStateLocked(ctx, dir, shortID)
	return err
}

// PrepareCombine writes the helper files for a combine job into the job's workspace at dest.
// For each clashing page it writes <stem>.before.md (the common base), <stem>.yours.md (the
// notebook's current text) and <stem>.factory.md (the result's text), where <stem> is the page's
// file name without .md. A clashing picture gets the same three files with its own ending.
// request.md holds the original request. A side the page does not have is an empty file.
func (f *Folder) PrepareCombine(ctx context.Context, name, shortID, dest, request string) error {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return err
	}
	state, err := f.combineStateLocked(ctx, dir, shortID)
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
	sides := []struct{ suffix, rev string }{{".before", state.base}, {".yours", state.head}, {".factory", state.tip}}
	for _, pagePath := range state.clash {
		ending := path.Ext(pagePath)
		stem := strings.TrimSuffix(path.Base(pagePath), ending)
		for _, side := range sides {
			content, err := sideOrEmpty(ctx, dir, side.rev, pagePath)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(helpers, stem+side.suffix+ending), []byte(content), 0o600); err != nil {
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

// supersedeState reports whether a combined version replaced this result, and whether that
// combined version has since been restored away. The newest commit that names the result in a
// Factory-Supersedes or Factory-Released trailer decides, and git stops at that commit, so the
// lookup does not read the whole history.
func supersedeState(ctx context.Context, dir, shortID string) (superseded, released bool, err error) {
	records, err := trailerRecords(ctx, dir, shortID, []string{"--first-parent", "HEAD"}, "Factory-Supersedes", "Factory-Released")
	if err != nil {
		return false, false, historyFailure(err)
	}
	for _, record := range records {
		superseded = record.hasTrailer("Factory-Supersedes", shortID)
		released = record.hasTrailer("Factory-Released", shortID)
		if superseded || released {
			return superseded, released, nil
		}
	}
	return false, false, nil
}

// keptSupersedes returns the results a kept merge replaced, from its Factory-Supersedes trailers.
func keptSupersedes(ctx context.Context, dir, keep string) ([]string, error) {
	records, err := trailerRecords(ctx, dir, "", []string{"-n", "1", keep}, "Factory-Supersedes")
	if err != nil {
		return nil, historyFailure(err)
	}
	if len(records) == 0 {
		return nil, nil
	}
	return records[0]["Factory-Supersedes"], nil
}

// parseSupersedes splits a comma-separated list of short IDs, such as the result a combine
// result combined and its root original. An empty list names no results.
func parseSupersedes(list string) ([]string, error) {
	if list == "" {
		return nil, nil
	}
	ids := strings.Split(list, ",")
	for _, id := range ids {
		if !validShortID(id) {
			return nil, ErrBadInput
		}
	}
	return ids, nil
}

// refuseSettledOriginals refuses a combined result whose original, or a result it supersedes, is
// already settled: kept, superseded or released by its own keep, or handled by a hand choice. The
// combine stays pending for the person to discard, but nothing of it is kept.
func refuseSettledOriginals(ctx context.Context, dir string, replaced []string) error {
	for _, id := range replaced {
		tip, err := revParse(ctx, dir, branchRef(id))
		if err != nil {
			return ErrUnsupportedLayout
		}
		if tip == "" {
			continue
		}
		kept, err := resultKept(ctx, dir, tip)
		if err != nil {
			return err
		}
		if kept {
			return ErrSettledElsewhere
		}
		superseded, released, err := supersedeState(ctx, dir, id)
		if err != nil {
			return err
		}
		if superseded || released {
			return ErrSettledElsewhere
		}
		if err := refuseIfHandled(ctx, dir, id); err != nil {
			if errors.Is(err, ErrResultHandled) {
				return ErrSettledElsewhere
			}
			return err
		}
	}
	return nil
}
