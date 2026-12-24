package harness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteStateFileDoesNotFollowALinkLeftInState(t *testing.T) {
	outside := t.TempDir()
	target := filepath.Join(outside, "host-file")
	if err := os.WriteFile(target, []byte("HOST\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	path := filepath.Join(state, "gemini-session-id")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := WriteStateFile(path, []byte("ses_123\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "HOST\n" {
		t.Fatalf("the host file behind the link changed: %q", got)
	}
	if got, _ := os.ReadFile(path); string(got) != "ses_123\n" {
		t.Fatalf("state file = %q", got)
	}
}
