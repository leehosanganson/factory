package restworker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// BeginReviewMerge keeps MERGE_HEAD in the Worker's checkout across questions
// and failed checks. The agent gets files, not the Git directory.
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
	// MERGE_HEAD alone cannot distinguish a failed command from a merge
	// handed to the agent. Keep the guard across interrupted cleanup.
	gitDir, err := RemoteChangesOutput(git("rev-parse", "--absolute-git-dir"))
	if err != nil {
		return false, "", err
	}
	guard := filepath.Join(gitDir, "factory-merge-starting")
	abort := func() error {
		if git("merge", "--abort").Run() != nil {
			if err := git("reset", "--merge").Run(); err != nil {
				return err
			}
		}
		return os.Remove(guard)
	}
	if _, err := os.Stat(guard); err == nil {
		if err := abort(); err != nil {
			return false, "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, "", err
	}
	pending, _ := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if pending != "" && pending != base {
		// Keep even partial resolutions out of the history we may push.
		// Cleanup checks for unsent commits, so a tree alone is not enough.
		if err := git("add", "--all").Run(); err != nil {
			return false, "", err
		}
		if err := refuseStagedRepositories(ctx, dir); err != nil {
			return false, "", err
		}
		tree, err := RemoteChangesOutput(git("write-tree"))
		if err != nil {
			return false, "", err
		}
		copyID, err := RemoteChangesOutput(git("-c", "user.name="+name, "-c", "user.email="+email, "commit-tree", tree, "-p", "HEAD", "-p", pending, "-m", "Keep unfinished review merge"))
		if err != nil {
			return false, "", err
		}
		if err := git("update-ref", "--no-deref", "refs/factory/review-copies/"+copyID, copyID).Run(); err != nil {
			return false, "", err
		}
		if err := git("reset", "--merge").Run(); err != nil {
			return false, "", err
		}
		pending = ""
	}
	var mergeErr error
	starting := pending == ""
	if starting {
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
		mergeErr = git("-c", "user.name="+name, "-c", "user.email="+email, "merge", "--no-ff", "--no-commit", "--no-overwrite-ignore", "--", base).Run()
		// Git exits 1 for conflicts. Only accept that exit if the index confirms it below.
		var exit *exec.ExitError
		if mergeErr != nil && (!errors.As(mergeErr, &exit) || exit.ExitCode() != 1) {
			return false, "", errors.Join(mergeErr, abort())
		}
		pending, _ = RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
		if pending != base {
			return false, "", errors.Join(errors.New("could not start merge"), abort())
		}
	}
	files, readErr := git("diff", "--name-only", "--diff-filter=U", "-z").Output()
	if starting {
		if readErr != nil || (mergeErr != nil && len(files) == 0) {
			return false, "", errors.Join(mergeErr, readErr, abort())
		}
		if err := os.Remove(guard); err != nil {
			return false, "", err
		}
	}
	if readErr != nil {
		return false, "", readErr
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
