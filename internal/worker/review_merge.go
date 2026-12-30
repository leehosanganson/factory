package restworker

import (
	"context"
	"errors"
	"os/exec"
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
	pending, _ := RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
	if pending != "" && pending != base {
		return false, "", errors.New("another merge is pending")
	}
	if pending == "" {
		if git("merge-base", "--is-ancestor", base, "HEAD").Run() == nil {
			return false, "", nil
		}
		dirty, err := RemoteChangesOutput(git("status", "--porcelain"))
		if err != nil || dirty != "" {
			return false, "", errors.New("local changes")
		}
		err = git("-c", "user.name="+name, "-c", "user.email="+email, "merge", "--no-ff", "--no-commit", "--no-overwrite-ignore", "--", base).Run()
		pending, _ = RemoteChangesOutput(git("rev-parse", "--verify", "MERGE_HEAD"))
		if pending != base {
			return false, "", errors.New("could not start merge")
		}
	}
	files, readErr := git("diff", "--name-only", "--diff-filter=U", "-z").Output()
	if readErr != nil {
		return false, "", readErr
	}
	if len(files) == 0 {
		return true, "", err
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
	if err := git("add", "--all").Run(); err != nil {
		return "", err
	}
	if err := refuseStagedRepositories(ctx, dir); err != nil {
		return "", err
	}
	markers := git("grep", "--cached", "-I", "-l", "-E", "^(<{7}|={7}|>{7}|[|]{7})( |$)", "--")
	if err := markers.Run(); markers.ProcessState == nil || markers.ProcessState.ExitCode() != 1 || err == nil {
		return "", errors.New("unresolved conflict")
	}
	if err := git("-c", "user.name="+name, "-c", "user.email="+email, "commit", "--no-gpg-sign", "--cleanup=verbatim", "-m", message).Run(); err != nil {
		return "", err
	}
	return RemoteChangesOutput(git("rev-parse", "--verify", "HEAD"))
}
