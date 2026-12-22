package restjobs

import (
	"os"
	"strings"
	"testing"
)

// The dashboard shows plain words for this limitation by its exact text, so its copy must match.
func TestSandboxUnavailableMatchesDashboard(t *testing.T) {
	if !ValidVerificationLimitations([]string{LimitationAgentNotVerdict, LimitationNoProjectChecksFound, LimitationSandboxUnavailable}) {
		t.Fatal("the sandbox limitation should be known")
	}
	source, err := os.ReadFile("../../frontend/src/limitation-words.ts")
	if err != nil {
		t.Fatalf("read dashboard source: %v", err)
	}
	want := "const sandboxUnavailableLimitation = '" + LimitationSandboxUnavailable + "';"
	if !strings.Contains(string(source), want) {
		t.Fatalf("frontend/src/limitation-words.ts must declare %s", want)
	}
}
