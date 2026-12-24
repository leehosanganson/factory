package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLogin is a made-up sign-in file. It stands in for the Worker's Claude Code login.
const fakeLogin = `{"claudeAiOauth":{"accessToken":"FAKE-LOGIN-TOKEN"}}`

func TestSandboxConfigIsEmptyAndNeverCopiesTheLogin(t *testing.T) {
	worker := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	mustWriteFile(t, filepath.Join(worker, ".credentials.json"), fakeLogin)
	state := t.TempDir()

	dir, err := sandboxConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(state, "claude-config"); dir != want {
		t.Fatalf("config folder = %q, want %q", dir, want)
	}
	if _, err := os.Stat(filepath.Join(dir, ".credentials.json")); err == nil {
		t.Fatal("a sign-in file was seeded into the sandboxed config folder")
	}
	if n := filesContaining(t, state, "FAKE-LOGIN-TOKEN"); n != 0 {
		t.Fatalf("%d file(s) under the Thread state contain the Worker's login", n)
	}
	if got := readFile(t, filepath.Join(worker, ".credentials.json")); got != fakeLogin {
		t.Fatalf("the Worker's login changed: %q", got)
	}
}

func TestSandboxConfigRemovesLinksAndOldLoginCopies(t *testing.T) {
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
	if _, err := os.Lstat(filepath.Join(state, "claude-config", ".credentials.json")); err == nil {
		t.Fatal("a link the agent left for the sign-in file was kept")
	}
	if got := readFile(t, secret); got != "HOST-SECRET\n" {
		t.Fatalf("cleanup followed a link the agent left: host file now %q", got)
	}

	if err := os.RemoveAll(filepath.Join(state, "claude-config")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(state, "claude-config")); err != nil {
		t.Fatal(err)
	}
	dir, err := sandboxConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		t.Fatalf("config folder is not a real folder after a planted link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, ".credentials.json")); err == nil {
		t.Fatal("a planted config folder link was written through")
	}
}

func TestSandboxedSessionIsFoundOnlyInTheSandboxFolder(t *testing.T) {
	dir := t.TempDir()
	const id = "11111111-1111-4111-8111-111111111111"
	if sandboxedSessionExists(dir, id) {
		t.Fatal("a session was found in an empty folder")
	}
	mustWriteFile(t, filepath.Join(dir, "projects", "-work", id+".jsonl"), "{}\n")
	if !sandboxedSessionExists(dir, id) {
		t.Fatal("a session kept under projects was not found")
	}
	if sandboxedSessionExists(dir, "22222222-2222-4222-8222-222222222222") {
		t.Fatal("an unrelated session ID matched")
	}
}

func TestSandboxedCredentialsIgnoreTheLoginFile(t *testing.T) {
	worker := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	mustWriteFile(t, filepath.Join(worker, ".credentials.json"), fakeLogin)
	if CredentialsReady(true) {
		t.Fatal("a sandboxed Claude counted the sign-in file as ready")
	}
	if !CredentialsReady(false) {
		t.Fatal("an unsandboxed Claude did not count the sign-in file")
	}
	t.Setenv("ANTHROPIC_API_KEY", "key")
	if !CredentialsReady(true) {
		t.Fatal("a sandboxed Claude with an API key in the environment is not ready")
	}
}

func filesContaining(t *testing.T, root, needle string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), needle) {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func mustWriteFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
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
