package restprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Leave time for a usable checkout if optional history stalls.
func historyContext(ctx context.Context) (context.Context, context.CancelFunc) {
	limit := 2 * time.Minute
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)/2)
	}
	return context.WithTimeout(ctx, limit)
}

// CloneForReading needs the full branch: the read endpoint disappears before the agent starts.
func CloneForReading(ctx context.Context, origin, branch, destination string) error {
	return cloneGitBranch(ctx, "", origin, branch, destination, "--no-local")
}

// GitCloneBranch clones from the Worker-selected URL, outside the projects directory.
func GitCloneBranch(ctx context.Context, token, origin, branch, destination string, shallow bool) error {
	if ctx == nil {
		return errors.New("invalid Git clone request")
	}
	if shallow {
		return cloneGitBranch(ctx, token, origin, branch, destination, "--depth=1")
	}
	ctx, cancel := historyContext(ctx)
	defer cancel()
	return cloneGitBranch(ctx, token, origin, branch, destination, "--filter=blob:none")
}

func cloneGitBranch(ctx context.Context, token, origin, branch, destination string, extra ...string) error {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(destination) {
		return errors.New("invalid Git clone request")
	}
	dir, err := os.MkdirTemp("", "factory-clone-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	options, env := githubGitOptions(token)
	args := append(options, "clone", "--template=", "--single-branch", "--no-tags", "--branch", branch)
	args = append(args, extra...)
	return runPrivateGit(ctx, dir, env, append(args, "--", origin, destination)...)
}

// GitFetchCheck creates a temporary source for a check in the folder parent. Fetch with the same
// credentials as the project but never in a repository the agent has touched.
func GitFetchCheck(ctx context.Context, parent, token, origin string, gitlab *GitLabRemote, commit string) (string, error) {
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
	dir, err := os.MkdirTemp(parent, "reply-source-")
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

// clone --branch also accepts a tag. Fetch explicit branch refs into a new
// repository, then check out the fetched commit without credentials.
func fetchReview(ctx context.Context, token, origin, branch, commit, destination, base string, filtered bool) error {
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
	options = append(options, "-C", destination, "fetch")
	if filtered {
		options = append(options, "--filter=blob:none")
	}
	options = append(options, "--no-tags")
	const ref = "refs/factory/review"
	if base != "" {
		// A merge needs both complete histories, including the ancestor's files.
		args := append(options, "--", origin, "refs/heads/"+branch+":"+ref, "refs/heads/"+base+":refs/factory/base")
		if err := runPrivateGit(ctx, dir, env, args...); err != nil {
			return err
		}
	} else if _, err := fetchBranchFiles(ctx, dir, destination, origin, branch, ref, options, env); err != nil {
		return err
	}
	_, err = gitOutput(ctx, destination, "checkout", "--detach", ref)
	return err
}

// GitUpdateBranch fetches into a fresh bare repository. Only the token-free
// local transfer and checkout commands read the project's Git configuration.
func GitUpdateBranch(ctx context.Context, token, origin, branch, path string) error {
	if err := VerifyCloneOrigin(ctx, path, origin); err != nil {
		return err
	}
	ctx, cancel := historyContext(ctx)
	defer cancel()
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
	options = append(options, "-c", "core.alternateRefsCommand=true", "-c", "core.attributesFile=/dev/null",
		"--git-dir=.", "fetch", "--no-tags", "--filter=blob:none")
	missing, err := fetchBranchFiles(ctx, dir, dir, origin, branch, ref, options, env)
	if err != nil {
		return err
	}
	if _, err := gitOutput(ctx, dir, "config", "uploadpack.allowFilter", "true"); err != nil {
		return err
	}
	prefix := []string{
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
		"-c", "remote.factory-transfer.url=" + dir,
		"-c", "remote.factory-transfer.promisor=true",
		"-c", "remote.factory-transfer.partialclonefilter=blob:none",
	}
	local := []string{"GIT_ALLOW_PROTOCOL=file"}
	transfer := gitProviderCommand(ctx, path, local, append(prefix, "fetch", "--no-tags", "--no-recurse-submodules", "--stdin", "factory-transfer", "+"+ref+":"+tracking)...)
	transfer.Stdin = strings.NewReader(missing)
	if err := transfer.Run(); err != nil {
		return errors.New("Git operation failed")
	}
	for _, args := range [][]string{
		{"checkout", "--force", "-B", branch, tracking},
		{"clean", "-ffdx"},
	} {
		if _, err := gitOutputWithEnv(ctx, path, local, append(prefix, args...)...); err != nil {
			return err
		}
	}
	return nil
}

// Fetch the exact branch, then only the blobs needed to check out its tip.
func fetchBranchFiles(ctx context.Context, dir, repo, origin, branch, ref string, options, env []string) (string, error) {
	fetch, err := privateGitCommand(ctx, dir, env, append(options, "--", origin, "refs/heads/"+branch+":"+ref)...)
	if err != nil {
		return "", err
	}
	if err := fetch.Run(); err != nil {
		return "", errors.New("Git operation failed")
	}
	objects, err := gitOutput(ctx, repo, "rev-list", "--objects", "--no-object-names", "--missing=print", ref+"^{tree}")
	if err != nil {
		return "", err
	}
	var missing strings.Builder
	for line := range strings.SplitSeq(objects, "\n") {
		if id, ok := strings.CutPrefix(line, "?"); ok && isGitObjectID(id) {
			missing.WriteString(id + "\n")
		}
	}
	if missing.Len() != 0 {
		cmd := gitProviderCommand(ctx, dir, fetch.Env, append(options, "--stdin", "--", origin)...)
		cmd.Stdin = strings.NewReader(missing.String())
		if err := cmd.Run(); err != nil {
			return "", errors.New("Git operation failed")
		}
	}
	return missing.String(), nil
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
