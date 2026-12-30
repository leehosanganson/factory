package restworker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func abortReviewMerge(ctx context.Context, dir, guard string) error {
	if RemoteChangesGit(ctx, dir, nil, "merge", "--abort").Run() != nil {
		if err := RemoteChangesGit(ctx, dir, nil, "reset", "--merge").Run(); err != nil {
			return err
		}
	}
	return os.Remove(guard)
}

// SettleReviewMerge runs before advancing a retained ticket checkout. Even
// when neither branch moved, retry from a clean index, not a partial resolution.
func SettleReviewMerge(ctx context.Context, dir, name, email string) error {
	if err := settlePendingMerge(ctx, dir, name, email); err != nil {
		return err
	}
	status, err := RemoteChangesGit(ctx, dir, nil, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil || len(status) != 0 {
		return errors.New("local changes")
	}
	return nil
}

func settlePendingMerge(ctx context.Context, dir, name, email string) error {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	gitDir, err := RemoteChangesOutput(git("rev-parse", "--absolute-git-dir"))
	if err != nil {
		return err
	}
	// A guarded merge never reached the agent. Finish any interrupted abort.
	guard := filepath.Join(gitDir, "factory-merge-starting")
	if _, err := os.Stat(guard); err == nil {
		return abortReviewMerge(ctx, dir, guard)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(filepath.Join(gitDir, "MERGE_HEAD")); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	pending, err := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if err != nil {
		return err
	}
	// Keep even partial resolutions out of the history we may push.
	// Cleanup checks for unsent commits, so a tree alone is not enough.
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
	copyID, err := RemoteChangesOutput(git("-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", tree, "-p", "HEAD", "-p", pending, "-m", "Keep unfinished review merge"))
	if err != nil {
		return err
	}
	if err := git("update-ref", "--no-deref", "refs/factory/review-copies/"+copyID, copyID).Run(); err != nil {
		return err
	}
	if err := git("reset", "--merge").Run(); err != nil {
		return err
	}
	// Restoring the ticket's ignore rules can expose output that git add skipped.
	files, err := git("ls-files", "--others", "--exclude-standard", "--directory", "--no-empty-directory", "-z").Output()
	if err != nil || len(files) == 0 {
		return err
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
	for file := range strings.SplitSeq(strings.TrimSuffix(string(files), "\x00"), "\x00") {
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
	if git("merge-base", "--is-ancestor", base, "HEAD").Run() == nil {
		return false, "", nil
	}
	dirty, err := RemoteChangesOutput(git("status", "--porcelain"))
	if err != nil || dirty != "" {
		return false, "", errors.New("local changes")
	}
	if err := os.Mkdir(guard, 0700); err != nil {
		return false, "", err
	}
	mergeErr := git("-c", "user.name="+name, "-c", "user.email="+email, "merge", "--no-ff", "--no-commit", "--no-overwrite-ignore", "--", base).Run()
	// Git exits 1 for conflicts. Only accept that exit if the index confirms it below.
	var exit *exec.ExitError
	if mergeErr != nil && (!errors.As(mergeErr, &exit) || exit.ExitCode() != 1) {
		return false, "", errors.Join(mergeErr, abortReviewMerge(ctx, dir, guard))
	}
	pending, err := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if err != nil || pending != base {
		return false, "", errors.Join(errors.New("could not start merge"), abortReviewMerge(ctx, dir, guard))
	}
	files, readErr := git("diff", "--name-only", "--diff-filter=U", "-z").Output()
	if readErr != nil || (mergeErr != nil && len(files) == 0) {
		return false, "", errors.Join(mergeErr, readErr, abortReviewMerge(ctx, dir, guard))
	}
	if err := os.Remove(guard); err != nil {
		return false, "", err
	}
	if len(files) == 0 {
		return true, "", nil
	}
	// Only text conflicts with both edits visible can be handed to the agent.
	for _, file := range strings.Split(strings.TrimSuffix(string(files), "\x00"), "\x00") {
		if git("grep", "-I", "-q", "^<<<<<<< ", "--", ":(literal)"+file).Run() != nil {
			return true, file, errors.New("manual conflict resolution needed")
		}
	}
	return true, strings.SplitN(string(files), "\x00", 2)[0], nil
}

// FinishReviewMerge never switches branches: switching would lose Git's
// pending second parent. Stage the checked tree and reject leftover markers.
func FinishReviewMerge(ctx context.Context, dir, base, name, email, message string) (string, error) {
	git := func(args ...string) *exec.Cmd { return RemoteChangesGit(ctx, dir, nil, args...) }
	pending, err := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if err != nil || pending != base || strings.TrimSpace(name) == "" || strings.TrimSpace(email) == "" {
		return "", errors.New("invalid review merge")
	}
	// Staging clears the unmerged index entries. Check those paths first,
	// leaving the entries intact if a resolution still contains markers.
	files, err := git("diff", "--name-only", "--diff-filter=U", "-z").Output()
	if err != nil {
		return "", err
	}
	if len(files) > 0 {
		args := []string{"grep", "-I", "-l", "-E", "^(<{7}|={7}|>{7}|[|]{7})( |$)", "--"}
		for _, file := range strings.Split(strings.TrimSuffix(string(files), "\x00"), "\x00") {
			args = append(args, ":(literal)"+file)
		}
		markers := git(args...)
		if err := markers.Run(); err == nil || markers.ProcessState == nil || markers.ProcessState.ExitCode() != 1 {
			return "", errors.New("unresolved conflict")
		}
	}
	if err := git("add", "--all").Run(); err != nil {
		return "", err
	}
	if err := refuseStagedRepositories(ctx, dir); err != nil {
		return "", err
	}
	if err := git("-c", "user.name="+name, "-c", "user.email="+email, "commit", "--no-gpg-sign", "--cleanup=verbatim", "-m", message).Run(); err != nil {
		return "", err
	}
	return RemoteChangesOutput(git("rev-parse", "--verify", "HEAD"))
}
