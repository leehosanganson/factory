package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FollowupDirName is the folder a notebook follow-up's workspace gets its helper file in. The Worker
// removes it before a job's result is committed, so the helper file is never kept.
const FollowupDirName = ".factory-followup"

// followupDiffName is the file in FollowupDirName that holds the earlier result's changes.
const followupDiffName = "previous.diff"

// PrepareFollowup writes the earlier result's changes into the follow-up job's workspace at dest, as
// a patch named previous.diff. The earlier result is not in the notebook yet when it is pending, so
// the follow-up starts from the notebook's current version and gets its changes this way. A patch
// longer than ReviewMaxBytes is cut at a character boundary, with a line that says so. A patch can't hold
// a picture, so the pictures the earlier result added or changed are beside it, under their paths.
// A result that is no longer waiting, because it was discarded or already kept, combined, or chosen,
// returns ErrResultMissing and writes nothing: there is no pending change to carry over.
func (f *Folder) PrepareFollowup(ctx context.Context, name, shortID, dest string) error {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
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
		return ErrResultMissing
	}
	if err := refuseIfKept(ctx, dir, tip, shortID); err != nil {
		if isSettledResult(err) {
			return ErrResultMissing
		}
		return err
	}
	base, err := resultBase(ctx, dir, tip)
	if err != nil {
		return err
	}
	patch, err := gitRaw(ctx, dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv", base, tip)
	if err != nil {
		return ErrUnsupportedLayout
	}
	if len(patch) > ReviewMaxBytes {
		patch = strings.ToValidUTF8(patch[:ReviewMaxBytes], "") + "\n[The rest of the earlier change is not shown here.]\n"
	}
	changes, err := diffEntries(ctx, dir, base, tip)
	if err != nil {
		return err
	}
	helpers := filepath.Join(dest, FollowupDirName)
	if err := os.RemoveAll(helpers); err != nil {
		return ErrUnsupportedLayout
	}
	if err := os.MkdirAll(helpers, 0o700); err != nil {
		return ErrUnsupportedLayout
	}
	if err := os.WriteFile(filepath.Join(helpers, followupDiffName), []byte(patch), 0o600); err != nil {
		return ErrUnsupportedLayout
	}
	return copyResultPictures(ctx, dir, tip, helpers, changes)
}

// copyResultPictures writes the pictures a result added or changed under dest. One that Factory could not keep is
// left out; the person sees why when they look at that result.
func copyResultPictures(ctx context.Context, dir, tip, dest string, changes []resultChange) error {
	for _, change := range changes {
		if change.Status == "D" || !ValidPicturePath(change.Path) {
			continue
		}
		content, err := pageSideContent(ctx, dir, tip, change.Path)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if err := os.MkdirAll(filepath.Join(dest, notebookPagesDir), 0o700); err != nil {
			return ErrUnsupportedLayout
		}
		if err := os.WriteFile(filepath.Join(dest, change.Path), []byte(content), 0o600); err != nil {
			return ErrUnsupportedLayout
		}
	}
	return nil
}

// WaitingResults lists the short IDs of saved results that nobody has settled yet: not kept, not
// combined, not chosen by hand, and not undone. These are the changes waiting for review.
func (f *Folder) WaitingResults(ctx context.Context, name string) ([]string, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return nil, err
	}
	return waitingResults(ctx, dir)
}

func waitingResults(ctx context.Context, dir string) ([]string, error) {
	refs, err := gitRaw(ctx, dir, "for-each-ref", "--format=%(refname)", "refs/heads/factory/")
	if err != nil {
		return nil, ErrUnsupportedLayout
	}
	waiting := []string{}
	for _, ref := range strings.Fields(refs) {
		shortID := strings.TrimPrefix(ref, "refs/heads/factory/")
		if !validShortID(shortID) {
			continue
		}
		tip, err := revParse(ctx, dir, branchRef(shortID))
		if err != nil || tip == "" {
			return nil, ErrUnsupportedLayout
		}
		switch err := refuseIfKept(ctx, dir, tip, shortID); {
		case err == nil:
			waiting = append(waiting, shortID)
		case isSettledResult(err):
		default:
			return nil, err
		}
	}
	sort.Strings(waiting)
	return waiting, nil
}

// isSettledResult reports whether a refusal from refuseIfKept means the result is no longer waiting.
func isSettledResult(err error) bool {
	for _, settled := range []error{ErrResultKept, ErrResultRestored, ErrResultSuperseded, ErrResultReleased, ErrResultHandled} {
		if errors.Is(err, settled) {
			return true
		}
	}
	return false
}
