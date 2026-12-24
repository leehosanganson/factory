package pi

import (
	"slices"
	"testing"
)

func TestLoginPathsAreOnlyPiLoginAndServers(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "/srv/worker/pi")
	got := loginPaths()
	if !slices.Equal(got, []string{"/srv/worker/pi/auth.json", "/srv/worker/pi/models.json"}) {
		t.Fatalf("loginPaths() = %v, want only the sign-in file and the list of AI servers", got)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "")
	if got := loginPaths(); got != nil {
		t.Fatalf("loginPaths() = %v without PI_CODING_AGENT_DIR, want nothing (the operator's ~/.pi is never mounted)", got)
	}
}
