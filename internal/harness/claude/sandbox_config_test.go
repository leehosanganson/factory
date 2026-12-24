package claude

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxConfigSeedsOnlyTheWorkersLogin(t *testing.T) {
	worker := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	mustWriteFile(t, filepath.Join(worker, ".credentials.json"), "LOGIN-A\n")
	mustWriteFile(t, filepath.Join(worker, "sessions", "other-thread.jsonl"), "OTHER-THREAD\n")
	state := t.TempDir()
	dir, err := sandboxConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(state, "claude-config") {
		t.Fatalf("config folder = %q, want the Thread's own folder", dir)
	}
	if got := readFile(t, filepath.Join(dir, ".credentials.json")); got != "LOGIN-A\n" {
		t.Fatalf("seeded login = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "sessions")); err == nil {
		t.Fatal("another Claude Thread's sessions were copied into this Thread's folder")
	}
}

func TestSandboxConfigReplacesLinksTheAgentLeft(t *testing.T) {
	worker := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	mustWriteFile(t, filepath.Join(worker, ".credentials.json"), "LOGIN-A\n")
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	mustWriteFile(t, secret, "HOST-SECRET\n")
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "claude-config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(state, "claude-config", ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := sandboxConfig(state); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(state, "claude-config", ".credentials.json")); got != "LOGIN-A\n" {
		t.Fatalf("login after a planted link = %q", got)
	}
	if got := readFile(t, secret); got != "HOST-SECRET\n" {
		t.Fatalf("seeding followed a link the agent left: host file now %q", got)
	}

	if err := os.RemoveAll(filepath.Join(state, "claude-config")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(state, "claude-config")); err != nil {
		t.Fatal(err)
	}
	if _, err := sandboxConfig(state); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, ".credentials.json")); err == nil {
		t.Fatal("a planted config folder link was written through")
	}
}

func TestSaveSandboxLoginCopiesRefreshBackOnlyFromARegularFile(t *testing.T) {
	worker := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	mustWriteFile(t, filepath.Join(worker, ".credentials.json"), "LOGIN-A\n")
	state := t.TempDir()
	dir, err := sandboxConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(dir, ".credentials.json"), "REFRESHED\n")
	if err := saveSandboxLogin(state); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(worker, ".credentials.json")); got != "REFRESHED\n" {
		t.Fatalf("refreshed login was not saved: %q", got)
	}

	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	mustWriteFile(t, secret, "HOST-SECRET\n")
	if err := os.Remove(filepath.Join(dir, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
	if err := saveSandboxLogin(state); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(worker, ".credentials.json")); got != "REFRESHED\n" {
		t.Fatalf("a link the agent left was copied into the Worker's login: %q", got)
	}
}

func TestWorkerLoginFileIsEmptyWithoutConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got := workerLoginFile(); got != "" {
		t.Fatalf("workerLoginFile() = %q without CLAUDE_CONFIG_DIR", got)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
