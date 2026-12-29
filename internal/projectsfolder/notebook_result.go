package projectsfolder

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ReviewMaxBytes caps the changed text Review returns, before and after text together. A
// Review answer must fit the call channel's 1 MB message limit once it is encoded as JSON.
const ReviewMaxBytes = 128 << 10

const (
	problemOutsidePages = "This change touches a file outside the notebook's pages, which Factory can't keep. Discard these changes, then assign the work again and limit it to the notebook's pages."
	problemPageLink     = "This page is a link to another file, which Factory can't show or keep. Discard these changes, then assign the work again and say the page must be a normal file."
	problemPageNotText  = "This page is not plain text, which Factory can't show or keep. Discard these changes, then assign the work again and say the page must be plain text."
	problemPageTooLarge = "This page is larger than 256 KB, which Factory can't keep. Discard these changes, then assign the work again and say the page must be shorter."
	problemPageUnread   = "Factory couldn't read this page's changes. Discard these changes, then assign the work again."
	problemPageTwin     = "Another page already has this name, or one that differs only in capital letters or accents. Discard these changes, then assign the work again and ask for another name."
	problemPageNewName  = "Some computers can't hold a file with this page's name. Discard these changes, then assign the work again and ask for another name."
	keepSubjectPrefix   = "Kept Factory's changes"

	problemPictureLink     = "This picture is a link to another file, which Factory can't show or keep. Discard these changes, then assign the work again and say the picture must be a normal file."
	problemPictureKind     = "This file is not the kind of picture its name says, so Factory can't show or keep it. Discard these changes, then assign the work again and ask for a real PNG, JPEG, GIF or WebP picture."
	problemPictureTooLarge = "This picture is larger than 10 MB, which Factory can't keep. Discard these changes, then assign the work again and ask for a smaller picture."
	problemPictureUnread   = "Factory couldn't read this picture. Discard these changes, then assign the work again."
	problemPictureTwin     = "Another picture already has this name, or one that differs only in capital letters or accents. Discard these changes, then assign the work again and ask for another name."
)

// ReviewRegion is one place where a page changed. Before is the text the result removed and
// After is the text it added. The line ranges are 1-based and inclusive. A side with no lines
// has an end one less than its start, and its start is the line the text would appear at.
type ReviewRegion struct {
	BeforeStart int    `json:"before_start"`
	BeforeEnd   int    `json:"before_end"`
	AfterStart  int    `json:"after_start"`
	AfterEnd    int    `json:"after_end"`
	Before      string `json:"before"`
	After       string `json:"after"`
}

// ReviewPage is one file a result changes. Status is "added", "removed" or "changed". Problem
// names why Factory cannot keep the file; a page with a problem has no regions.
type ReviewPage struct {
	Path    string         `json:"path"`
	Title   string         `json:"title"`
	Status  string         `json:"status"`
	Problem string         `json:"problem,omitempty"`
	Regions []ReviewRegion `json:"regions"`
}

// ReviewResult is what Factory's result changes. Truncated says that not every region fits in
// the answer; TruncatedReason says why in plain words. Kept says the result is already in the notebook.
type ReviewResult struct {
	Kept            bool         `json:"kept"`
	Pages           []ReviewPage `json:"pages"`
	Truncated       bool         `json:"truncated"`
	TruncatedReason string       `json:"truncated_reason,omitempty"`
}

// ClashError reports pages that changed both in the notebook and in a result. Base, Mine and
// Theirs are the commits a later combine step needs: the common ancestor, the notebook's
// current version, and the result.
type ClashError struct {
	Pages  []string `json:"pages"`
	Base   string   `json:"base"`
	Mine   string   `json:"mine"`
	Theirs string   `json:"theirs"`
}

func (e *ClashError) Error() string { return ErrChangesClash.Error() }

// Unwrap lets errors.Is match ErrChangesClash.
func (e *ClashError) Unwrap() error { return ErrChangesClash }

// ChangedSinceKeepError lists the pages that changed after a result was kept, which stops a restore.
type ChangedSinceKeepError struct {
	Pages []string `json:"pages"`
}

func (e *ChangedSinceKeepError) Error() string { return ErrPagesChangedSince.Error() }

// Unwrap lets errors.Is match ErrPagesChangedSince.
func (e *ChangedSinceKeepError) Unwrap() error { return ErrPagesChangedSince }

// resultChange is one file a result changes. Status is git's letter: A, D, M or T.
type resultChange struct {
	Status string
	Path   string
}

// resultBase returns the single parent of a result commit, which is the notebook's version
// when the job started. A result with another shape is refused.
func resultBase(ctx context.Context, dir, tip string) (string, error) {
	parents, err := commitParents(ctx, dir, tip)
	if err != nil {
		return "", err
	}
	if len(parents) != 1 {
		return "", ErrUnsupportedLayout
	}
	return parents[0], nil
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

// resultKept reports whether a result is already in the notebook's history.
func resultKept(ctx context.Context, dir, tip string) (bool, error) {
	return isAncestor(ctx, dir, tip, "HEAD")
}

// diffEntries lists the files that differ between two commits, in path order.
func diffEntries(ctx context.Context, dir, from, to string) ([]resultChange, error) {
	out, err := gitRaw(ctx, dir, "diff", "--name-status", "-z", "--no-renames", "--no-textconv", "--no-ext-diff", from, to, "--")
	if err != nil {
		return nil, historyFailure(err)
	}
	fields := nulSplit(out)
	if len(fields)%2 != 0 {
		return nil, ErrUnsupportedLayout
	}
	changes := make([]resultChange, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		changes = append(changes, resultChange{Status: fields[i], Path: fields[i+1]})
	}
	return changes, nil
}

// pageFileMode returns the git mode of a page at a commit, or "" when the page is absent.
func pageFileMode(ctx context.Context, dir, rev, pagePath string) (string, error) {
	out, err := git(ctx, dir, "ls-tree", rev, "--", pagePath)
	if err != nil {
		return "", historyFailure(err)
	}
	mode, _, _ := strings.Cut(out, " ")
	return mode, nil
}

// errPageLink reports a page that is a symbolic link. It matches ErrPageUnsupported, so callers that
// only check for an unsupported page keep working, and the review can say that the page is a link.
var errPageLink = pageLinkError{}

type pageLinkError struct{}

func (pageLinkError) Error() string { return ErrPageUnsupported.Error() }

// Is makes the link error match ErrPageUnsupported.
func (pageLinkError) Is(target error) bool { return target == ErrPageUnsupported }

// pageSideContent returns a page's content at a commit. A page must be a regular file
// (100644 or 100755), at most MaxPageBytes, and plain text, or the change is refused. For a picture
// it returns the picture's bytes, once pictureVersion has checked them.
func pageSideContent(ctx context.Context, dir, rev, pagePath string) (string, error) {
	mode, err := pageFileMode(ctx, dir, rev, pagePath)
	if err != nil {
		return "", err
	}
	if mode == "120000" {
		return "", errPageLink
	}
	if mode != "100644" && mode != "100755" {
		return "", ErrPageUnsupported
	}
	if ValidPicturePath(pagePath) {
		return pictureVersion(ctx, dir, pagePath, rev)
	}
	return versionContent(ctx, dir, pagePath, rev)
}

// changeProblem reads both sides of one changed file. It returns the file's problem, which is
// empty when Factory can show and keep it, along with the page's content on each side. names holds
// the problems with the names of added pages, from resultNameProblems.
func changeProblem(ctx context.Context, dir string, change resultChange, base, tip string, names map[string]string) (before, after, problem string, err error) {
	if !ValidPagePath(change.Path) && !ValidPicturePath(change.Path) {
		return "", "", problemOutsidePages, nil
	}
	if problem := names[change.Path]; problem != "" {
		return "", "", problem, nil
	}
	if change.Status != "A" {
		before, err = pageSideContent(ctx, dir, base, change.Path)
		if err != nil {
			return "", "", pageProblemText(change.Path, err), nil
		}
	}
	if change.Status != "D" {
		after, err = pageSideContent(ctx, dir, tip, change.Path)
		if err != nil {
			return "", "", pageProblemText(change.Path, err), nil
		}
	}
	return before, after, "", nil
}

// resultNameProblems is addedPageProblems for a result with this tip. head is the notebook's
// version the result would be kept in, or empty when it is already kept.
func resultNameProblems(ctx context.Context, dir string, changes []resultChange, tip, head string) (map[string]string, error) {
	if !slices.ContainsFunc(changes, func(change resultChange) bool { return change.Status == "A" }) {
		return nil, nil
	}
	inResult, err := notebookFileSizes(ctx, dir, tip)
	if err != nil {
		return nil, err
	}
	var present map[string]int64
	if head != "" {
		if present, err = notebookFileSizes(ctx, dir, head); err != nil {
			return nil, err
		}
	}
	return addedPageProblems(changes, inResult, present), nil
}

// pageProblemText maps a page or picture read failure to the plain problem shown for the file, with
// the next step the person can take.
func pageProblemText(changed string, err error) string {
	if ValidPicturePath(changed) {
		switch {
		case errors.Is(err, errPageLink):
			return problemPictureLink
		case errors.Is(err, ErrPictureKind):
			return problemPictureKind
		case errors.Is(err, ErrPictureTooLarge):
			return problemPictureTooLarge
		}
		return problemPictureUnread
	}
	switch {
	case errors.Is(err, errPageLink):
		return problemPageLink
	case errors.Is(err, ErrPageUnsupported):
		return problemPageNotText
	case errors.Is(err, ErrPageTooLarge):
		return problemPageTooLarge
	}
	return problemPageUnread
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// hunkRange turns a unified-diff range (start and count) into 1-based inclusive bounds. A
// zero count is an empty side, placed after the line named by start.
func hunkRange(start, count int) (int, int) {
	if count == 0 {
		return start + 1, start
	}
	return start, start + count - 1
}

// parseRegions reads the regions from a zero-context unified diff of one file. Each hunk is one region.
func parseRegions(diff string) []ReviewRegion {
	var regions []ReviewRegion
	var region ReviewRegion
	var before, after []string
	oldLeft, newLeft := 0, 0
	for _, line := range strings.Split(diff, "\n") {
		if oldLeft == 0 && newLeft == 0 {
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			oldStart, _ := strconv.Atoi(m[1])
			oldCount, newCount := 1, 1
			if m[2] != "" {
				oldCount, _ = strconv.Atoi(m[2])
			}
			newStart, _ := strconv.Atoi(m[3])
			if m[4] != "" {
				newCount, _ = strconv.Atoi(m[4])
			}
			region = ReviewRegion{}
			region.BeforeStart, region.BeforeEnd = hunkRange(oldStart, oldCount)
			region.AfterStart, region.AfterEnd = hunkRange(newStart, newCount)
			before, after = nil, nil
			oldLeft, newLeft = oldCount, newCount
			continue
		}
		switch {
		case oldLeft > 0 && strings.HasPrefix(line, "-"):
			before = append(before, line[1:])
			oldLeft--
		case newLeft > 0 && strings.HasPrefix(line, "+"):
			after = append(after, line[1:])
			newLeft--
		default:
			continue
		}
		if oldLeft == 0 && newLeft == 0 {
			region.Before = strings.Join(before, "\n")
			region.After = strings.Join(after, "\n")
			regions = append(regions, region)
		}
	}
	return regions
}

// pageRegions returns the regions where one page changed between two commits.
func pageRegions(ctx context.Context, dir, base, tip, pagePath string) ([]ReviewRegion, error) {
	out, err := gitRaw(ctx, dir, "diff", "-U0", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", base, tip, "--", pagePath)
	if err != nil {
		return nil, historyFailure(err)
	}
	return parseRegions(out), nil
}

// reviewChanges builds the Review answer for a result. It lists the first MaxNotebookPages
// files and reads regions for them while the total changed text fits ReviewMaxBytes. Each
// cap that applies is named in TruncatedReason.
func reviewChanges(ctx context.Context, dir, base, tip string, kept bool) (ReviewResult, error) {
	changes, err := diffEntries(ctx, dir, base, tip)
	if err != nil {
		return ReviewResult{}, err
	}
	review := ReviewResult{Kept: kept, Pages: []ReviewPage{}}
	var reasons []string
	if len(changes) > MaxNotebookPages {
		changes = changes[:MaxNotebookPages]
		review.Truncated = true
		reasons = append(reasons, fmt.Sprintf("This result changes more than %d files, so only the first %d are listed.", MaxNotebookPages, MaxNotebookPages))
	}
	head := "HEAD"
	if kept {
		head = ""
	}
	names, err := resultNameProblems(ctx, dir, changes, tip, head)
	if err != nil {
		return ReviewResult{}, err
	}
	used := 0
	textCapped := false
	for _, change := range changes {
		before, after, problem, err := changeProblem(ctx, dir, change, base, tip, names)
		if err != nil {
			return ReviewResult{}, err
		}
		content := after
		if change.Status == "D" {
			content = before
		}
		title := ""
		if ValidPicturePath(change.Path) {
			title = pictureTitle(change.Path)
		} else {
			title = pageTitle(change.Path, content)
		}
		page := ReviewPage{Path: change.Path, Title: title, Status: changeStatus(change.Status), Problem: problem, Regions: []ReviewRegion{}}
		if problem == "" && !textCapped && !ValidPicturePath(change.Path) {
			regions, err := pageRegions(ctx, dir, base, tip, change.Path)
			if err != nil {
				return ReviewResult{}, err
			}
			for _, region := range regions {
				size := len(region.Before) + len(region.After)
				if used+size > ReviewMaxBytes {
					textCapped = true
					break
				}
				used += size
				page.Regions = append(page.Regions, region)
			}
		}
		review.Pages = append(review.Pages, page)
	}
	if textCapped {
		review.Truncated = true
		reasons = append(reasons, "The changed text is too long to show in full, so later regions are left out.")
	}
	if review.Truncated {
		review.TruncatedReason = strings.Join(append(reasons, "Keep or Discard still applies to the whole result."), " ")
	}
	return review, nil
}

// changeStatus names a file change in plain words.
func changeStatus(letter string) string {
	switch letter {
	case "A":
		return "added"
	case "D":
		return "removed"
	}
	return "changed"
}

// ReviewResult lists the pages a saved result changes, with the changed regions of each.
// It changes nothing in the notebook.
func (f *Folder) ReviewResult(ctx context.Context, name, shortID string) (ReviewResult, error) {
	unlock := f.lockProject(name)
	defer unlock()
	dir, _, err := f.openNotebookLocked(ctx, name)
	if err != nil {
		return ReviewResult{}, err
	}
	if !validShortID(shortID) {
		return ReviewResult{}, ErrBadInput
	}
	tip, err := revParse(ctx, dir, branchRef(shortID))
	if err != nil {
		return ReviewResult{}, ErrUnsupportedLayout
	}
	if tip == "" {
		return ReviewResult{}, ErrResultMissing
	}
	base, err := resultBase(ctx, dir, tip)
	if err != nil {
		return ReviewResult{}, err
	}
	kept, err := resultKept(ctx, dir, tip)
	if err != nil {
		return ReviewResult{}, err
	}
	if !kept {
		// A result a kept combine result replaced is handled, so the review reports it as kept.
		// A released result is not kept: its changes were restored away.
		kept, _, err = supersedeState(ctx, dir, shortID)
		if err != nil {
			return ReviewResult{}, err
		}
	}
	return reviewChanges(ctx, dir, base, tip, kept)
}

// keepSubjectMax is the longest commit subject Keep writes, in characters.
const keepSubjectMax = 72

// keepSubject is the commit subject for a kept result: a plain summary of the request. A subject
// too long for keepSubjectMax is cut at the last word that fits, and ends with an ellipsis. A
// cut that leaves no whole word after the prefix falls back to the last space in the prefix.
func keepSubject(request string) string {
	return resultSubject(keepSubjectPrefix, request)
}

// resultSubject is a commit subject made of a prefix and the request, cut as keepSubject cuts.
func resultSubject(prefix, request string) string {
	text := strings.Join(strings.Fields(request), " ")
	subject := []rune(prefix)
	if text != "" {
		subject = []rune(prefix + ": " + text)
	}
	if len(subject) <= keepSubjectMax {
		return string(subject)
	}
	cut := subject[:keepSubjectMax-1]
	for i := len(cut) - 1; i > 0; i-- {
		if cut[i] == ' ' {
			cut = cut[:i]
			break
		}
	}
	return strings.TrimRight(string(cut), " :") + "…"
}

// notebookFileSizes lists the valid pages and pictures in a commit, with their size in bytes.
func notebookFileSizes(ctx context.Context, dir, rev string) (map[string]int64, error) {
	out, err := gitRaw(ctx, dir, "ls-tree", "-r", "-l", "-z", rev, "--", notebookPagesDir)
	if err != nil {
		return nil, historyFailure(err)
	}
	files := map[string]int64{}
	for _, entry := range nulSplit(out) {
		// Each entry is the mode, type, object and size, then a tab and the path.
		facts, file, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(facts)
		if len(fields) != 4 || !ValidPagePath(file) && !ValidPicturePath(file) {
			continue
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			// Something without a size, such as a link to another project, still takes the name.
			size = 0
		}
		files[file] = size
	}
	return files, nil
}

// KeepResult merges a saved result into the notebook under the notebook's lock. Outside
// edits are committed as You first. The merge is refused, and nothing changes, when the
// result is already kept, when it changes files Factory cannot keep, when a page would
// exceed the page limit, or when a page it changes also changed in the notebook since the
// result's base. A clash names the pages and the commits a combine step needs.
func (f *Folder) KeepResult(ctx context.Context, name, shortID, request string) error {
	return f.KeepCombinedResult(ctx, name, shortID, request, "")
}

// KeepCombinedResult is KeepResult for a combine result. Supersedes lists, comma separated, the
// results it replaces: the result it combined and, for a combine of a combine, the root original.
// The kept merge records each one, so those results stop being pending.
func (f *Folder) KeepCombinedResult(ctx context.Context, name, shortID, request, supersedes string, credits ...string) error {
	return f.keepResult(ctx, name, shortID, request, supersedes, false, nil, credits)
}

// KeepSupportedPages keeps the pages of a result that Factory can keep, and leaves out every other
// changed file: a page with a problem and a file outside pages/. The left-out files keep the
// notebook's version, so a file outside pages/ is never written. A result with more than
// MaxNotebookPages files, a result with no page that can be kept and a clash on any changed file,
// left out or not, are still refused. Keep is refused with the same errors otherwise. The kept merge
// is one version that restore-before can undo.
func (f *Folder) KeepSupportedPages(ctx context.Context, name, shortID, request, supersedes string, credits ...string) error {
	return f.keepResult(ctx, name, shortID, request, supersedes, true, nil, credits)
}

// KeepReviewedPages refuses a partial Keep if a different set of paths can now be kept.
func (f *Folder) KeepReviewedPages(ctx context.Context, name, shortID, request, supersedes string, expected []string, credits ...string) error {
	if expected == nil {
		return ErrBadInput
	}
	return f.keepResult(ctx, name, shortID, request, supersedes, true, expected, credits)
}

// keepResult is the Keep of a result. With skipProblems, pages with a problem are left out and the
// rest are kept; without it, any problem refuses the whole result.
func (f *Folder) keepResult(ctx context.Context, name, shortID, request, supersedes string, skipProblems bool, expected, credits []string) error {
	replaced, err := parseSupersedes(supersedes)
	if err != nil {
		return err
	}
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
		return err
	}
	if err := refuseSettledOriginals(ctx, dir, replaced); err != nil {
		return err
	}
	if err := commitOutsideEdits(ctx, dir); err != nil {
		return err
	}
	if err := requireNotebookClean(ctx, dir); err != nil {
		return err
	}
	base, err := resultBase(ctx, dir, tip)
	if err != nil {
		return err
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return ErrUnsupportedLayout
	}
	changes, err := diffEntries(ctx, dir, base, tip)
	if err != nil {
		return err
	}
	if len(changes) > MaxNotebookPages {
		return ErrResultUnsupported
	}
	keep, left, err := splitByProblems(ctx, dir, changes, base, tip, head, skipProblems)
	if err != nil {
		return err
	}
	if expected != nil {
		if len(keep) != len(expected) {
			return ErrKeepPathsChanged
		}
		for _, change := range keep {
			if !slices.Contains(expected, change.Path) {
				return ErrKeepPathsChanged
			}
		}
	}
	if len(keep) == 0 && len(left) > 0 {
		return ErrResultUnsupported
	}
	if err := f.checkRoomAfterKeep(ctx, dir, keep, head, tip, nil); err != nil {
		return err
	}
	clash, err := clashingPages(ctx, dir, base, head, changes)
	if err != nil {
		return err
	}
	if len(clash) > 0 {
		return &ClashError{Pages: clash, Base: base, Mine: head, Theirs: tip}
	}
	if err := refuseOverwrites(ctx, dir, tip); err != nil {
		return err
	}
	message := keepMessage(request, replaced)
	for _, line := range contributorTrailers(credits) {
		message += "\n" + line
	}
	if len(left) > 0 {
		return mergeKeptPages(ctx, dir, message, head, tip, keep)
	}
	if err := runStep(ctx, dir, "merge", nil, "--quiet", "--no-ff", "-m", message, tip); err != nil {
		if errors.Is(err, ErrConflict) {
			return &ClashError{Pages: clash, Base: base, Mine: head, Theirs: tip}
		}
		return err
	}
	return nil
}

// keepMessage is the merge commit message of a Keep: its subject, its trailers and one
// Factory-Supersedes trailer for each result it replaces.
func keepMessage(request string, replaced []string) string {
	message := keepSubject(request) + "\n\nFactory-Actor: factory\nFactory-Kind: keep"
	for _, id := range replaced {
		message += "\nFactory-Supersedes: " + id
	}
	return message
}

// splitByProblems sorts a result's changed files into the ones Factory can keep and the files it
// leaves out. Without skipProblems, any problem refuses the result as ErrResultUnsupported. With
// skipProblems, every file with a problem is left out, including a file outside pages/.
func splitByProblems(ctx context.Context, dir string, changes []resultChange, base, tip, head string, skipProblems bool) (keep, left []resultChange, err error) {
	names, err := resultNameProblems(ctx, dir, changes, tip, head)
	if err != nil {
		return nil, nil, err
	}
	for _, change := range changes {
		_, _, problem, err := changeProblem(ctx, dir, change, base, tip, names)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case problem == "":
			keep = append(keep, change)
		case skipProblems:
			left = append(left, change)
		default:
			return nil, nil, ErrResultUnsupported
		}
	}
	return keep, left, nil
}

// mergeKeptPages merges a result with only the keep changes applied. The merge starts from the
// notebook's tree (the ours strategy), so each left-out file keeps the notebook's version, and each
// kept page takes the result's version. The result is still the second parent, so it counts as kept
// and restore-before undoes exactly these pages. A failure before the commit leaves no merge behind.
func mergeKeptPages(ctx context.Context, dir, message, head, tip string, keep []resultChange) error {
	if err := runStep(ctx, dir, "merge", nil, "--quiet", "--no-ff", "--no-commit", "-s", "ours", tip); err != nil {
		return ErrUnsupportedLayout
	}
	if err := applyChoice(ctx, dir, ChooseFactory, keep, nil, head, tip); err != nil {
		abortMerge(ctx, dir)
		return err
	}
	if _, err := git(ctx, dir, append(gitIdentity(), "commit", "--quiet", "-m", message)...); err != nil {
		abortMerge(ctx, dir)
		return ErrUnsupportedLayout
	}
	return nil
}

// checkRoomAfterKeep refuses to give the changed files their content at tip when the notebook would
// then have more pages or pictures than it may hold, or when its pictures would take the room it needs
// to stay open. both holds the files whose own version stays beside the one at tip.
func (f *Folder) checkRoomAfterKeep(ctx context.Context, dir string, changes []resultChange, head, tip string, both []string) error {
	now, err := notebookFileSizes(ctx, dir, head)
	if err != nil {
		return err
	}
	kept, err := notebookFileSizes(ctx, dir, tip)
	if err != nil {
		return err
	}
	after := maps.Clone(now)
	var pictureGrowth int64
	beside := 0
	for _, change := range changes {
		size, inResult := kept[change.Path]
		if _, stays := now[change.Path]; stays && slices.Contains(both, change.Path) {
			if inResult && ValidPicturePath(change.Path) {
				beside++
				pictureGrowth += size
			}
			continue
		}
		if ValidPicturePath(change.Path) {
			pictureGrowth += size - now[change.Path]
		}
		if inResult {
			after[change.Path] = size
		} else {
			delete(after, change.Path)
		}
	}
	pagesNow, picturesNow := countNotebookFiles(now)
	pages, pictures := countNotebookFiles(after)
	pictures += beside
	switch {
	case pages > MaxNotebookPages && pages > pagesNow:
		return ErrNotebookFull
	case pictures > MaxNotebookPictures && pictures > picturesNow:
		return ErrPicturesFull
	case pictureGrowth > 0 && !f.roomForPicture(dir, pictureGrowth):
		return ErrPicturesNoRoom
	}
	return nil
}

// countNotebookFiles counts the pages and the pictures in a list of a notebook's files.
func countNotebookFiles(files map[string]int64) (pages, pictures int) {
	for file := range files {
		if ValidPicturePath(file) {
			pictures++
		} else {
			pages++
		}
	}
	return pages, pictures
}

// clashingPages returns the pages a result changes that the notebook also changed since base,
// sorted by path.
func clashingPages(ctx context.Context, dir, base, head string, changes []resultChange) ([]string, error) {
	mine, err := diffEntries(ctx, dir, base, head)
	if err != nil {
		return nil, err
	}
	var clash []string
	for _, theirs := range changes {
		if slices.ContainsFunc(mine, func(change resultChange) bool { return change.Path == theirs.Path }) {
			clash = append(clash, theirs.Path)
		}
	}
	slices.Sort(clash)
	return clash, nil
}

// DiscardResult deletes a saved result's copy in the notebook. A result that is already kept
// cannot be discarded; it stays in the notebook's history.
func (f *Folder) DiscardResult(ctx context.Context, name, shortID string) error {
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
	// A released result may be discarded: its changes are not in the notebook, so this only removes the saved copy.
	if err := refuseIfKept(ctx, dir, tip, shortID); err != nil && !errors.Is(err, ErrResultReleased) {
		return err
	}
	if _, err := git(ctx, dir, "update-ref", "-d", branchRef(shortID), tip); err != nil {
		return ErrUnsupportedLayout
	}
	return nil
}

// keptMergeOf returns the merge commit that kept a result: the merge on the notebook's
// first-parent history whose second parent is the result.
func keptMergeOf(ctx context.Context, dir, tip string) (string, error) {
	out, err := git(ctx, dir, "rev-list", "--first-parent", "--merges", "--parents", "HEAD", "--")
	if err != nil {
		return "", historyFailure(err)
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == tip {
			return fields[0], nil
		}
	}
	return "", ErrResultNotKept
}

// RestoreBeforeResult puts back the pages a kept result changed, as they were just before it
// was kept. It is a new save by You, not a rewrite of history. Nothing is restored when any of
// those pages changed after the Keep; the error names them.
func (f *Folder) RestoreBeforeResult(ctx context.Context, name, shortID string, credits ...string) error {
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
	kept, err := resultKept(ctx, dir, tip)
	if err != nil {
		return err
	}
	if !kept {
		superseded, released, err := supersedeState(ctx, dir, shortID)
		if err != nil {
			return err
		}
		if superseded {
			return ErrResultSuperseded
		}
		if released {
			return ErrResultReleased
		}
		if err := refuseIfHandled(ctx, dir, shortID); err != nil {
			return err
		}
	}
	keep, err := keptMergeOf(ctx, dir, tip)
	if err != nil {
		return err
	}
	replaced, err := keptSupersedes(ctx, dir, keep)
	if err != nil {
		return err
	}
	if err := commitOutsideEdits(ctx, dir); err != nil {
		return err
	}
	if err := requireNotebookClean(ctx, dir); err != nil {
		return err
	}
	before, err := commitParentOf(ctx, dir, keep)
	if err != nil {
		return err
	}
	changes, err := diffEntries(ctx, dir, before, keep)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		if !ValidPagePath(change.Path) && !ValidPicturePath(change.Path) {
			return ErrResultUnsupported
		}
		paths = append(paths, change.Path)
	}
	since, err := changedSince(ctx, dir, keep, paths)
	if err != nil {
		return err
	}
	if len(since) == 0 {
		since, err = restoreTwins(dir, changes)
		if err != nil {
			return err
		}
	}
	if len(since) > 0 {
		return &ChangedSinceKeepError{Pages: since}
	}
	if err := f.checkRoomAfterKeep(ctx, dir, changes, "HEAD", before, nil); err != nil {
		return err
	}
	if err := writeBeforeContent(ctx, dir, before, changes); err != nil {
		resetRestoredPaths(ctx, dir, paths)
		return err
	}
	if _, err := git(ctx, dir, append([]string{"add", "--all", "--"}, paths...)...); err != nil {
		resetRestoredPaths(ctx, dir, paths)
		return ErrUnsupportedLayout
	}
	// The results this Keep replaced were combined into it, so their changes are removed with it.
	// Each one is released, which lets it be discarded but not kept again.
	trailers := append([]string{"Factory-Restored: " + before}, contributorTrailers(credits)...)
	for _, id := range replaced {
		trailers = append(trailers, "Factory-Released: "+id)
	}
	if err := commitAs(ctx, dir, ActorYou, "Restored the version before Factory's result was kept", "restore", trailers...); err != nil {
		resetRestoredPaths(ctx, dir, paths)
		return err
	}
	return nil
}

// restoreWriteFault, when a test sets it, fails the write of a page during a restore, so the
// rollback can be checked. It is nil in normal use.
var restoreWriteFault func(path string) error

// restoreTwins finds the pages made since the Keep whose names differ only in case or accents from a page the
// restore would bring back. A Mac or Windows disk holds the two as one file, so the restore would replace them.
func restoreTwins(dir string, changes []resultChange) ([]string, error) {
	added := map[string]bool{}
	for _, change := range changes {
		added[change.Path] = change.Status == "A"
	}
	var twins []string
	for _, change := range changes {
		if change.Status != "D" {
			continue
		}
		_, twin, err := pageOnDisk(dir, change.Path)
		if err != nil {
			return nil, err
		}
		if page := notebookPagesDir + "/" + twin; twin != "" && !added[page] {
			twins = append(twins, page)
		}
	}
	return twins, nil
}

// writeBeforeContent puts each changed page back to its content in the commit before the Keep.
// The pages the Keep added are removed first: one of them can be the same file as a page that comes back.
func writeBeforeContent(ctx context.Context, dir, before string, changes []resultChange) error {
	for _, change := range changes {
		if change.Status == "A" {
			if err := os.Remove(filepath.Join(dir, change.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return ErrUnsupportedLayout
			}
		}
	}
	for _, change := range changes {
		if change.Status == "A" {
			continue
		}
		content, err := pageSideContent(ctx, dir, before, change.Path)
		if err != nil {
			return err
		}
		if restoreWriteFault != nil {
			if err := restoreWriteFault(change.Path); err != nil {
				return ErrUnsupportedLayout
			}
		}
		if err := writePageAtomic(dir, change.Path, content); err != nil {
			return ErrUnsupportedLayout
		}
	}
	return nil
}

// resetRestoredPaths puts the given pages back to the notebook's current commit, in the index
// and in the folder, after a restore fails part-way. A page the commit does not have is removed.
func resetRestoredPaths(ctx context.Context, dir string, paths []string) {
	_, _ = git(ctx, dir, append([]string{"reset", "-q", "HEAD", "--"}, paths...)...)
	for _, p := range paths {
		if _, err := git(ctx, dir, "cat-file", "-e", "HEAD:"+p); err == nil {
			_, _ = git(ctx, dir, "checkout", "--", p)
		} else {
			_ = os.Remove(filepath.Join(dir, p))
		}
	}
}

// refuseIfKept refuses a Keep or Discard of a result that is no longer pending. A kept result
// that a restore-before has since undone gets its own refusal, because Restore no longer
// applies. A result that a kept combine result replaced is refused as done.
func refuseIfKept(ctx context.Context, dir, tip, shortID string) error {
	kept, err := resultKept(ctx, dir, tip)
	if err != nil {
		return err
	}
	if !kept {
		superseded, released, err := supersedeState(ctx, dir, shortID)
		if err != nil {
			return err
		}
		if superseded {
			return ErrResultSuperseded
		}
		if released {
			return ErrResultReleased
		}
		return refuseIfHandled(ctx, dir, shortID)
	}
	restored, err := resultRestored(ctx, dir, tip)
	if err != nil {
		return err
	}
	if restored {
		return ErrResultRestored
	}
	return ErrResultKept
}

// resultRestored reports whether a restore-before has undone a kept result. Each restore records
// the version it returned to in a Factory-Restored trailer, which names the commit before the Keep.
func resultRestored(ctx context.Context, dir, tip string) (bool, error) {
	keep, err := keptMergeOf(ctx, dir, tip)
	if err != nil {
		return false, err
	}
	before, err := commitParentOf(ctx, dir, keep)
	if err != nil {
		return false, err
	}
	records, err := trailerRecords(ctx, dir, "Factory-Restored", []string{"--first-parent", keep + "..HEAD"}, "Factory-Restored")
	if err != nil {
		return false, historyFailure(err)
	}
	for _, record := range records {
		if record.hasTrailer("Factory-Restored", before) {
			return true, nil
		}
	}
	return false, nil
}

// commitParentOf returns the first parent of a commit.
func commitParentOf(ctx context.Context, dir, commit string) (string, error) {
	parents, err := commitParents(ctx, dir, commit)
	if err != nil || len(parents) == 0 {
		return "", ErrUnsupportedLayout
	}
	return parents[0], nil
}

// changedSince lists the given pages that differ between a commit and the notebook's current version.
func changedSince(ctx context.Context, dir, keep string, paths []string) ([]string, error) {
	args := append([]string{"diff", "--name-only", "-z", "--no-renames", keep, "HEAD", "--"}, paths...)
	out, err := gitRaw(ctx, dir, args...)
	if err != nil {
		return nil, historyFailure(err)
	}
	names := nulSplit(out)
	slices.Sort(names)
	return names, nil
}
