//go:build !e2efake

package restprovider

import (
	"strings"
	"testing"
)

// The default build must talk only to GitHub itself. This guards against an
// override leaking into a production build.
func TestDefaultBuildUsesOnlyGitHubOrigins(t *testing.T) {
	if GitHubAPIOrigin != "https://api.github.com" {
		t.Fatalf("GitHubAPIOrigin = %q, want https://api.github.com", GitHubAPIOrigin)
	}
	if GitHubWebOrigin != "https://github.com" {
		t.Fatalf("GitHubWebOrigin = %q, want https://github.com", GitHubWebOrigin)
	}
	if githubWebProtocol != "https" || githubWebHost != "github.com" {
		t.Fatalf("credential helper endpoint = %s://%s, want https://github.com", githubWebProtocol, githubWebHost)
	}
	if err := validateProviderURL("http://github-fake:8080"); err == nil {
		t.Fatal("default build accepted a non-GitHub API origin")
	}
	if MatchesGitHubRepository("http://github-fake:8080/owner/repo.git", "owner/repo") {
		t.Fatal("default build matched a non-GitHub remote")
	}
	if !MatchesGitHubRepository("https://github.com/owner/repo.git", "owner/repo") {
		t.Fatal("default build rejected its own GitHub remote")
	}
	args := strings.Join(gitCredentialArgs(), " ")
	if !strings.Contains(args, "= 'https' ]") || !strings.Contains(args, "= 'github.com' ]") {
		t.Fatalf("credential helper is not scoped to https://github.com: %s", args)
	}
}
