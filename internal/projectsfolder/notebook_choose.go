package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The hand choices for a result whose combine failed or reached its limit. Each one settles the
// result for good: it is kept, or marked handled, so Keep, Discard and Combine refuse it.
const (
	// ChooseMine keeps the person's current pages and drops the result.
	ChooseMine = "mine"
	// ChooseFactory applies the result's version of each clashing page.
	ChooseFactory = "factory"
	// ChooseBoth writes the person's text, a divider and the result's text for each clashing page. A
	// clashing picture stays as the person has it, and the result's picture is added under a new name.
	ChooseBoth = "both"
)

// keptBothPrefix is the commit subject prefix for a result kept as both versions.
const keptBothPrefix = "Kept both versions"

// handledTrailer marks a result the person settled with ChooseMine. Its commit is empty, so it
// changes no page and never shows in a page's History.
const handledTrailer = "Factory-Handled: "

// bothDivider separates the person's text from Factory's text on a page kept as both.
const bothDivider = "\n---\n\nFactory's version:\n\n"

// ValidChoice reports whether a name is one of the hand choices.
func ValidChoice(choice string) bool {
	return choice == ChooseMine || choice == ChooseFactory || choice == ChooseBoth
}

// ChooseResult settles a result by hand, under the notebook's lock. ChooseMine marks the result
// handled and changes no page. ChooseFactory and ChooseBoth merge the result as a Keep does, with
// the same trailers, so History and restore-before work on them. Both are refused with
// ErrNoClash when Keep would apply cleanly, and a result already kept, restored, released or
// handled is refused as Keep refuses it.
func (f *Folder) ChooseResult(ctx context.Context, name, shortID, choice, request, supersedes string, credits ...string) error {
	if !ValidChoice(choice) {
		return ErrBadInput
	}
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
	if choice == ChooseMine {
		return markHandled(ctx, dir, shortID)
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
	if _, _, err := splitByProblems(ctx, dir, changes, base, tip, head, false); err != nil {
		return err
	}
	clash, err := clashingPages(ctx, dir, base, head, changes)
	if err != nil {
		return err
	}
	if len(clash) == 0 {
		return ErrNoClash
	}
	var both []string
	if choice == ChooseBoth {
		both = clash
	}
	if err := f.checkRoomAfterKeep(ctx, dir, changes, head, tip, both); err != nil {
		return err
	}
	if err := refuseOverwrites(ctx, dir, tip); err != nil {
		return err
	}
	if choice == ChooseBoth {
		if err := refuseBothTooLong(ctx, dir, head, tip, changes, clash); err != nil {
			return err
		}
	}
	return mergeChoice(ctx, dir, choice, request, replaced, tip, head, changes, clash, credits)
}

// refuseBothTooLong refuses Keep both before anything is written, when a clashing page with both
// versions would be over MaxPageBytes, the largest page Factory saves.
func refuseBothTooLong(ctx context.Context, dir, head, tip string, changes []resultChange, clash []string) error {
	for _, change := range changes {
		if change.Status == "D" || !slices.Contains(clash, change.Path) || ValidPicturePath(change.Path) {
			continue
		}
		theirs, err := pageSideContent(ctx, dir, tip, change.Path)
		if err != nil {
			return err
		}
		mine, hasMine, err := pageAt(ctx, dir, head, change.Path)
		if err != nil {
			return err
		}
		if len(bothContent(mine, hasMine, theirs)) > MaxPageBytes {
			return &BothTooLongError{Page: strings.TrimPrefix(change.Path, "pages/")}
		}
	}
	return nil
}

// markHandled records that the person kept their own pages. It is an empty commit by You, so
// the notebook's pages stay as they are, and a later Keep, Discard or Combine is refused.
func markHandled(ctx context.Context, dir, shortID string) error {
	message := "You kept your own pages, not Factory's changes\n\n" +
		strings.Join([]string{"Factory-Actor: " + string(ActorYou), "Factory-Kind: choose", handledTrailer + shortID}, "\n")
	args := append(actorIdentity(ActorYou), "commit", "--quiet", "--allow-empty", "-m", message)
	if _, err := git(ctx, dir, args...); err != nil {
		if errors.Is(err, ErrUnsafeGitConfig) {
			return err
		}
		return ErrUnsupportedLayout
	}
	return nil
}

// mergeChoice merges a result into the notebook as a Keep does, then sets each clashing page to
// the chosen text. The merge keeps the notebook's history as the first parent, so the result is
// kept and restore-before can undo it. Any failure before the commit aborts the merge, so no
// half-finished merge is left behind.
func mergeChoice(ctx context.Context, dir, choice, request string, replaced []string, tip, head string, changes []resultChange, clash []string, credits []string) error {
	if err := runStep(ctx, dir, "merge", nil, "--quiet", "--no-ff", "--no-commit", "-s", "ours", tip); err != nil {
		return ErrUnsupportedLayout
	}
	if err := applyChoice(ctx, dir, choice, changes, clash, head, tip); err != nil {
		abortMerge(ctx, dir)
		return err
	}
	subject := keepSubject(request)
	if choice == ChooseBoth {
		subject = resultSubject(keptBothPrefix, request)
	}
	message := subject + "\n\nFactory-Actor: factory\nFactory-Kind: keep\nFactory-Choice: " + choice
	for _, line := range contributorTrailers(credits) {
		message += "\n" + line
	}
	for _, id := range replaced {
		message += "\nFactory-Supersedes: " + id
	}
	if _, err := git(ctx, dir, append(gitIdentity(), "commit", "--quiet", "-m", message)...); err != nil {
		abortMerge(ctx, dir)
		return ErrUnsupportedLayout
	}
	return nil
}

// abortMerge ends a merge that was started but not committed, and puts the tree back to the
// notebook's current version.
func abortMerge(ctx context.Context, dir string) {
	_, _ = git(ctx, dir, "merge", "--abort")
}

// applyChoice writes each changed page for the choice, and stages it. A page the result deletes
// is removed for ChooseFactory. For ChooseBoth a clashing page keeps the person's text, then a
// divider and the result's text; a clashing page the result deletes keeps the person's text.
// Pages that do not clash take the result's version, which is the change the result made.
func applyChoice(ctx context.Context, dir, choice string, changes []resultChange, clash []string, head, tip string) error {
	for _, change := range changes {
		clashed := slices.Contains(clash, change.Path)
		written := change.Path
		switch {
		case change.Status == "D" && choice == ChooseBoth && clashed:
			continue
		case change.Status == "D":
			if err := os.Remove(filepath.Join(dir, change.Path)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return ErrUnsupportedLayout
			}
		default:
			content, err := pageSideContent(ctx, dir, tip, change.Path)
			if err != nil {
				return err
			}
			if choice == ChooseBoth && clashed {
				mine, hasMine, err := pageAt(ctx, dir, head, change.Path)
				if err != nil {
					return err
				}
				if !ValidPicturePath(change.Path) {
					content = bothContent(mine, hasMine, content)
				} else if hasMine {
					if written, err = pathBeside(dir, change.Path, content); err != nil {
						return err
					}
				}
			}
			if err := writePageAtomic(dir, written, content); err != nil {
				return ErrUnsupportedLayout
			}
		}
		if _, err := git(ctx, dir, "add", "--all", "--", written); err != nil {
			return ErrUnsupportedLayout
		}
	}
	return nil
}

// pathBeside is where the result's picture goes when the person keeps both: the next free numbered name, or
// the picture that already holds the same bytes.
func pathBeside(dir, picturePath, content string) (string, error) {
	pagesDir, err := openPagesDir(dir)
	if err != nil {
		return "", ErrUnsupportedLayout
	}
	defer pagesDir.Close()
	name, same, pictures, err := newPictureName(pagesDir, path.Base(picturePath), []byte(content))
	if err != nil {
		return "", err
	}
	if !same && pictures >= MaxNotebookPictures {
		return "", ErrPicturesFull
	}
	return notebookPagesDir + "/" + name, nil
}

// pageAt returns a page's content at a commit, and whether the page exists there.
func pageAt(ctx context.Context, dir, rev, pagePath string) (string, bool, error) {
	mode, err := pageFileMode(ctx, dir, rev, pagePath)
	if err != nil {
		return "", false, err
	}
	if mode == "" {
		return "", false, nil
	}
	content, err := pageSideContent(ctx, dir, rev, pagePath)
	if err != nil {
		return "", false, err
	}
	return content, true, nil
}

// bothContent joins the person's text and Factory's text for a page kept as both. A side the page
// does not have is left out, so only the other side's text remains.
func bothContent(mine string, hasMine bool, theirs string) string {
	if !hasMine {
		return theirs
	}
	return strings.TrimRight(mine, "\n") + "\n" + bothDivider + theirs
}

// refuseIfHandled refuses a result the person settled with ChooseMine, as done. The newest
// commit that names the result as handled decides.
func refuseIfHandled(ctx context.Context, dir, shortID string) error {
	records, err := trailerRecords(ctx, dir, shortID, []string{"--first-parent", "HEAD"}, "Factory-Handled")
	if err != nil {
		return historyFailure(err)
	}
	for _, record := range records {
		if record.hasTrailer("Factory-Handled", shortID) {
			return ErrResultHandled
		}
	}
	return nil
}
