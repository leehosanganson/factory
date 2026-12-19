package projectsfolder

import "context"

// ResultPageText is one page of a saved result: its text when the job started (Base) and in the
// result (After). Changed says the result changes the page; OtherPages says it changes other
// files too. A page the result adds has an empty Base, and one it removes an empty After.
type ResultPageText struct {
	Base       string `json:"base"`
	After      string `json:"after"`
	Changed    bool   `json:"changed"`
	OtherPages bool   `json:"other_pages"`
}

// ResultPage reads one page on both sides of a saved result, so a live page can show the result's
// change to it as suggestions. It only reads.
func (f *Folder) ResultPage(ctx context.Context, name, shortID, pagePath string) (ResultPageText, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return ResultPageText{}, err
	}
	if !validShortID(shortID) || !ValidPagePath(pagePath) {
		return ResultPageText{}, ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return ResultPageText{}, ErrUnsupportedLayout
	}
	if tip == "" {
		return ResultPageText{}, ErrResultMissing
	}
	base, err := resultBase(ctx, dir, tip)
	if err != nil {
		return ResultPageText{}, err
	}
	changes, err := diffEntries(ctx, dir, base, tip)
	if err != nil {
		return ResultPageText{}, err
	}
	var out ResultPageText
	status := ""
	for _, change := range changes {
		if change.Path == pagePath {
			status = change.Status
			out.Changed = true
		} else {
			out.OtherPages = true
		}
	}
	if status != "A" {
		if mode, err := pageFileMode(ctx, dir, base, pagePath); err != nil {
			return ResultPageText{}, err
		} else if mode != "" {
			if out.Base, err = pageSideContent(ctx, dir, base, pagePath); err != nil {
				return ResultPageText{}, err
			}
		}
	}
	switch {
	case !out.Changed:
		out.After = out.Base
	case status != "D":
		if out.After, err = pageSideContent(ctx, dir, tip, pagePath); err != nil {
			return ResultPageText{}, err
		}
	}
	return out, nil
}
