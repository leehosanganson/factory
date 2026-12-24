package harness

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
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

func TestReadAgentFileReadsOnlyARegularFileInsideTheFolder(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "host-file")
	if err := os.WriteFile(outside, []byte("HOST"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plain"), []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "folder-link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadAgentFile(dir, "plain", 4); err != nil || string(got) != "0123" {
		t.Fatalf("plain file = %q, %v, want its first 4 bytes", got, err)
	}
	for _, name := range []string{"link", "folder-link/host-file", "pipe", ".", "missing"} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if got, err := ReadAgentFile(dir, name, 1024); err == nil {
				t.Errorf("%s was read: %q", name, got)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("reading %s blocked", name)
		}
	}
}
