package projectsfolder

import (
	"context"
	"strings"
)

// Rename is a page or picture that a result gave another file name. The names are those after pages/.
type Rename struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// KeptRenames returns the files that got another name when a result was kept. Git tells a renamed file by its text, so a
// file that also changed for the most part counts as a new one. A result that is not kept is ErrResultNotKept.
func (f *Folder) KeptRenames(ctx context.Context, name, shortID string) ([]Rename, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return nil, err
	}
	if !validShortID(shortID) {
		return nil, ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return nil, ErrUnsupportedLayout
	}
	if tip == "" {
		return nil, ErrResultMissing
	}
	keep, err := keptMergeOf(ctx, dir, tip)
	if err != nil {
		return nil, err
	}
	before, err := commitParentOf(ctx, dir, keep)
	if err != nil {
		return nil, err
	}
	out, err := gitRaw(ctx, dir, "diff", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--no-textconv", "--no-ext-diff", before, keep, "--")
	if err != nil {
		return nil, historyFailure(err)
	}
	fields := nulSplit(out)
	if len(fields)%3 != 0 {
		return nil, ErrUnsupportedLayout
	}
	var renames []Rename
	for i := 0; i < len(fields); i += 3 {
		from, to := fields[i+1], fields[i+2]
		if ValidPagePath(from) && ValidPagePath(to) || ValidPicturePath(from) && ValidPicturePath(to) {
			renames = append(renames, Rename{From: strings.TrimPrefix(from, "pages/"), To: strings.TrimPrefix(to, "pages/")})
		}
	}
	return renames, nil
}
