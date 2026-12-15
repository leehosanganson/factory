package restprovider

import (
	"context"
	"errors"
	"os"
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
	args = append(args, "push", "--porcelain", "--no-follow-tags", remote, commit+":refs/heads/"+branch)
	return runPrivateGit(ctx, dir, env, args...)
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
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		return err
	}
	env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"))
	args = append([]string{"-c", "core.attributesFile=/dev/null"}, args...)
	_, err := gitOutputWithEnv(ctx, dir, env, args...)
	return err
}
