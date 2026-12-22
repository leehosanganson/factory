package restjobs

import (
	"os"
	"strings"
	"testing"
)

// The dashboard shows plain words for these limitations by their exact text, so its copies must match.
func TestSandboxLimitationsMatchDashboard(t *testing.T) {
	for _, limitation := range []string{LimitationAgentNotVerdict, LimitationNoProjectChecksFound, LimitationSandboxUnavailable, LimitationStoppedWorkNotKept, LimitationNotePausedWorkNotKept} {
		if !ValidVerificationLimitations([]string{limitation}) {
			t.Fatalf("the sandbox limitation %q should be known", limitation)
		}
	}
	source, err := os.ReadFile("../../frontend/src/limitation-words.ts")
	if err != nil {
		t.Fatalf("read dashboard source: %v", err)
	}
	for name, text := range map[string]string{"sandboxUnavailableLimitation": LimitationSandboxUnavailable, "stoppedWorkNotKeptLimitation": LimitationStoppedWorkNotKept, "notePausedWorkNotKeptLimitation": LimitationNotePausedWorkNotKept} {
		want := "const " + name + " = '" + text + "';"
		if !strings.Contains(string(source), want) {
			t.Errorf("frontend/src/limitation-words.ts must declare %s", want)
		}
	}
}
