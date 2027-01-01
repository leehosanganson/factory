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

// KeptFiles is what a kept result did to the files of a notebook, by their names after pages/. Renamed has pages and
// pictures, and the others only pages. Changed has every page with new words, also the added and renamed ones.
type KeptFiles struct {
	Renamed                 []Rename
	Changed, Added, Removed []string
}

// KeptFiles returns what a kept result did. Git tells a renamed file by its text, so a file that also changed for the
// most part counts as one removed and one added. A result that is not kept is ErrResultNotKept.
func (f *Folder) KeptFiles(ctx context.Context, name, shortID string) (KeptFiles, error) {
	var kept KeptFiles
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return KeptFiles{}, err
	}
	if !validShortID(shortID) {
		return KeptFiles{}, ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return KeptFiles{}, ErrUnsupportedLayout
	}
	if tip == "" {
		return KeptFiles{}, ErrResultMissing
	}
	keep, err := keptMergeOf(ctx, dir, tip)
	if err != nil {
		return KeptFiles{}, err
	}
	before, err := commitParentOf(ctx, dir, keep)
	if err != nil {
		return KeptFiles{}, err
	}
	out, err := gitRaw(ctx, dir, "diff", "--name-status", "-z", "--find-renames", "--diff-filter=AMDR", "--no-textconv", "--no-ext-diff", before, keep, "--")
	if err != nil {
		return KeptFiles{}, historyFailure(err)
	}
	fields := nulSplit(out)
	for len(fields) > 0 {
		if (fields[0] == "A" || fields[0] == "M" || fields[0] == "D") && len(fields) >= 2 {
			if file := strings.TrimPrefix(fields[1], "pages/"); ValidPagePath(fields[1]) {
				switch fields[0] {
				case "D":
					kept.Removed = append(kept.Removed, file)
				case "A":
					kept.Added = append(kept.Added, file)
					fallthrough
				default:
					kept.Changed = append(kept.Changed, file)
				}
			}
			fields = fields[2:]
			continue
		}
		if !strings.HasPrefix(fields[0], "R") || len(fields) < 3 {
			return KeptFiles{}, ErrUnsupportedLayout
		}
		from, to := fields[1], fields[2]
		fields = fields[3:]
		if ValidPagePath(to) {
			kept.Changed = append(kept.Changed, strings.TrimPrefix(to, "pages/"))
		}
		if ValidPagePath(from) && ValidPagePath(to) || ValidPicturePath(from) && ValidPicturePath(to) {
			kept.Renamed = append(kept.Renamed, Rename{From: strings.TrimPrefix(from, "pages/"), To: strings.TrimPrefix(to, "pages/")})
		}
	}
	return kept, nil
}
