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

// KeptFiles returns the files that got another name when a result was kept, and the pages it changed, by their names after
// pages/. Git tells a renamed file by its text, so a file that also changed for the most part counts as a new one. A
// result that is not kept is ErrResultNotKept.
func (f *Folder) KeptFiles(ctx context.Context, name, shortID string) (renames []Rename, changed []string, err error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	if !validShortID(shortID) {
		return nil, nil, ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return nil, nil, ErrUnsupportedLayout
	}
	if tip == "" {
		return nil, nil, ErrResultMissing
	}
	keep, err := keptMergeOf(ctx, dir, tip)
	if err != nil {
		return nil, nil, err
	}
	before, err := commitParentOf(ctx, dir, keep)
	if err != nil {
		return nil, nil, err
	}
	out, err := gitRaw(ctx, dir, "diff", "--name-status", "-z", "--find-renames", "--diff-filter=AMR", "--no-textconv", "--no-ext-diff", before, keep, "--")
	if err != nil {
		return nil, nil, historyFailure(err)
	}
	fields := nulSplit(out)
	for len(fields) > 0 {
		if (fields[0] == "A" || fields[0] == "M") && len(fields) >= 2 {
			if ValidPagePath(fields[1]) {
				changed = append(changed, strings.TrimPrefix(fields[1], "pages/"))
			}
			fields = fields[2:]
			continue
		}
		if !strings.HasPrefix(fields[0], "R") || len(fields) < 3 {
			return nil, nil, ErrUnsupportedLayout
		}
		from, to := fields[1], fields[2]
		fields = fields[3:]
		if ValidPagePath(to) {
			changed = append(changed, strings.TrimPrefix(to, "pages/"))
		}
		if ValidPagePath(from) && ValidPagePath(to) || ValidPicturePath(from) && ValidPicturePath(to) {
			renames = append(renames, Rename{From: strings.TrimPrefix(from, "pages/"), To: strings.TrimPrefix(to, "pages/")})
		}
	}
	return renames, changed, nil
}
