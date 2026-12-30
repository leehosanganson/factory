package restprovider

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const maxShallowBoundary = 64 << 10

// maxShallowHistory bounds the walk from the published commit to the push
// boundary, independently of how much history the workspace has for checks.
const maxShallowHistory = 100_000

// pushIsolatedCommit shares only objects with the job. Even if the worktree's
// config changes after origin validation, the authenticated push never reads it.
func pushIsolatedCommit(ctx context.Context, worktree, commit, branch, remote string, options, env []string) (previous string, result error) {
	started := false
	defer func() {
		if !started && result != nil {
			result = ErrNotSent
		}
	}()
	if !isGitObjectID(commit) {
		return "", errors.New("invalid publication commit")
	}
	// Ask Git without credentials so linked worktrees resolve their shared store.
	output, err := gitOutput(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	objects := strings.TrimSuffix(output, "\n")
	if err != nil || !filepath.IsAbs(objects) || strings.ContainsAny(objects, "\r\n") {
		return "", errors.New("publication objects unavailable")
	}
	dir, err := os.MkdirTemp("", "factory-push-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := initPrivateBare(ctx, dir, commit); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := copyShallowBoundary(ctx, worktree, dir, commit); err != nil {
		return "", err
	}
	kind, err := gitOutput(ctx, dir, "cat-file", "-t", commit)
	if err != nil || kind != "commit\n" {
		return "", errors.New("invalid publication commit")
	}
	args := append([]string{"--git-dir=."}, options...)
	refspec := commit + ":refs/heads/" + branch
	// These caches in the job's store could name objects outside the commit.
	args = append(args, "-c", "core.commitGraph=false", "-c", "pack.useBitmaps=false", "-c", "core.abbrev="+strconv.Itoa(len(commit)), "push", "--porcelain", "--no-follow-tags", remote, refspec)
	cmd, err := privateGitCommand(ctx, dir, append(env, "LC_ALL=C"), args...)
	if err != nil {
		return "", err
	}
	stdout, err := cmd.Output()
	started = cmd.Process != nil
	if err == nil {
		// Only a fast-forward reports an old..new pair. A fresh branch has no old head.
		for line := range strings.SplitSeq(string(stdout), "\n") {
			if summary, ok := strings.CutPrefix(line, " \t"+refspec+"\t"); ok {
				if previous, next, ok := strings.Cut(summary, ".."); ok && next == commit && isGitObjectID(previous) {
					return previous, nil
				}
			}
		}
		return "", nil
	}
	// Only this single-ref push can prove that nothing was written. Never
	// return Git diagnostics: they can contain credentials or remote text.
	if exit, ok := err.(*exec.ExitError); ok && ctx.Err() == nil {
		if refusal := pushRefusal(exit.ExitCode(), string(stdout), string(exit.Stderr), remote, refspec); refusal != nil {
			return "", refusal
		}
	}
	return "", errors.New("Git operation failed")
}

// copyShallowBoundary stops the isolated push at the original checkout commit.
// When main has moved, Git may otherwise walk filtered history looking for a
// common commit and try to pack old file contents the workspace never fetched.
// A push names the boundary to the remote, so only commits in the history of the
// pushed commit may stay in it: the agent can write any other ID into the file.
func copyShallowBoundary(ctx context.Context, worktree, dir, commit string) error {
	unavailable := errors.New("publication history unavailable")
	output, err := gitOutput(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	common := strings.TrimSuffix(output, "\n")
	if err != nil || !filepath.IsAbs(common) || strings.ContainsAny(common, "\r\n") {
		return unavailable
	}
	const flags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	var file *os.File
	if filepath.Base(worktree) == "worktree" {
		file, err = os.OpenFile(filepath.Join(filepath.Dir(worktree), ".factory-push-base"), flags, 0)
	}
	if file == nil && (err == nil || errors.Is(err, os.ErrNotExist)) {
		file, err = os.OpenFile(filepath.Join(common, "shallow"), flags, 0)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return unavailable
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return unavailable
	}
	data, err := io.ReadAll(io.LimitReader(file, maxShallowBoundary+1))
	if err != nil || len(data) > maxShallowBoundary {
		return unavailable
	}
	ends := strings.Fields(string(data))
	for _, id := range ends {
		if !isGitObjectID(id) {
			return unavailable
		}
	}
	boundary := filepath.Join(dir, "shallow")
	if err := os.WriteFile(boundary, data, 0o600); err != nil {
		return err
	}
	history, err := gitOutput(ctx, dir, "-c", "core.commitGraph=false", "rev-list", "--max-count="+strconv.Itoa(maxShallowHistory+1), commit, "--")
	if err != nil {
		return unavailable
	}
	sent := map[string]bool{}
	for id := range strings.FieldsSeq(history) {
		sent[id] = true
	}
	if len(sent) > maxShallowHistory {
		return unavailable
	}
	ends = slices.DeleteFunc(ends, func(id string) bool { return !sent[id] })
	if len(ends) == 0 {
		return os.Remove(boundary)
	}
	return os.WriteFile(boundary, []byte(strings.Join(ends, "\n")+"\n"), 0o600)
}

func initPrivateBare(ctx context.Context, dir, commit string) error {
	format := "sha1"
	if len(commit) == 64 {
		format = "sha256"
	}
	_, err := gitOutput(ctx, dir, "init", "--bare", "--template=", "--object-format="+format)
	return err
}

func runPrivateGit(ctx context.Context, dir string, env []string, args ...string) error {
	cmd, err := privateGitCommand(ctx, dir, env, args...)
	if err != nil {
		return err
	}
	if err := cmd.Run(); err != nil {
		return errors.New("Git operation failed")
	}
	return nil
}

func privateGitCommand(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		return nil, err
	}
	env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"))
	args = append([]string{"-c", "core.attributesFile=/dev/null"}, args...)
	return gitProviderCommand(ctx, dir, env, args...), nil
}

func pushRefusal(code int, stdout, stderr, remote, refspec string) error {
	if code == 1 {
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "To ") || lines[2] != "Done" {
			return nil
		}
		status, ok := strings.CutPrefix(lines[1], "!\t"+refspec+"\t")
		if !ok {
			return nil
		}
		if strings.HasPrefix(status, "[remote rejected] (refusing to allow ") && strings.Contains(status, " to create or update workflow `.github/workflows/") && (strings.HasSuffix(status, "` without `workflows` permission)") || strings.HasSuffix(status, "` without `workflow` scope)")) {
			return ErrWorkflowPermission
		}
		// A failed ref update ("failed to update ref") is not proof: a proxy that
		// repeats the request meets the branch its first request wrote.
		if strings.HasPrefix(status, "[remote rejected] (") && strings.Contains(status, "declined") || status == "[rejected] (non-fast-forward)" || status == "[rejected] (fetch first)" {
			return ErrPushRefused
		}
		return nil
	}
	// Git fails during discovery, before sending the pack. A later HTTP
	// failure (RPC failed) or a message from a hook is not proof.
	if code != 128 || stdout != "" {
		return nil
	}
	for strings.HasPrefix(stderr, "remote: ") {
		_, stderr, _ = strings.Cut(stderr, "\n")
	}
	url := strings.TrimSuffix(remote, "/") + "/"
	switch strings.TrimSuffix(stderr, "\n") {
	case "fatal: Authentication failed for '" + url + "'",
		"fatal: repository '" + url + "' not found",
		"fatal: unable to access '" + url + "': The requested URL returned error: 403":
		return ErrPushRefused
	}
	if strings.HasPrefix(stderr, "fatal: '"+remote+"' does not appear to be a git repository\n") {
		return ErrPushRefused
	}
	return nil
}
