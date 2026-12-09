package restprovider

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The token helper answers only for GitHubWebOrigin, so a request for any
// other host or scheme gets no credential.
func TestCredentialHelperAnswersOnlyTheGitHubHTTPSEndpoint(t *testing.T) {
	const token = "credential-test-token-value"
	other := "http"
	if githubWebProtocol == "http" {
		other = "https"
	}
	cases := map[string]bool{
		"protocol=" + githubWebProtocol + "\nhost=" + githubWebHost + "\n\n":             true,
		"protocol=https\nhost=example.com\n\n":                                           false,
		"protocol=" + other + "\nhost=" + githubWebHost + "\n\n":                         false,
		"protocol=" + githubWebProtocol + "\nhost=" + githubWebHost + ".example.com\n\n": false,
	}
	for input, answered := range cases {
		cmd := exec.Command("git", append(gitCredentialArgs(), "credential", "fill")...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "FACTORY_GITHUB_TOKEN="+token, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		cmd.Stdin = strings.NewReader(input)
		output, _ := cmd.CombinedOutput()
		got := strings.Contains(string(output), "password="+token)
		if got != answered {
			t.Fatalf("input %q: helper answered=%v, want %v", input, got, answered)
		}
	}
}
