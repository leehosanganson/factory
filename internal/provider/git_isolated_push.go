package restprovider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// pushIsolatedCommit shares only objects with the job. Even if the worktree's
// config changes after origin validation, the authenticated push never reads it.
func pushIsolatedCommit(ctx context.Context, worktree, commit, branch, remote string, options, env []string) error {
	if !isGitObjectID(commit) {
		return errors.New("invalid publication commit")
	}
	// Ask Git without credentials so linked worktrees resolve their shared store.
	output, err := gitOutput(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	objects := strings.TrimSuffix(output, "\n")
	if err != nil || !filepath.IsAbs(objects) || strings.ContainsAny(objects, "\r\n") {
		return errors.New("publication objects unavailable")
	}
	dir, err := os.MkdirTemp("", "factory-push-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := initPrivateBare(ctx, dir, commit); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return err
	}
	kind, err := gitOutput(ctx, dir, "cat-file", "-t", commit)
	if err != nil || kind != "commit\n" {
		return errors.New("invalid publication commit")
	}
	args := append([]string{"--git-dir=."}, options...)
	refspec := commit + ":refs/heads/" + branch
	// These caches in the job's store could name objects outside the commit.
	args = append(args, "-c", "core.commitGraph=false", "-c", "pack.useBitmaps=false", "push", "--porcelain", "--no-follow-tags", remote, refspec)
	cmd, err := privateGitCommand(ctx, dir, append(env, "LC_ALL=C"), args...)
	if err != nil {
		return err
	}
	stdout, err := cmd.Output()
	if err == nil {
		return nil
	}
	// Only this single-ref push can prove that nothing was written. Never
	// return Git diagnostics: they can contain credentials or remote text.
	if exit, ok := err.(*exec.ExitError); ok && ctx.Err() == nil && pushRefused(exit.ExitCode(), string(stdout), string(exit.Stderr), remote, refspec) {
		return ErrPushRefused
	}
	return errors.New("Git operation failed")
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

func pushRefused(code int, stdout, stderr, remote, refspec string) bool {
	if code == 1 {
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "To ") || lines[2] != "Done" {
			return false
		}
		status, ok := strings.CutPrefix(lines[1], "!\t"+refspec+"\t")
		// A failed ref update ("failed to update ref") is not proof: a proxy that
		// repeats the request meets the branch its first request wrote.
		return ok && (strings.HasPrefix(status, "[remote rejected] (") && strings.Contains(status, "declined") || status == "[rejected] (non-fast-forward)" || status == "[rejected] (fetch first)")
	}
	// Git fails during discovery, before sending the pack. A later HTTP
	// failure (RPC failed) or a message from a hook is not proof.
	if code != 128 || stdout != "" {
		return false
	}
	for strings.HasPrefix(stderr, "remote: ") {
		_, stderr, _ = strings.Cut(stderr, "\n")
	}
	url := strings.TrimSuffix(remote, "/") + "/"
	switch strings.TrimSuffix(stderr, "\n") {
	case "fatal: Authentication failed for '" + url + "'",
		"fatal: repository '" + url + "' not found",
		"fatal: unable to access '" + url + "': The requested URL returned error: 403":
		return true
	}
	return strings.HasPrefix(stderr, "fatal: '"+remote+"' does not appear to be a git repository\n")
}
