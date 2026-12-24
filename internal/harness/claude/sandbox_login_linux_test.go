//go:build linux

package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
)

// TestSandboxedRunNeverReadsOrCopiesTheWorkersLogin runs the real Claude runner inside the host sandbox with a shell
// stand-in for Claude Code. The Worker's CLAUDE_CONFIG_DIR holds a made-up sign-in file, as in production.
func TestSandboxedRunNeverReadsOrCopiesTheWorkersLogin(t *testing.T) {
	sb, err := hostsandbox.Open(context.Background(), hostsandbox.Config{Home: t.TempDir()})
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	worker := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	login := filepath.Join(worker, ".credentials.json")
	mustWriteFile(t, login, fakeLogin)

	root := t.TempDir()
	exe := filepath.Join(root, "claude")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
IFS= read -r prompt
printf 'config:%s\n' "$CLAUDE_CONFIG_DIR"
if cat "$WORKER_LOGIN" 2>/dev/null; then echo LEAK; fi
`), 0o700); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	runner := Runner{Executable: exe, Sandbox: sb, ExtraEnv: []string{"WORKER_LOGIN=" + login}}
	reply, err := runner.Run(context.Background(), harness.Task{WorkDir: root, StateDir: state, Prompt: "hi\n", ReplyLimit: 4096})
	if err != nil {
		t.Fatalf("sandboxed Claude stand-in failed: %v", err)
	}
	if want := "config:" + filepath.Join(state, "claude-config"); !strings.Contains(reply.Text, want) {
		t.Fatalf("sandboxed run did not use its own config folder: %q", reply.Text)
	}
	if strings.Contains(reply.Text, "LEAK") || strings.Contains(reply.Text, "FAKE-LOGIN-TOKEN") {
		t.Fatalf("sandboxed run read the Worker's login: %q", reply.Text)
	}
	if n := filesContaining(t, state, "FAKE-LOGIN-TOKEN"); n != 0 {
		t.Fatalf("%d file(s) under the Thread state hold the Worker's login", n)
	}
	if got := readFile(t, login); got != fakeLogin {
		t.Fatalf("the Worker's login changed during a run: %q", got)
	}
}

// TestSandboxedResumeWithoutAFolderSessionIsUnavailable covers a Thread whose session started before the sandbox was
// turned on. Its transcript is in the Worker's own folder, so resume must end as an unavailable session.
func TestSandboxedResumeWithoutAFolderSessionIsUnavailable(t *testing.T) {
	sb, err := hostsandbox.Open(context.Background(), hostsandbox.Config{Home: t.TempDir()})
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	root := t.TempDir()
	exe := filepath.Join(root, "claude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho ran\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	const id = "11111111-1111-4111-8111-111111111111"
	mustWriteFile(t, filepath.Join(state, sessionFile), id+"\n")
	runner := Runner{Executable: exe, Sandbox: sb}
	_, err = runner.Run(context.Background(), harness.Task{WorkDir: root, StateDir: state, Prompt: "hi\n", Resume: true, ReplyLimit: 4096})
	if !errors.Is(err, harness.ErrSessionUnavailable) {
		t.Fatalf("resume without a sandbox folder session = %v, want session unavailable", err)
	}
}
