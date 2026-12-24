package pi

import "testing"

func TestLoginPathsIsOnlyPiAuthFile(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "/srv/worker/pi")
	got := loginPaths()
	if len(got) != 1 || got[0] != "/srv/worker/pi/auth.json" {
		t.Fatalf("loginPaths() = %v, want only the sign-in file", got)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "")
	if got := loginPaths(); got != nil {
		t.Fatalf("loginPaths() = %v without PI_CODING_AGENT_DIR, want nothing (the operator's ~/.pi is never mounted)", got)
	}
}
