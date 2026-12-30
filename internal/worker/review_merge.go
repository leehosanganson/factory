package restworker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// reviewDraft names the commit with the edits a run left before a merge started. Its parent is the ticket's commit.
const reviewDraft = "refs/factory/review-draft"

// Git can forget a merge before the Worker publishes it. Keep its project commit outside the checkout.
func reviewIncoming(dir string) string {
	return filepath.Join(filepath.Dir(dir), "review-incoming")
}

func pendingReview(dir string) (string, error) {
	data, err := os.ReadFile(reviewIncoming(dir))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if (len(data) != 40 && len(data) != 64) || strings.Trim(string(data), "0123456789abcdef") != "" {
		return "", errors.New("invalid pending review")
	}
	return string(data), nil
}

// ReviewPublished ends a merge only after the provider confirms publication.
func ReviewPublished(dir string) error {
	err := os.Remove(reviewIncoming(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// abortReviewMerge puts back the checkout as it was before the merge. It can run again after a stop at any step.
func abortReviewMerge(ctx context.Context, dir, guard, name, email string) error {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	draft, err := reviewDraftCommit(ctx, dir)
	if err != nil {
		return err
	}
	incoming, err := pendingReview(dir)
	if err != nil {
		return err
	}
	if err := SetReviewFilesAside(ctx, dir, incoming, name, email); err != nil {
		return err
	}
	if err := git("reset", "--hard", cmp.Or(draft, "HEAD")).Run(); err != nil {
		return err
	}
	if err := keepReviewOutput(ctx, dir); err != nil {
		return err
	}
	if draft != "" {
		if err := git("reset", "--soft", draft+"^").Run(); err != nil {
			return err
		}
	}
	if err := forgetDraft(ctx, dir, draft); err != nil {
		return err
	}
	return os.Remove(guard)
}

// SetReviewFilesAside keeps a copy of every changed file and stages it. Git can then replace the files of a step that
// was stopped halfway, including new ones, without losing an edit that somebody made since.
func SetReviewFilesAside(ctx context.Context, dir, incoming, name, email string) error {
	// The interrupted checkout can expose more files when it resumes. Keep its record until then.
	if err := moveExposedFiles(ctx, dir, "", ""); err != nil {
		return err
	}
	for _, commit := range []string{"HEAD", incoming} {
		if err := moveIgnoredFiles(ctx, dir, commit); err != nil {
			return err
		}
	}
	copyID, err := saveReviewFiles(ctx, dir, name, email, "")
	if err != nil || copyID == "" {
		return err
	}
	return RemoteChangesGit(ctx, dir, nil, "update-ref", "--no-deref", "refs/factory/review-copies/"+copyID, copyID).Run()
}

// RememberReviewFiles records the old ignore decisions before Git can replace .gitignore.
// Keep the list across a stopped checkout, and collapse ignored trees such as node_modules.
func RememberReviewFiles(ctx context.Context, dir string) error {
	return rememberReviewFiles(ctx, dir, false)
}

func rememberReviewFiles(ctx context.Context, dir string, exact bool) error {
	args := []string{"ls-files", "--others", "--ignored", "--exclude-standard", "-z"}
	if !exact {
		args = append(args, "--directory")
	}
	ignored, err := RemoteChangesGit(ctx, dir, nil, args...).Output()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(filepath.Dir(dir), "review-ignored"), ignored, 0600)
}

// KeepExposedReviewFiles moves newly visible files once, before checks or agent edits.
func KeepExposedReviewFiles(ctx context.Context, dir string) error {
	return keepExposedFiles(ctx, dir, "", "")
}

func keepExposedFiles(ctx context.Context, dir, ticket, base string) error {
	if err := moveExposedFiles(ctx, dir, ticket, base); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(filepath.Dir(dir), "review-ignored"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func moveExposedFiles(ctx context.Context, dir, ticket, base string) error {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "review-ignored"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(data) == 0 {
		return err
	}
	ignored := map[string]bool{}
	for _, file := range pathList(data) {
		ignored[file] = true
	}
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	var visible []byte
	var addedToHead map[string]bool
	if base == "" {
		visible, err = git("ls-files", "--others", "--exclude-standard", "-z").Output()
	} else {
		// After a .gitignore conflict, only additions absent from both parents can be old output.
		added := func(parent string) ([]byte, error) {
			return git("diff", "--cached", "--no-renames", "--diff-filter=A", "--name-only", "-z", parent, "--").Output()
		}
		fromHead, readErr := added(ticket)
		if readErr != nil {
			return readErr
		}
		addedToHead = map[string]bool{}
		for _, file := range pathList(fromHead) {
			addedToHead[file] = true
		}
		visible, err = added(base)
	}
	if err != nil {
		return err
	}
	var exposed []string
	for _, file := range pathList(visible) {
		if addedToHead != nil && !addedToHead[file] {
			continue
		}
		wasIgnored := ignored[file]
		for folder := path.Dir(file); folder != "." && !wasIgnored; folder = path.Dir(folder) {
			wasIgnored = ignored[folder+"/"]
		}
		if wasIgnored {
			exposed = append(exposed, file)
		}
	}
	if err := moveBesideCheckout(ctx, dir, exposed); err != nil {
		return err
	}
	if base != "" && len(exposed) > 0 {
		if err := git("add", "--all").Run(); err != nil {
			return err
		}
	}
	return nil
}

// moveIgnoredFiles moves ignored files beside the checkout when the commit has a file in their place. Git would
// replace them without a word.
func moveIgnoredFiles(ctx context.Context, dir, commit string) error {
	tracked, err := RemoteChangesGit(ctx, dir, nil, "ls-tree", "-r", "--name-only", "-z", commit).Output()
	if err != nil {
		return err
	}
	ignored, err := RemoteChangesGit(ctx, dir, nil, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z").Output()
	if err != nil {
		return err
	}
	files, folders := map[string]bool{}, map[string]bool{}
	for _, file := range pathList(tracked) {
		files[file] = true
		for folder := path.Dir(file); folder != "." && !folders[folder]; folder = path.Dir(folder) {
			folders[folder] = true
		}
	}
	var candidates []string
	for _, name := range pathList(ignored) {
		// Only expand ignored directories where the incoming commit tracks a child.
		folder, collapsed := strings.CutSuffix(name, "/")
		if !collapsed || !folders[folder] {
			candidates = append(candidates, name)
			continue
		}
		children, err := RemoteChangesGit(ctx, dir, nil, "ls-files", "--others", "--ignored", "--exclude-standard", "-z", "--", ":(literal)"+folder).Output()
		if err != nil {
			return err
		}
		candidates = append(candidates, pathList(children)...)
	}
	var blocking []string
	for _, file := range candidates {
		file = strings.TrimSuffix(file, "/")
		blocks := files[file] || folders[file]
		for folder := path.Dir(file); folder != "." && !blocks; folder = path.Dir(folder) {
			blocks = files[folder]
		}
		if blocks {
			blocking = append(blocking, file)
		}
	}
	return moveBesideCheckout(ctx, dir, blocking)
}

// forgetDraft takes the draft out of the reflogs. The cleanup of a finished ticket counts every commit there as work
// that was never sent, and the draft is only a step of the merge.
func forgetDraft(ctx context.Context, dir, draft string) error {
	if draft == "" {
		return nil
	}
	branch, err := RemoteChangesOutput(RemoteChangesGit(ctx, dir, nil, "rev-parse", "--symbolic-full-name", "HEAD"))
	if err != nil {
		return err
	}
	for _, ref := range slices.Compact([]string{"HEAD", branch}) {
		log, err := RemoteChangesOutput(RemoteChangesGit(ctx, dir, nil, "reflog", "show", "--format=%H", ref, "--"))
		if err != nil {
			return err
		}
		// The newest entry comes first. Deleting the oldest one first keeps the other numbers right.
		for i, commit := range slices.Backward(strings.Fields(log)) {
			if commit != draft {
				continue
			}
			if err := RemoteChangesGit(ctx, dir, nil, "reflog", "delete", "--rewrite", fmt.Sprintf("%s@{%d}", ref, i)).Run(); err != nil {
				return err
			}
		}
	}
	return nil
}

// removeAbandonedLocks clears what a killed Git left behind. Only one run at a time uses a ticket's checkout, so no
// other Git holds these locks. Git allows no ref whose name ends in .lock.
func removeAbandonedLocks(gitDir string) error {
	return filepath.WalkDir(gitDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == filepath.Join(gitDir, "objects") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".lock") {
			return os.Remove(path)
		}
		return nil
	})
}

func reviewDraftCommit(ctx context.Context, dir string) (string, error) {
	return RemoteChangesOutput(RemoteChangesGit(ctx, dir, nil, "for-each-ref", "--format=%(objectname)", reviewDraft))
}

// saveReviewFiles stages every file and returns a commit of them outside the ticket's history. It returns nothing when
// there is no change to save.
func saveReviewFiles(ctx context.Context, dir, name, email, pending string) (string, error) {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	if err := git("add", "--all").Run(); err != nil {
		return "", err
	}
	if err := refuseStagedRepositories(ctx, dir); err != nil {
		return "", err
	}
	tree, err := RemoteChangesOutput(git("write-tree"))
	if err != nil {
		return "", err
	}
	args := []string{"-c", "user.name=" + name, "-c", "user.email=" + email, "commit-tree", tree, "-p", "HEAD"}
	if pending != "" {
		args = append(args, "-p", pending)
	} else if head, err := RemoteChangesOutput(git("rev-parse", "--verify", "HEAD^{tree}")); err != nil || head == tree {
		return "", err
	}
	return RemoteChangesOutput(git(append(args, "-m", "Keep unfinished review changes")...))
}

// SettleReviewMerge runs before advancing a retained ticket checkout. An unfinished merge is saved aside and taken back,
// so the next one starts from the ticket's commit and the edits that were there before it. Without a merge, the files stay.
func SettleReviewMerge(ctx context.Context, dir, name, email string) error {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	gitDir, err := RemoteChangesOutput(git("rev-parse", "--absolute-git-dir"))
	if err != nil {
		return err
	}
	if err := removeAbandonedLocks(gitDir); err != nil {
		return err
	}
	// A guarded merge never reached the agent. Finish any interrupted abort.
	guard := filepath.Join(gitDir, "factory-merge-starting")
	if _, err := os.Stat(guard); err == nil {
		return abortReviewMerge(ctx, dir, guard, name, email)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	pending := ""
	if _, err := os.Stat(filepath.Join(gitDir, "MERGE_HEAD")); err == nil {
		if pending, err = RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD")); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// The reset forgets the merge before the cleanup is done, so this marker stays until the end.
	settling := filepath.Join(gitDir, "factory-merge-settling")
	if _, err := os.Stat(settling); errors.Is(err, os.ErrNotExist) {
		if pending == "" {
			return nil
		}
	} else if err != nil {
		return err
	} else if pending == "" {
		if err := keepReviewOutput(ctx, dir); err != nil {
			return err
		}
	}
	if err := KeepExposedReviewFiles(ctx, dir); err != nil {
		return err
	}
	// Keep even partial resolutions out of the history we may push.
	// Cleanup checks for unsent commits, so a tree alone is not enough.
	copyID, err := saveReviewFiles(ctx, dir, name, email, pending)
	if err != nil {
		return err
	}
	if copyID != "" {
		if err := git("update-ref", "--no-deref", "refs/factory/review-copies/"+copyID, copyID).Run(); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(settling, 0700); err != nil {
		return err
	}
	if err := git("reset", "--merge").Run(); err != nil {
		return err
	}
	if err := keepReviewOutput(ctx, dir); err != nil {
		return err
	}
	status, err := git("status", "--porcelain", "--untracked-files=all").Output()
	if err != nil || len(status) != 0 {
		return errors.New("local changes")
	}
	draft, err := reviewDraftCommit(ctx, dir)
	if err != nil {
		return err
	}
	if draft != "" {
		parent, err := RemoteChangesOutput(git("rev-parse", "--verify", draft+"^"))
		if err != nil {
			return err
		}
		head, err := RemoteChangesOutput(git("rev-parse", "--verify", "HEAD"))
		if err != nil {
			return err
		}
		if parent == head {
			if err := git("read-tree", "-m", "-u", "HEAD", draft).Run(); err != nil {
				return err
			}
		}
	}
	return os.Remove(settling)
}

// keepReviewOutput moves untracked files beside the checkout. Restoring the ticket's ignore rules can expose output that
// git add skipped.
func keepReviewOutput(ctx context.Context, dir string) error {
	files, err := RemoteChangesGit(ctx, dir, nil, "ls-files", "--others", "--exclude-standard", "--directory", "--no-empty-directory", "-z").Output()
	if err != nil {
		return err
	}
	return moveBesideCheckout(ctx, dir, pathList(files))
}

// pathList reads Git's -z output. Without output there is no path.
func pathList(output []byte) []string {
	return strings.FieldsFunc(string(output), func(r rune) bool { return r == 0 })
}

func moveBesideCheckout(ctx context.Context, dir string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	ticket := filepath.Dir(dir)
	kept, err := os.MkdirTemp(ticket, "review-output-")
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(ticket)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !filepath.IsLocal(file) {
			return errors.New("invalid untracked path")
		}
		dest := filepath.Join(filepath.Base(kept), file)
		if err := root.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if err := root.Rename(filepath.Join(filepath.Base(dir), file), dest); err != nil {
			return err
		}
	}
	return nil
}

// Recreate the merge from its original inputs. A check can clear every conflict in the index with git add.
func reviewConflicts(ctx context.Context, dir, draft, base string) ([]string, error) {
	out, err := RemoteChangesGit(ctx, dir, nil, "merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", cmp.Or(draft, "HEAD"), base).Output()
	if err == nil {
		return nil, nil
	}
	var exit *exec.ExitError
	fields := pathList(out)
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(fields) < 2 {
		return nil, err
	}
	return fields[1:], nil // The first field is the merged tree ID.
}

// BeginReviewMerge keeps MERGE_HEAD while the agent and checks run.
func BeginReviewMerge(ctx context.Context, dir, source, base, name, email string) (bool, string, error) {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	shallow, err := RemoteChangesOutput(git("rev-parse", "--is-shallow-repository"))
	if err != nil {
		return false, "", err
	}
	args := []string{"-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance"}
	if shallow == "true" {
		args = append(args, "--unshallow")
	}
	if err := git(append(args, "--", source, "HEAD", base)...).Run(); err != nil {
		return false, "", err
	}
	gitDir, err := RemoteChangesOutput(git("rev-parse", "--absolute-git-dir"))
	if err != nil {
		return false, "", err
	}
	guard := filepath.Join(gitDir, "factory-merge-starting")
	incoming, err := pendingReview(dir)
	if err != nil {
		return false, "", err
	}
	if git("merge-base", "--is-ancestor", base, "HEAD").Run() == nil {
		if incoming != "" && incoming != base {
			return false, "", errors.New("pending project commit changed")
		}
		return incoming != "", "", nil
	}
	head, err := RemoteChangesOutput(git("rev-parse", "--verify", "HEAD"))
	if err != nil {
		return false, "", err
	}
	if err := moveIgnoredFiles(ctx, dir, base); err != nil {
		return false, "", err
	}
	// Edits of a run that was not delivered take part in the merge, but their own commit stays out of the ticket's history.
	draft, err := saveReviewFiles(ctx, dir, name, email, "")
	if err != nil {
		return false, "", err
	}
	if draft != "" {
		err = git("update-ref", "--no-deref", reviewDraft, draft).Run()
	} else {
		err = git("update-ref", "--no-deref", "-d", reviewDraft).Run()
	}
	if err != nil {
		return false, "", err
	}
	files, err := reviewConflicts(ctx, dir, draft, base)
	if err != nil {
		return false, "", err
	}
	ignoreConflict := slices.ContainsFunc(files, func(file string) bool { return path.Base(file) == ".gitignore" })
	if err := rememberReviewFiles(ctx, dir, ignoreConflict); err != nil {
		return false, "", err
	}
	record := reviewIncoming(dir)
	if err := os.WriteFile(record+".tmp", []byte(base), 0600); err != nil {
		return false, "", err
	}
	if err := os.Rename(record+".tmp", record); err != nil {
		return false, "", err
	}
	if err := os.Mkdir(guard, 0700); err != nil {
		return false, "", err
	}
	if draft != "" {
		if err := git("reset", "--soft", draft).Run(); err != nil {
			return false, "", errors.Join(err, abortReviewMerge(ctx, dir, guard, name, email))
		}
	}
	mergeErr := git("-c", "user.name="+name, "-c", "user.email="+email, "merge", "--no-ff", "--no-commit", "--no-overwrite-ignore", "--", base).Run()
	// Git exits 1 for conflicts. Confirm that exit against the merge inputs below.
	var exit *exec.ExitError
	if mergeErr != nil && (!errors.As(mergeErr, &exit) || exit.ExitCode() != 1) {
		return false, "", errors.Join(mergeErr, abortReviewMerge(ctx, dir, guard, name, email))
	}
	pending, err := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if err != nil || pending != base {
		return false, "", errors.Join(errors.New("could not start merge"), abortReviewMerge(ctx, dir, guard, name, email))
	}
	if mergeErr != nil && len(files) == 0 {
		return false, "", errors.Join(mergeErr, abortReviewMerge(ctx, dir, guard, name, email))
	}
	if draft != "" {
		if err := git("update-ref", "HEAD", head).Run(); err != nil {
			return false, "", errors.Join(err, abortReviewMerge(ctx, dir, guard, name, email))
		}
		if err := forgetDraft(ctx, dir, draft); err != nil {
			return false, "", errors.Join(err, abortReviewMerge(ctx, dir, guard, name, email))
		}
	}
	if !ignoreConflict {
		if err := KeepExposedReviewFiles(ctx, dir); err != nil {
			return false, "", err
		}
	}
	if err := os.Remove(guard); err != nil {
		return false, "", err
	}
	if len(files) == 0 {
		return true, "", nil
	}
	// Only text conflicts with both edits visible can be handed to the agent.
	for _, file := range files {
		if git("grep", "-I", "-q", "^<<<<<<< ", "--", ":(literal)"+file).Run() != nil {
			return true, file, errors.New("manual conflict resolution needed")
		}
	}
	return true, files[0], nil
}

// FinishReviewMerge validates the checked tree against the original inputs, even after a local commit.
func FinishReviewMerge(ctx context.Context, dir, ticket, base, name, email, message string) (string, error) {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	pending, err := pendingReview(dir)
	if err != nil || pending != base || strings.TrimSpace(name) == "" || strings.TrimSpace(email) == "" {
		return "", errors.New("invalid review merge")
	}
	draft, err := reviewDraftCommit(ctx, dir)
	if err != nil {
		return "", err
	}
	files, err := reviewConflicts(ctx, dir, cmp.Or(draft, ticket), base)
	if err != nil {
		return "", err
	}
	if err := git("add", "--all").Run(); err != nil {
		return "", err
	}
	if len(files) > 0 {
		args := []string{"grep", "--cached", "-I", "-l", "-E", "^(<{7}|>{7}) .+", "--"}
		for _, file := range files {
			args = append(args, ":(literal)"+file)
		}
		markers := git(args...)
		if err := markers.Run(); err == nil || markers.ProcessState == nil || markers.ProcessState.ExitCode() != 1 {
			return "", errors.New("unresolved conflict")
		}
	}
	// A reset can discard the merged files entirely. Do not claim that tree includes the project.
	mergeHead, _ := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if mergeHead != base && git("merge-base", "--is-ancestor", base, "HEAD").Run() != nil {
		return "", errors.New("merge discarded")
	}
	if err := keepExposedFiles(ctx, dir, ticket, base); err != nil {
		return "", err
	}
	if err := refuseStagedRepositories(ctx, dir); err != nil {
		return "", err
	}
	// Never publish a check's intermediate commit or infer either parent from its Git state.
	tree, err := RemoteChangesOutput(git("write-tree"))
	if err != nil {
		return "", err
	}
	tip, err := RemoteChangesOutput(git("-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", tree, "-p", ticket, "-p", base, "-m", message))
	if err != nil {
		return "", err
	}
	if err := git("reset", "--mixed", tip).Run(); err != nil {
		return "", err
	}
	if err := git("update-ref", "--no-deref", "-d", reviewDraft).Run(); err != nil {
		return "", err
	}
	return tip, nil
}
