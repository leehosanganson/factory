package restworker

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Git's index, HEAD and MERGE_HEAD can all change during a run.
type ReviewMerge struct {
	Ticket, Project, Tree string
	Conflicts             []string
	Sizes                 []int
	Decisions             []string `json:",omitempty"`
}

func reviewIncoming(dir string) string {
	return filepath.Join(filepath.Dir(dir), "review-incoming")
}

func pendingReview(dir string) (*ReviewMerge, error) {
	data, err := os.ReadFile(reviewIncoming(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m ReviewMerge
	if json.Unmarshal(data, &m) != nil || len(m.Conflicts) != len(m.Sizes) || slices.ContainsFunc(m.Sizes, func(n int) bool { return n < 1 || n > 1024 }) {
		return nil, errors.New("invalid pending review")
	}
	for _, id := range []string{m.Ticket, m.Project, m.Tree} {
		if (len(id) != 40 && len(id) != 64) || strings.Trim(id, "0123456789abcdef") != "" {
			return nil, errors.New("invalid review revision")
		}
	}
	return &m, nil
}

// ReviewPublished ends a merge only after the provider confirms publication.
func ReviewPublished(dir string) error {
	err := os.Remove(reviewIncoming(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// SetReviewFilesAside keeps a copy of every changed file and stages it. Git can then replace the files of a step that
// was stopped halfway, including new ones, without losing an edit that somebody made since.
func SetReviewFilesAside(ctx context.Context, dir, incoming, name, email string) error {
	// The interrupted checkout can expose more files when it resumes. Keep its record until then.
	if err := moveExposedFiles(ctx, dir, nil); err != nil {
		return err
	}
	for _, commit := range []string{"HEAD", incoming} {
		if err := moveIgnoredFiles(ctx, dir, commit); err != nil {
			return err
		}
	}
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	if err := git("add", "--all").Run(); err != nil {
		return err
	}
	if err := refuseStagedRepositories(ctx, dir); err != nil {
		return err
	}
	tree, err := RemoteChangesOutput(git("write-tree"))
	if err != nil {
		return err
	}
	copyID, err := RemoteChangesOutput(git("-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", tree, "-p", "HEAD", "-m", "Keep unfinished review changes"))
	if err != nil {
		return err
	}
	return git("update-ref", "--no-deref", "refs/factory/review-copies/"+copyID, copyID).Run()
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
	return keepExposedFiles(ctx, dir, nil)
}

func keepExposedFiles(ctx context.Context, dir string, env []string) error {
	if err := moveExposedFiles(ctx, dir, env); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(filepath.Dir(dir), "review-ignored"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func moveExposedFiles(ctx context.Context, dir string, env []string) error {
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
	visible, err := RemoteChangesGit(ctx, dir, env, "ls-files", "--others", "--exclude-standard", "-z").Output()
	if err != nil {
		return err
	}
	var exposed []string
	for _, file := range pathList(visible) {
		wasIgnored := ignored[file]
		for folder := path.Dir(file); folder != "." && !wasIgnored; folder = path.Dir(folder) {
			wasIgnored = ignored[folder+"/"]
		}
		if wasIgnored {
			exposed = append(exposed, file)
		}
	}
	return moveBesideCheckout(ctx, dir, exposed)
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

// SettleReviewMerge starts over only for a Worker merge. An agent's own merge belongs to its next turn.
func SettleReviewMerge(ctx context.Context, dir, ticket, base, name, email string) error {
	gitDir, err := RemoteChangesOutput(RemoteChangesGit(ctx, dir, nil, "rev-parse", "--absolute-git-dir"))
	if err != nil {
		return err
	}
	if err := removeAbandonedLocks(gitDir); err != nil {
		return err
	}
	m, err := pendingReview(dir)
	if err != nil || m == nil {
		return err
	}
	guard := filepath.Join(gitDir, "factory-merge-starting")
	// A guarded merge stopped before Git's result was confirmed. Start it over.
	replay := false
	if _, err := os.Stat(guard); errors.Is(err, os.ErrNotExist) {
		replay = m.Ticket == ticket && m.Project == base
		// A commit or reset ended Git's merge, not the Worker's. Keep the edits and validate them at finish.
		if _, err := os.Stat(filepath.Join(gitDir, "MERGE_HEAD")); replay && errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Mkdir(guard, 0700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return restartReviewMerge(ctx, dir, guard, m, name, email, replay)
}

func restartReviewMerge(ctx context.Context, dir, guard string, m *ReviewMerge, name, email string, same bool) error {
	// A stop after reset can expose output that git add skipped before reset.
	if _, err := os.Stat(filepath.Join(filepath.Dir(guard), "MERGE_HEAD")); errors.Is(err, os.ErrNotExist) {
		if err := keepReviewOutput(ctx, dir); err != nil {
			return err
		}
	}
	if err := SetReviewFilesAside(ctx, dir, m.Project, name, email); err != nil {
		return err
	}
	if err := RemoteChangesGit(ctx, dir, nil, "reset", "--merge", m.Ticket).Run(); err != nil {
		return err
	}
	if err := keepReviewOutput(ctx, dir); err != nil {
		return err
	}
	if CleanProjectCommit(ctx, dir, m.Ticket) == "" {
		return errors.New("local changes")
	}
	if same {
		// Replay the recorded result, not a new merge of the current checkout.
		if err := m.prepareFiles(ctx, dir); err != nil {
			return err
		}
		if err := RemoteChangesGit(ctx, dir, nil, "read-tree", "--reset", "-u", m.Tree).Run(); err != nil {
			return err
		}
		if !m.ignoreConflict() {
			if err := KeepExposedReviewFiles(ctx, dir); err != nil {
				return err
			}
		}
	} else if err := ReviewPublished(dir); err != nil {
		return err
	}
	return os.Remove(guard)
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

// BeginReviewMerge only starts on the exact published commit. A held commit, a draft or an agent's
// unfinished merge is ordinary work, not an input to a project update.
func BeginReviewMerge(ctx context.Context, dir, source, ticket, base, name, email string) (*ReviewMerge, error) {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	m, err := pendingReview(dir)
	if err != nil {
		return nil, err
	}
	if m != nil {
		if m.Ticket != ticket || m.Project != base {
			return nil, errors.New("pending review changed")
		}
		return m, nil
	}
	gitDir, err := RemoteChangesOutput(git("rev-parse", "--absolute-git-dir"))
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(gitDir, "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	head, err := RemoteChangesOutput(git("rev-parse", "--verify", "HEAD"))
	if err != nil || head != ticket {
		return nil, err
	}
	status, err := git("status", "--porcelain", "--untracked-files=all").CombinedOutput()
	if err != nil || len(status) != 0 {
		return nil, err
	}

	shallow, err := RemoteChangesOutput(git("rev-parse", "--is-shallow-repository"))
	if err != nil {
		return nil, err
	}
	args := []string{"-c", "protocol.allow=never", "-c", "protocol.file.allow=always", "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance"}
	if shallow == "true" {
		args = append(args, "--unshallow")
	}
	if err := git(append(args, "--", source, "HEAD", base)...).Run(); err != nil {
		return nil, err
	}
	var exit *exec.ExitError
	if err := git("merge-base", "--is-ancestor", base, ticket).Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return nil, err
	}
	out, err := git("merge-tree", "--write-tree", "--no-messages", "--name-only", "-z", ticket, base).Output()
	fields := pathList(out)
	if len(fields) == 0 || err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1 || len(fields) < 2) {
		return nil, errors.New("cannot read automatic merge")
	}
	m = &ReviewMerge{Ticket: ticket, Project: base, Tree: fields[0], Conflicts: fields[1:]}
	for _, file := range m.Conflicts {
		attr, err := git("check-attr", "-z", "conflict-marker-size", "--", file).Output()
		values := pathList(attr)
		if err != nil || len(values) != 3 || !utf8.ValidString(file) {
			return nil, errors.New("cannot read conflict marker size")
		}
		size, err := strconv.Atoi(values[2])
		if err != nil || size <= 0 {
			size = 7
		}
		if size > 1024 {
			return nil, errors.New("unsupported conflict marker size")
		}
		if err := git("grep", "-I", "-q", "^"+strings.Repeat("<", size)+" ", m.Tree, "--", ":(literal)"+file).Run(); err != nil {
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				return nil, err
			}
			sides := []string{"ticket changed", "project changed"}
			for i, parent := range []string{ticket, base} {
				entry, err := git("ls-tree", "-z", parent, "--", ":(literal)"+file).Output()
				if err != nil {
					return nil, err
				}
				if len(entry) == 0 {
					sides[i] = strings.TrimSuffix(sides[i], "changed") + "deleted"
				}
			}
			m.Decisions = append(m.Decisions, strconv.Quote(file)+": "+strings.Join(sides, ", "))
		}
		m.Sizes = append(m.Sizes, size)
	}
	if err := m.prepareFiles(ctx, dir); err != nil {
		return nil, err
	}
	record := reviewIncoming(dir)
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(record+".tmp", data, 0600); err != nil {
		return nil, err
	}
	guard := filepath.Join(gitDir, "factory-merge-starting")
	if err := os.MkdirAll(guard, 0700); err != nil {
		return nil, err
	}
	if err := os.Rename(record+".tmp", record); err != nil {
		return nil, err
	}
	mergeErr := git("-c", "user.name="+name, "-c", "user.email="+email, "merge", "--no-ff", "--no-commit", "--no-overwrite-ignore", "--", base).Run()
	pending, err := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if err != nil || pending != base || mergeErr != nil && (!errors.As(mergeErr, &exit) || exit.ExitCode() != 1 || len(m.Conflicts) == 0) {
		return nil, errors.Join(errors.New("could not start merge"), restartReviewMerge(ctx, dir, guard, m, name, email, false))
	}
	if !m.ignoreConflict() {
		if err := KeepExposedReviewFiles(ctx, dir); err != nil {
			return nil, err
		}
	}
	if err := os.Remove(guard); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *ReviewMerge) prepareFiles(ctx context.Context, dir string) error {
	if err := moveIgnoredFiles(ctx, dir, m.Tree); err != nil {
		return err
	}
	return rememberReviewFiles(ctx, dir, m.ignoreConflict())
}

func (m *ReviewMerge) ignoreConflict() bool {
	return slices.ContainsFunc(m.Conflicts, func(file string) bool { return path.Base(file) == ".gitignore" })
}

func (m *ReviewMerge) Conflict() string {
	if m == nil || len(m.Conflicts) == 0 {
		return ""
	}
	return m.Conflicts[0]
}

// ReviewTree is the validated result, independent of the checkout during checks.
type ReviewTree struct{ ticket, project, tree string }

func (r ReviewTree) Restore(ctx context.Context, dir string) (bool, error) {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	changed := git("diff", "--quiet", r.tree, "--").Run() != nil || git("diff", "--cached", "--quiet", r.tree, "--").Run() != nil
	if err := git("read-tree", "--reset", "-u", r.tree).Run(); err != nil {
		return false, err
	}
	return changed, keepReviewOutput(ctx, dir)
}

var ErrProjectChangeLost = errors.New("a project change was reverted to the ticket version")

func (m *ReviewMerge) Freeze(ctx context.Context, dir string, checksOnly bool) (*ReviewTree, error) {
	result := &ReviewTree{m.Ticket, m.Project, m.Tree}
	var err error
	if checksOnly {
		err = RemoteChangesGit(ctx, dir, nil, "read-tree", "--reset", "-u", m.Tree).Run()
	} else {
		result.tree, err = m.checkedTree(ctx, dir)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (m *ReviewMerge) checkedTree(ctx context.Context, dir string) (string, error) {
	scratch, err := os.MkdirTemp(filepath.Dir(dir), "review-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	env := append(RemoteChangesGit(ctx, dir, nil).Env, "GIT_INDEX_FILE="+index)
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, env, args...) }
	if err := git("read-tree", m.Tree).Run(); err != nil {
		return "", err
	}
	if err := keepExposedFiles(ctx, dir, env); err != nil {
		return "", err
	}
	if err := git("add", "--all").Run(); err != nil {
		return "", err
	}
	raw, err := git("diff", "--cached", "--raw", "--no-renames", "--ignore-submodules=none", "-z", m.Ticket).Output()
	if err != nil {
		return "", err
	}
	if err := RefuseRepositoryEntries(string(raw)); err != nil {
		return "", err
	}
	tree, err := RemoteChangesOutput(git("write-tree"))
	if err != nil {
		return "", err
	}
	// Every non-conflicted difference from the ticket is an incoming project change.
	incoming, err := git("diff", "--no-renames", "--name-only", "-z", m.Ticket, m.Tree, "--").Output()
	if err != nil {
		return "", err
	}
	changed := map[string]bool{}
	// Each raw record has a header and one path because rename detection is off.
	for i, field := range pathList(raw) {
		if i%2 == 1 {
			changed[field] = true
		}
	}
	for i, file := range m.Conflicts {
		changed[file] = true
		size := m.Sizes[i]
		pattern := "^(" + strings.Repeat("<", size) + "|" + strings.Repeat(">", size) + ")([[:space:]]|$)"
		markers := git("grep", "-a", "-q", "-E", pattern, tree, "--", ":(literal)"+file)
		if err := markers.Run(); err == nil || markers.ProcessState == nil || markers.ProcessState.ExitCode() != 1 {
			return "", errors.New("unresolved conflict")
		}
	}
	for _, file := range pathList(incoming) {
		if !changed[file] {
			return "", ErrProjectChangeLost
		}
	}
	// Give checks the resolved index so staging the resolution is not reported as a check edit.
	checkout, err := RemoteChangesOutput(git("rev-parse", "--absolute-git-dir"))
	if err != nil {
		return "", err
	}
	return tree, os.Rename(index, filepath.Join(checkout, "index"))
}

func (r ReviewTree) Commit(ctx context.Context, dir, name, email, message string) (string, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(email) == "" {
		return "", errors.New("invalid review identity")
	}
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	tip, err := RemoteChangesOutput(git("-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", r.tree, "-p", r.ticket, "-p", r.project, "-m", message))
	if err != nil {
		return "", err
	}
	if err := git("reset", "--mixed", tip).Run(); err != nil {
		return "", err
	}
	return tip, nil
}
