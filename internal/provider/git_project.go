package restprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

// GitCloneBranch clones from the Worker-selected URL, outside the projects directory.
func GitCloneBranch(ctx context.Context, token, origin, branch, destination string, shallow bool) error {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(destination) {
		return errors.New("invalid Git clone request")
	}
	dir, err := os.MkdirTemp("", "factory-clone-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	options, env := githubGitOptions(token)
	args := append(options, "clone", "--template=", "--single-branch", "--branch", branch)
	if shallow {
		args = append(args, "--depth=1")
	}
	return runPrivateGit(ctx, dir, env, append(args, "--", origin, destination)...)
}

// GitUpdateBranch fetches into a fresh bare repository. Only the token-free
// local transfer and checkout commands read the project's Git configuration.
func GitUpdateBranch(ctx context.Context, token, origin, branch, path string) error {
	if err := VerifyCloneOrigin(ctx, path, origin); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "factory-fetch-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if _, err := gitOutput(ctx, dir, "init", "--bare", "--template="); err != nil {
		return err
	}
	options, env := githubGitOptions(token)
	const ref = "refs/factory/base"
	args := append(options, "--git-dir=.", "fetch", "--no-tags", "--", origin, "refs/heads/"+branch+":"+ref)
	if err := runPrivateGit(ctx, dir, env, args...); err != nil {
		return err
	}
	tracking := "refs/remotes/origin/" + branch
	for _, args := range [][]string{
		{"fetch", "--no-tags", "--no-recurse-submodules", dir, "+" + ref + ":" + tracking},
		{"checkout", "--force", "-B", branch, tracking},
		{"clean", "-ffdx"},
	} {
		prefix := []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}
		if _, err := gitOutputWithEnv(ctx, path, []string{"GIT_ALLOW_PROTOCOL=file"}, append(prefix, args...)...); err != nil {
			return err
		}
	}
	return nil
}
