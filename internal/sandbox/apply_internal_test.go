package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceStateKeepsTheOldStateWhenTheSwapFails(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "claude-session-id"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "state", "claude-session-id"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle := Bundle{Dir: source, Files: []File{{Path: "state/claude-session-id", Kind: KindState, Size: 4}}}
	swapFailed := errors.New("swap failed")
	renameState = func(from, to string) error {
		if strings.HasPrefix(filepath.Base(from), ".state-new-") {
			return swapFailed
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { renameState = os.Rename })
	if err := ReplaceState(bundle, stateDir); !errors.Is(err, swapFailed) {
		t.Fatalf("ReplaceState = %v, want the swap failure", err)
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "claude-session-id"))
	if err != nil || string(data) != "old\n" {
		t.Fatalf("state after a failed swap = %q, %v; want the old state", data, err)
	}
	siblings, err := os.ReadDir(filepath.Dir(stateDir))
	if err != nil || len(siblings) != 1 {
		t.Fatalf("temporary state left beside the state: %v, %v", siblings, err)
	}
}
