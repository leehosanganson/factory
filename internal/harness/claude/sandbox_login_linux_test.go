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
	// Not in /tmp: the sandbox has its own /tmp, which would hide the folder by itself.
	worker, err := os.MkdirTemp("/var/tmp", "factory-claude-login-")
	if err != nil {
		t.Skipf("no /var/tmp folder for the fixture: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(worker) })
	t.Setenv("CLAUDE_CONFIG_DIR", worker)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	login := filepath.Join(worker, ".credentials.json")
	mustWriteFile(t, login, fakeLogin)

	root := t.TempDir()
	exe := filepath.Join(root, "claude")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
IFS= read -r prompt
if cat "$WORKER_LOGIN" >/dev/null 2>&1; then login=LEAK-FAKE-LOGIN-TOKEN; fi
printf '{"type":"result","result":"config:%s %s"}\n' "$CLAUDE_CONFIG_DIR" "$login"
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
	// The same program without the sandbox does read the file, so the clean run above is the sandbox's doing.
	runner.Sandbox = nil
	reply, err = runner.Run(context.Background(), harness.Task{WorkDir: root, StateDir: t.TempDir(), Prompt: "hi\n", ReplyLimit: 4096})
	if err != nil || !strings.Contains(reply.Text, "FAKE-LOGIN-TOKEN") {
		t.Fatalf("the run without the sandbox did not read the login: %q %v", reply.Text, err)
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

func TestSandboxedRunCanReadTheProjectsInstructions(t *testing.T) {
	sb, err := hostsandbox.Open(context.Background(), hostsandbox.Config{Home: t.TempDir()})
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	exe := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
while [ $# -gt 0 ]; do
  if [ "$1" = --append-system-prompt-file ]; then printf '{"type":"result","result":"%s"}\n' "$(tail -n 1 "$2")"; fi
  shift
done
`), 0o700); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	mustWriteFile(t, filepath.Join(work, "CLAUDE.md"), "Use tabs.")
	reply, err := Runner{Executable: exe, Sandbox: sb}.Run(context.Background(), harness.Task{WorkDir: work, StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 4096})
	if err != nil || !strings.Contains(reply.Text, "Use tabs.") {
		t.Fatalf("instructions seen in the sandbox = %q, %v", reply.Text, err)
	}
}
