//go:build linux

package pi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
)

// TestRunInsideHostSandboxCannotReadOutsideSecret runs the real Pi runner with a shell stand-in for Pi, inside the host
// sandbox. The stand-in tries to read a made-up secret outside the job and reports it if it can.
func TestRunInsideHostSandboxCannotReadOutsideSecret(t *testing.T) {
	secretDir, err := os.MkdirTemp("/var/tmp", "factory-pi-sandbox-")
	if err != nil {
		t.Skipf("no /var/tmp folder for the fixture: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(secretDir) })
	secret := filepath.Join(secretDir, "token")
	if err := os.WriteFile(secret, []byte("SECRET-TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sb, err := hostsandbox.Open(context.Background(), hostsandbox.Config{Home: t.TempDir()})
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	root := t.TempDir()
	exe := filepath.Join(root, "pi")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
IFS= read -r prompt
if cat "$SECRET_PATH" >/dev/null 2>&1; then prompt=LEAK; fi
printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"reply:%s"}]}}\n' "$prompt"
echo edited > "$PWD/result.txt"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Executable: exe, Sandbox: sb, ExtraEnv: []string{"SECRET_PATH=" + secret}}
	reply, err := runner.Run(context.Background(), harness.Task{WorkDir: root, StateDir: t.TempDir(), Prompt: "hello\n", ReplyLimit: 1024})
	if err != nil {
		t.Fatalf("sandboxed Pi stand-in failed: %v", err)
	}
	if strings.Contains(reply.Text, "LEAK") || strings.Contains(reply.Text, "SECRET-TOKEN") {
		t.Fatalf("sandboxed run read the outside secret: %q", reply.Text)
	}
	if !strings.Contains(reply.Text, "reply:hello") {
		t.Fatalf("sandboxed run did not reply: %q", reply.Text)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "result.txt")); string(got) != "edited\n" {
		t.Fatalf("edit inside the worktree did not reach the host: %q", got)
	}
}

// TestPiLoginIsReadableButNotWritableInsideTheSandbox checks that Pi's auth.json and models.json are mounted read-only,
// and nothing else of its folder. Pi cannot refresh a login from inside the sandbox; that is a known limit, and the files
// are never copied.
func TestPiLoginIsReadableButNotWritableInsideTheSandbox(t *testing.T) {
	sb, err := hostsandbox.Open(context.Background(), hostsandbox.Config{Home: t.TempDir()})
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	files := map[string]string{"auth.json": "FAKE-PI-LOGIN", "models.json": "FAKE-SERVER", "settings.json": "FAKE-SETTINGS"}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(agent, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	exe := filepath.Join(root, "pi")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
IFS= read -r prompt
printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"'
for file in auth models settings; do
	cat "$PI_FOLDER/$file.json" 2>/dev/null
	if [ -e "$PI_FOLDER/$file.json" ] && echo TAMPER > "$PI_FOLDER/$file.json" 2>/dev/null; then printf WRITABLE; fi
done
echo '"}]}}'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Executable: exe, Sandbox: sb, ExtraEnv: []string{"PI_FOLDER=" + agent}}
	reply, err := runner.Run(context.Background(), harness.Task{WorkDir: root, StateDir: t.TempDir(), Prompt: "hi\n", ReplyLimit: 4096})
	if err != nil {
		t.Fatalf("sandboxed Pi stand-in failed: %v", err)
	}
	if !strings.Contains(reply.Text, "FAKE-PI-LOGIN") || !strings.Contains(reply.Text, "FAKE-SERVER") {
		t.Fatalf("sandboxed Pi cannot read its own login and AI servers: %q", reply.Text)
	}
	if strings.Contains(reply.Text, "FAKE-SETTINGS") {
		t.Fatalf("sandboxed Pi can read its settings: %q", reply.Text)
	}
	if strings.Contains(reply.Text, "WRITABLE") {
		t.Fatalf("Pi's login is writable inside the sandbox: %q", reply.Text)
	}
	for name, content := range files {
		if got, _ := os.ReadFile(filepath.Join(agent, name)); string(got) != content {
			t.Fatalf("%s changed during a run: %q", name, got)
		}
	}
}
