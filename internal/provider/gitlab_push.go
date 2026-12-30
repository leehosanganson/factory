package restprovider

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// GitLabRemote is the GitLab server a job branch is pushed to: its HTTPS
// origin and, for a private certificate authority, the CA bundle file.
type GitLabRemote struct {
	BaseURL string
	CAFile  string
}

// The GitLab credential helper reads the token and the one host it may answer
// for from these variables, so neither the token nor the configured host is
// placed in argv, the shell script, remote URLs, or repository config.
const (
	gitLabTokenEnv = "FACTORY_GITLAB_TOKEN"
	gitLabHostEnv  = "FACTORY_GITLAB_HOST"
)

// GitPushBranchToGitLab pushes the recorded commit to branch on the configured GitLab project
// over HTTPS with the token as user oauth2. The worktree's origin, if any,
// must be that project on that server; redirects are not followed and hooks do
// not run.
func GitPushBranchToGitLab(ctx context.Context, remote GitLabRemote, token, repository, worktree, branch, commit string) error {
	_, err := pushGitLabBranch(ctx, remote, token, repository, worktree, branch, commit)
	return err
}

func pushGitLabBranch(ctx context.Context, remote GitLabRemote, token, repository, worktree, branch, commit string) (string, error) {
	host, err := gitLabHost(remote.BaseURL)
	if ctx == nil || ctx.Err() != nil || err != nil || token == "" || !restjobs.ValidGitLabProjectPath(repository) || !filepath.IsAbs(worktree) || !IsJobBranch(branch) || (remote.CAFile != "" && !filepath.IsAbs(remote.CAFile)) {
		return "", ErrNotSent
	}
	pushURL := remote.BaseURL + "/" + repository + ".git"
	_, err = resolvePublicationRemote(ctx, worktree, pushURL, func(raw string) bool {
		return MatchesGitLabRepository(raw, remote.BaseURL, repository)
	})
	if err != nil {
		return "", ErrNotSent
	}
	previous, err := pushIsolatedCommit(ctx, worktree, commit, branch, pushURL, gitLabCredentialArgs(), gitLabEnvironment(host, token, remote.CAFile))
	if err != nil {
		if errors.Is(err, ErrNotSent) {
			return "", ErrNotSent
		}
		if errors.Is(err, ErrPushRefused) {
			return "", ErrPushRefused
		}
		return "", errors.New("GitLab branch push failed")
	}
	return previous, nil
}

// gitLabCredentialArgs disables hooks and redirects, keeps TLS verification on,
// and installs a helper that gives the token only to the HTTPS host named in
// FACTORY_GITLAB_HOST. Git sends host with its port, as configured.
func gitLabCredentialArgs() []string {
	helper := `!f() { p=; h=; while IFS='=' read -r k v; do case $k in protocol) p=$v;; host) h=$v;; esac; done; [ "$p" = 'https' ] && [ -n "$` + gitLabHostEnv + `" ] && [ "$h" = "$` + gitLabHostEnv + `" ] || exit 0; printf 'username=oauth2\npassword=%s\n' "$` + gitLabTokenEnv + `"; }; f`
	return []string{"-c", "core.hooksPath=/dev/null", "-c", "push.gpgSign=false", "-c", "http.followRedirects=false", "-c", "http.sslVerify=true", "-c", "credential.helper=", "-c", "credential.helper=" + helper}
}

func gitLabEnvironment(host, token, caFile string) []string {
	env := []string{gitLabTokenEnv + "=" + token, gitLabHostEnv + "=" + host}
	if caFile != "" {
		env = append(env, "GIT_SSL_CAINFO="+caFile)
	}
	return env
}

// MatchesGitLabRepository reports whether raw is the project at repository on
// the GitLab server at baseURL, as an HTTPS URL on the same origin or an SSH
// git@host:path address on the same host name.
func MatchesGitLabRepository(raw, baseURL, repository string) bool {
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" {
		return false
	}
	var candidate string
	if prefix := "git@" + base.Hostname() + ":"; strings.HasPrefix(raw, prefix) {
		candidate = strings.TrimPrefix(raw, prefix)
	} else {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "https" || parsed.Host != base.Host || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
			return false
		}
		candidate = strings.TrimPrefix(parsed.EscapedPath(), "/")
	}
	if strings.Contains(candidate, "%") || strings.HasSuffix(candidate, "/") {
		return false
	}
	candidate = strings.TrimSuffix(candidate, ".git")
	return candidate == repository && restjobs.ValidGitLabProjectPath(candidate)
}

// gitLabHost returns the host (with any port) of a GitLab base URL, which must
// be a bare HTTPS origin such as https://gitlab.example.com.
func gitLabHost(baseURL string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawPath != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || baseURL != "https://"+parsed.Host {
		return "", errors.New("GitLab base URL must be an HTTPS origin")
	}
	return parsed.Host, nil
}
