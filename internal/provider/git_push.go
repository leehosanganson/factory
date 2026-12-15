package restprovider

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func GitPushBranchWithToken(ctx context.Context, token, repository, worktree, branch, commit string) error {
	return gitPushBranch(ctx, token, GitHubWebOrigin+"/"+repository+".git", repository, worktree, branch, commit)
}

// GitPushBranchToClone pushes like GitPushBranchWithToken for a project the
// Worker cloned itself. clonedRemote is the origin URL that clone was made
// from; it is accepted as the publication remote in place of a GitHub URL.
func GitPushBranchToClone(ctx context.Context, token, clonedRemote, repository, worktree, branch, commit string) error {
	if clonedRemote == "" {
		return errors.New("invalid GitHub branch push request")
	}
	return gitPushBranch(ctx, token, clonedRemote, repository, worktree, branch, commit)
}

func gitPushBranch(ctx context.Context, token, pushURL, repository, worktree, branch, commit string) error {
	if ctx == nil || ctx.Err() != nil || !ValidRepository(repository) || !filepath.IsAbs(worktree) || !IsJobBranch(branch) {
		return errors.New("invalid GitHub branch push request")
	}
	if _, err := publicationRemoteFor(ctx, repository, pushURL, worktree); err != nil {
		return err
	}
	options := []string{"-c", "push.gpgSign=false", "-c", "http.followRedirects=false", "-c", "http.sslVerify=true"}
	var env []string
	if token != "" {
		options = append(options, gitCredentialArgs()...)
		env = []string{"FACTORY_GITHUB_TOKEN=" + token}
	} else {
		options = append(options, "-c", "core.hooksPath=/dev/null")
	}
	if err := pushIsolatedCommit(ctx, worktree, commit, branch, pushURL, options, env); err != nil {
		return errors.New("GitHub branch push failed")
	}
	return nil
}

// githubWebProtocol and githubWebHost are the only endpoint the token helper
// answers for, taken from GitHubWebOrigin. Git asks a credential helper about the
// URL it is about to use, so other hosts and other schemes receive no credential.
var githubWebProtocol, githubWebHost = githubWebEndpoint()

func githubWebEndpoint() (string, string) {
	parsed, err := url.Parse(GitHubWebOrigin)
	if err != nil {
		return "", ""
	}
	return parsed.Scheme, parsed.Host
}

// gitCredentialArgs disables hooks and supplies a credential helper that reads
// the token from FACTORY_GITHUB_TOKEN, so the token never appears in argv,
// remote URLs, or repository config. Callers must set that variable with
// gitCommand.
func gitCredentialArgs() []string {
	helper := "!f() { p=; h=; while IFS='=' read -r k v; do case $k in protocol) p=$v;; host) h=$v;; esac; done; [ \"$p\" = '" + githubWebProtocol + "' ] && [ \"$h\" = '" + githubWebHost + "' ] || exit 0; printf 'username=x-access-token\\npassword=%s\\n' \"$FACTORY_GITHUB_TOKEN\"; }; f"
	return []string{"-c", "core.hooksPath=/dev/null", "-c", "credential.helper=", "-c", "credential.helper=" + helper}
}

// GitRunWithToken runs git in dir with the hardened provider environment and
// the token credential helper. It returns a generic error that never includes
// git's output, so the token cannot reach logs through errors.
func GitRunWithToken(ctx context.Context, token, dir string, args ...string) error {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(dir) {
		return errors.New("invalid Git request")
	}
	prefix := []string{"-c", "core.hooksPath=/dev/null"}
	if token != "" {
		prefix = gitCredentialArgs()
	}
	if _, err := gitOutputWithToken(ctx, dir, token, append(prefix, args...)...); err != nil {
		return errors.New("Git operation failed")
	}
	return nil
}

// VerifyCloneOrigin fails unless dir's fetch and push origin are exactly origin
// and no URL rewrite is configured. The Worker runs it before any call that
// sends a token, because worktrees share their checkout's configuration.
func VerifyCloneOrigin(ctx context.Context, dir, origin string) error {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(dir) || origin == "" {
		return errors.New("invalid project origin check")
	}
	if err := rejectURLRewrites(ctx, dir); err != nil {
		return err
	}
	for _, args := range [][]string{{"remote", "get-url", "--all", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
		output, err := gitOutput(ctx, dir, args...)
		if err != nil || output != origin+"\n" {
			return errors.New("project origin does not match its repository")
		}
	}
	return nil
}

func rejectURLRewrites(ctx context.Context, worktree string) error {
	config, err := gitOutput(ctx, worktree, "config", "--includes", "--name-only", "--list")
	if err != nil {
		return errors.New("publication repository configuration unavailable")
	}
	for _, key := range strings.Split(strings.ToLower(config), "\n") {
		if strings.HasPrefix(key, "url.") && (strings.HasSuffix(key, ".insteadof") || strings.HasSuffix(key, ".pushinsteadof")) {
			return errors.New("publication URL rewrites are not allowed")
		}
	}
	return nil
}

func publicationRemote(ctx context.Context, repository, worktree string) (string, error) {
	return publicationRemoteFor(ctx, repository, "", worktree)
}

// publicationRemoteFor resolves the push remote. clonedRemote, when set, is the
// exact origin URL of a project the Worker cloned; it is accepted in place of a
// GitHub URL for that repository.
func publicationRemoteFor(ctx context.Context, repository, clonedRemote, worktree string) (string, error) {
	if !ValidRepository(repository) {
		return "", errors.New("invalid publication repository")
	}
	if clonedRemote == "" {
		clonedRemote = GitHubWebOrigin + "/" + repository + ".git"
	}
	return resolvePublicationRemote(ctx, worktree, clonedRemote, func(remote string) bool { return MatchesGitHubRepository(remote, repository) })
}

// resolvePublicationRemote returns the worktree's single origin push URL when
// matches accepts it or it equals fallback, and fallback when the worktree has
// no origin. It refuses any URL rewrite configuration.
func resolvePublicationRemote(ctx context.Context, worktree, fallback string, matches func(string) bool) (string, error) {
	if err := rejectURLRewrites(ctx, worktree); err != nil {
		return "", err
	}
	names, err := gitOutput(ctx, worktree, "remote")
	if err != nil {
		return "", errors.New("publication repository unavailable")
	}
	hasOrigin := false
	for _, name := range strings.Fields(names) {
		if name == "origin" {
			hasOrigin = true
		}
	}
	// Private workspaces intentionally do not inherit source repository config.
	if !hasOrigin {
		return fallback, nil
	}
	remote, err := gitOutput(ctx, worktree, "remote", "get-url", "--push", "--all", "origin")
	if err != nil || strings.Count(remote, "\n") != 1 || !strings.HasSuffix(remote, "\n") {
		return "", errors.New("branch push remote is ambiguous")
	}
	remote = strings.TrimSuffix(remote, "\n")
	if remote != fallback && !matches(remote) {
		return "", errors.New("branch push remote does not match the configured repository")
	}
	return remote, nil
}

func GitDeleteBranchWithToken(ctx context.Context, token, repository, worktree, branch, expectedSHA string) error {
	if ctx == nil || ctx.Err() != nil || !ValidRepository(repository) || !filepath.IsAbs(worktree) || !IsJobBranch(branch) || !isGitObjectID(expectedSHA) {
		return errors.New("invalid GitHub branch deletion request")
	}
	remote, err := publicationRemote(ctx, repository, worktree)
	if err != nil {
		return err
	}
	args := []string{"push", "--porcelain", "--no-follow-tags", "--force-with-lease=refs/heads/" + branch + ":" + expectedSHA, remote, ":refs/heads/" + branch}
	if token != "" {
		args = append(gitCredentialArgs(), args...)
	}
	if _, err := gitOutputWithToken(ctx, worktree, token, args...); err != nil {
		return errors.New("GitHub branch deletion failed")
	}
	return nil
}

func isGitObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f') {
			return false
		}
	}
	return true
}

func gitOutput(ctx context.Context, worktree string, args ...string) (string, error) {
	return gitOutputWithToken(ctx, worktree, "", args...)
}

func gitOutputWithToken(ctx context.Context, worktree, token string, args ...string) (string, error) {
	var env []string
	if token != "" {
		env = []string{"FACTORY_GITHUB_TOKEN=" + token}
	}
	return gitOutputWithEnv(ctx, worktree, env, args...)
}

// gitOutputWithEnv runs git with the filtered provider environment plus env.
func gitOutputWithEnv(ctx context.Context, worktree string, env []string, args ...string) (string, error) {
	output, err := gitProviderCommand(ctx, worktree, env, args...).Output()
	if err != nil {
		return "", errors.New("Git operation failed")
	}
	return string(output), nil
}

func gitProviderCommand(ctx context.Context, worktree string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", worktree}, args...)...)
	cmd.Env = gitProviderEnvironment(os.Environ())
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func gitProviderEnvironment(source []string) []string {
	allowed := map[string]string{}
	for _, entry := range source {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch name {
		case "PATH", "HOME", "LANG", "SSH_AUTH_SOCK", "SSH_AGENT_PID":
			allowed[name] = value
		}
	}
	result := make([]string, 0, len(allowed))
	for _, name := range []string{"PATH", "HOME", "LANG", "SSH_AUTH_SOCK", "SSH_AGENT_PID"} {
		if value, ok := allowed[name]; ok {
			result = append(result, name+"="+value)
		}
	}
	return result
}

func MatchesGitHubRepository(raw, repository string) bool {
	var candidate string
	if strings.HasPrefix(raw, "git@"+githubWebHost+":") {
		candidate = strings.TrimPrefix(raw, "git@"+githubWebHost+":")
	} else {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.User != nil || parsed.Host != githubWebHost || (parsed.Scheme != githubWebProtocol && parsed.Scheme != "ssh") || parsed.RawQuery != "" || parsed.Fragment != "" {
			return false
		}
		candidate = strings.TrimPrefix(parsed.EscapedPath(), "/")
	}
	if strings.Contains(candidate, "%") || strings.Contains(candidate, "/../") || strings.HasSuffix(candidate, "/") {
		return false
	}
	candidate = strings.TrimSuffix(candidate, ".git")
	return candidate == repository
}

func IsJobBranch(branch string) bool {
	const prefix = "factory/job/"
	if len(branch) != len(prefix)+36 || branch[:len(prefix)] != prefix {
		return false
	}
	return jobIDPattern.MatchString(branch[len(prefix):])
}
