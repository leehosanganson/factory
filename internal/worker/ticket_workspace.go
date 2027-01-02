package restworker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

// OpenTicket opens the selected checkout. A failed resume never falls through
// to a clean project copy.
func OpenTicket(ctx context.Context, manager *restworkspace.Manager, id string, resume, removed bool, copies string) (restworkspace.Workspace, error) {
	var ws restworkspace.Workspace
	var err error
	switch {
	case resume:
		ws, err = manager.RetainedWorkspace(id)
	case removed:
		if ws, err = manager.CreateAgain(ctx, id); err == nil {
			restworkspace.ForgetRemoval(copies, id)
		}
	default:
		ws, err = manager.CreateContext(ctx, id)
	}
	return ws, err
}

// PublishedCheck opens a disposable copy at the commit pinned by the Controller.
func PublishedCheck(ctx context.Context, manager *restworkspace.Manager, job string, review *restjobs.StepReview) (restworkspace.Workspace, error) {
	ws, err := manager.CreateContext(ctx, job)
	if err != nil || ws.SourceRevision.Commit != review.Commit || RemoteChangesGit(ctx, ws.WorktreePath, nil, "checkout", "-B", review.Branch, review.Commit).Run() != nil {
		return restworkspace.Workspace{}, errors.New("cannot open the checked commit")
	}
	return ws, nil
}

// TicketWorkCopy copies the builder's changes into a disposable workspace.
// The caller holds the ticket lock until the copy is ready.
func TicketWorkCopy(ctx context.Context, manager *restworkspace.Manager, root, threads, ticket, job string) (restworkspace.Workspace, bool) {
	none := restworkspace.Workspace{}
	if _, err := os.Lstat(filepath.Join(threads, ticket)); err != nil {
		return none, false
	}
	tickets, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: threads})
	if err != nil {
		return none, false
	}
	earlier, err := tickets.RetainedWorkspace(ticket)
	if err != nil {
		return none, false
	}
	_, env, cleanup, err := DownloadIndex(ctx, earlier.WorktreePath, "")
	if err != nil {
		return none, false
	}
	defer cleanup()
	if err := addReturnedIgnored(ctx, earlier, env); err != nil {
		return none, false
	}
	since := earlier.SourceRevision.Commit
	if RemoteChangesGit(ctx, earlier.WorktreePath, env, "diff", "--cached", "--quiet", "--no-ext-diff", "--no-textconv", since).Run() == nil {
		return none, false // The runs changed nothing.
	}
	ws, err := manager.CreateRevisionContext(ctx, job, earlier.SourceRevision)
	if err != nil {
		return none, false
	}
	diff := RemoteChangesGit(ctx, earlier.WorktreePath, env, "diff", "--cached", "--binary", "--no-color", "--no-ext-diff", "--no-textconv", since)
	apply := RemoteChangesGit(ctx, ws.WorktreePath, nil, "apply", "--whitespace=nowarn", "-")
	if apply.Stdin, err = diff.StdoutPipe(); err != nil || diff.Start() != nil {
		return none, false
	}
	applied := apply.Run()
	// A diff that ended early can still apply, so both must have ended well.
	if err := diff.Wait(); err != nil || applied != nil {
		return none, false
	}
	return ws, true
}

// returnedFiles lists, in the output folder of a ticket, every file that a sandboxed run returned.
const returnedFiles = "returned-files"

// RememberReturned adds names to the files that sandboxed runs of a ticket returned. A file that Git ignores can be
// one of them, and nothing in the worktree tells it from an ignored file that was there before, such as .env.
func RememberReturned(output string, names []string) error {
	path := filepath.Join(output, returnedFiles)
	known, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	all := splitNames(known)
	all = append(all, names...)
	slices.Sort(all)
	return os.WriteFile(path, []byte(strings.Join(slices.Compact(all), "\x00")), 0o600)
}

// addReturnedIgnored adds to the index of env the ignored files that belong to the build: those that a sandboxed run
// returned, and those that an agent outside the sandbox added to Git itself. Other ignored files stay out.
func addReturnedIgnored(ctx context.Context, ws restworkspace.Workspace, env []string) error {
	ignored, err := RemoteChangesGit(ctx, ws.WorktreePath, env, "ls-files", "-z", "--others", "--ignored", "--exclude-standard").Output()
	if err != nil || len(ignored) == 0 {
		return err
	}
	staged, err := RemoteChangesGit(ctx, ws.WorktreePath, nil, "ls-files", "-z", "--cached").Output()
	if err != nil {
		return err
	}
	returned, err := os.ReadFile(filepath.Join(ws.OutputPath, returnedFiles))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	built := map[string]bool{}
	for _, name := range append(splitNames(staged), splitNames(returned)...) {
		built[name] = true
	}
	var add []string
	for _, name := range splitNames(ignored) {
		if built[name] {
			add = append(add, name)
		}
	}
	if len(add) == 0 {
		return nil
	}
	cmd := RemoteChangesGit(ctx, ws.WorktreePath, env, "--literal-pathspecs", "add", "--force", "--pathspec-from-file=-", "--pathspec-file-nul")
	cmd.Stdin = strings.NewReader(strings.Join(add, "\x00"))
	return cmd.Run()
}

// DownloadIndex builds a private index of the worktree or a specific commit.
func DownloadIndex(ctx context.Context, worktree, commit string) (string, []string, func(), error) {
	noop := func() {}
	base, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, nil, "rev-parse", "--verify", "HEAD^{commit}"))
	if err != nil {
		return "", nil, noop, errors.New("build download")
	}
	commonDir, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, nil, "rev-parse", "--git-common-dir"))
	if err != nil {
		return "", nil, noop, errors.New("build download")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(worktree, commonDir)
	}
	if strings.Contains(commonDir, string(os.PathListSeparator)) {
		return "", nil, noop, errors.New("build download")
	}
	objectFormat, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, nil, "rev-parse", "--show-object-format"))
	if err != nil || (objectFormat != "sha1" && objectFormat != "sha256") {
		return "", nil, noop, errors.New("build download")
	}
	scratch, err := os.MkdirTemp("", "factory-download-")
	if err != nil {
		return "", nil, noop, errors.New("build download")
	}
	cleanup := func() { os.RemoveAll(scratch) }
	if err := PrepareRemoteChangesGitDir(scratch, commonDir, objectFormat); err != nil {
		cleanup()
		return "", nil, noop, errors.New("build download")
	}
	env := RemoteChangesEnv(scratch, worktree, commonDir)
	commands := [][]string{{"read-tree", base}, {"add", "-A"}}
	if commit != "" {
		commands = [][]string{{"read-tree", commit}}
	}
	for _, args := range commands {
		if _, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, env, args...)); err != nil {
			cleanup()
			return "", nil, noop, errors.New("build download")
		}
	}
	if err := CheckRepositoryEntries(ctx, worktree, env, base); err != nil {
		cleanup()
		return "", nil, noop, err
	}
	return base, env, cleanup, nil
}

// CheckRepositoryEntries fails when the scratch index of env holds a submodule entry that base does not have.
func CheckRepositoryEntries(ctx context.Context, worktree string, env []string, base string) error {
	output, err := RemoteChangesGit(ctx, worktree, env, "diff", "--cached", "--raw", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", "-z", base).Output()
	if err != nil {
		return errors.New("compute changed files")
	}
	return RefuseRepositoryEntries(string(output))
}
