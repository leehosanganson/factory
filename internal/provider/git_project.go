package restprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// GitFetchCheck creates a temporary source for a check. Fetch with the same
// credentials as the project but never in a repository the agent has touched.
func GitFetchCheck(ctx context.Context, token, origin string, gitlab *GitLabRemote, commit string) (string, error) {
	if !isGitObjectID(commit) || origin == "" {
		return "", errors.New("invalid published commit")
	}
	options, env := githubGitOptions(token)
	if gitlab != nil {
		host, err := gitLabHost(gitlab.BaseURL)
		if err != nil || !strings.HasPrefix(origin, gitlab.BaseURL+"/") {
			return "", errors.New("invalid GitLab check remote")
		}
		options, env = gitLabCredentialArgs(), gitLabEnvironment(host, token, gitlab.CAFile)
	}
	dir, err := os.MkdirTemp("", "factory-check-*")
	if err != nil {
		return "", err
	}
	format := "sha1"
	if len(commit) == 64 {
		format = "sha256"
	}
	// Set HEAD without checking out files. The workspace manager validates the tree first.
	if _, err = gitOutput(ctx, dir, "init", "--template=", "--object-format="+format); err == nil {
		args := append(options, "fetch", "--no-tags", "--depth=1", "--no-recurse-submodules", "--", origin, commit)
		err = runPrivateGit(ctx, dir, env, args...)
	}
	if err == nil {
		_, err = gitOutput(ctx, dir, "update-ref", "HEAD", commit)
	}
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// clone --branch also accepts a tag. Fetch only the reviewed head into a new
// repository, then check out the fetched commit without credentials.
func fetchReview(ctx context.Context, token, origin, branch, commit, destination string) error {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(destination) {
		return errors.New("invalid review checkout")
	}
	dir, err := os.MkdirTemp("", "factory-fetch-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	format := "sha1"
	if len(commit) == 64 {
		format = "sha256"
	}
	if _, err := gitOutput(ctx, dir, "init", "--template=", "--object-format="+format, "--", destination); err != nil {
		return err
	}
	options, env := githubGitOptions(token)
	args := append(options, "-C", destination, "fetch", "--no-tags", "--", origin, "refs/heads/"+branch)
	if err := runPrivateGit(ctx, dir, env, args...); err != nil {
		return err
	}
	_, err = gitOutput(ctx, destination, "checkout", "--detach", "FETCH_HEAD")
	return err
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
	tracking := "refs/remotes/origin/" + branch
	borrowCheckoutObjects(ctx, path, dir, tracking)
	options, env := githubGitOptions(token)
	const ref = "refs/factory/base"
	// The empty alternate refs command keeps the token-bearing fetch from
	// running Git inside the checkout; refs/factory/have names what it has.
	args := append(options, "-c", "core.alternateRefsCommand=true", "--git-dir=.", "fetch", "--no-tags", "--", origin, "refs/heads/"+branch+":"+ref)
	if err := runPrivateGit(ctx, dir, env, args...); err != nil {
		return err
	}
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

// borrowCheckoutObjects lets the private fetch repository read the checkout's
// objects and start from its last fetched base commit, so an update downloads
// only new history. It is best effort: without it the fetch is complete.
func borrowCheckoutObjects(ctx context.Context, checkout, dir, tracking string) {
	have, err := gitOutput(ctx, checkout, "rev-parse", "--verify", "--quiet", tracking+"^{commit}")
	have = strings.TrimSuffix(have, "\n")
	if err != nil || !isGitObjectID(have) {
		return
	}
	output, err := gitOutput(ctx, checkout, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	objects := strings.TrimSuffix(output, "\n")
	if err != nil || !filepath.IsAbs(objects) || strings.ContainsAny(objects, "\r\n") {
		return
	}
	alternates := filepath.Join(dir, "objects", "info", "alternates")
	if os.WriteFile(alternates, []byte(objects+"\n"), 0o600) != nil {
		return
	}
	if kind, err := gitOutput(ctx, dir, "cat-file", "-t", have); err != nil || kind != "commit\n" {
		_ = os.Remove(alternates)
		return
	}
	if _, err := gitOutput(ctx, dir, "update-ref", "refs/factory/have", have); err != nil {
		_ = os.Remove(alternates)
	}
}
