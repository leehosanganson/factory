//go:build e2efake

package restprovider

import "testing"

// The e2efake build must send every GitHub call to the fake and nowhere else.
func TestE2EFakeBuildUsesOnlyTheFakeOrigin(t *testing.T) {
	const fake = "http://github-fake:8080"
	if GitHubAPIOrigin != fake || GitHubWebOrigin != fake {
		t.Fatalf("origins = %q, %q; want %q", GitHubAPIOrigin, GitHubWebOrigin, fake)
	}
	if err := validateProviderURL(fake); err != nil {
		t.Fatalf("fake API origin rejected: %v", err)
	}
	if githubWebProtocol != "http" || githubWebHost != "github-fake:8080" {
		t.Fatalf("credential helper endpoint = %s://%s, want the fake", githubWebProtocol, githubWebHost)
	}
	if !MatchesGitHubRepository(fake+"/owner/repo.git", "owner/repo") {
		t.Fatal("e2efake build rejected its own fake remote")
	}
}
