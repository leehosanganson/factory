package restworker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	since := earlier.SourceRevision.Commit
	// Start from before the build, as the list of changes does. Factory's commit of a run holds ignored files that the
	// agent added to Git itself, and the person's list does not.
	for _, args := range [][]string{{"read-tree", since}, {"add", "-A"}} {
		if _, err := RemoteChangesOutput(RemoteChangesGit(ctx, earlier.WorktreePath, env, args...)); err != nil {
			return none, false
		}
	}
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
