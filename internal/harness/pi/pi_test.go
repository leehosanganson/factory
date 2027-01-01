package pi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"golang.org/x/sys/unix"
)

func TestRunReturnsBoundedReplyWithoutStderr(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "pi")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
 printf 'private diagnostic' >&2
 IFS= read -r prompt
 printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"%s%080d"}]}}' "$prompt" 0
 `), 0700); err != nil {
		t.Fatal(err)
	}
	reply, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: root, StateDir: root, Prompt: "--not-a-flag\n", ReplyLimit: 64})
	if err != nil || !reply.Truncated || len(reply.Text) > 64 || !strings.HasPrefix(reply.Text, "--not-a-flag") {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
}

// In JSON mode Pi ends with status 0 after a failed or shortened answer.
func TestRunReportsAFailedAnswer(t *testing.T) {
	const failed = `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"usage limit reached","content":[{"type":"text","text":"half"}]}}`
	const done = `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"done"}]}}`
	for name, tc := range map[string]struct{ output, reply, log string }{
		"failed":    {failed, "", "usage limit reached\n"},
		"aborted":   {`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted","content":[]}}`, "", "Request aborted\n"},
		"shortened": {`{"type":"message_end","message":{"role":"assistant","stopReason":"length","content":[{"type":"text","text":"half"}]}}`, "", "Response was truncated: the model reached its output token limit.\n"},
		"retried":   {failed + "\n" + done, "done", ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			exe := filepath.Join(root, "pi")
			if err := os.WriteFile(exe, []byte("#!/bin/sh\ncat <<'END'\n"+tc.output+"\nEND\n"), 0700); err != nil {
				t.Fatal(err)
			}
			var log strings.Builder
			reply, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: root, StateDir: root, ReplyLimit: 64, Log: &log})
			if (err != nil) != (tc.log != "") || reply.Text != tc.reply || log.String() != tc.log {
				t.Fatalf("reply=%+v err=%v log=%q", reply, err, log.String())
			}
		})
	}
}

func TestRunCancellationCleansUpToolProcesses(t *testing.T) {
	for _, mode := range []string{"separate-group", "slow-separate-group", "stubborn-group-member"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(root, "pi")
			script := fmt.Sprintf("#!/bin/sh\nexec '%s' -test.run=^TestPiProcessFixture$ -- %s\n", strings.ReplaceAll(self, "'", "'\\''"), mode)
			if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := (Runner{Executable: exe}).Run(ctx, harness.Task{WorkDir: root, StateDir: root})
				done <- err
			}()
			waitForFixture(t, "tool startup", func() bool {
				_, err := os.Stat(filepath.Join(root, "tool-ready"))
				return err == nil
			})
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Run returned %v, want context.Canceled", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Run did not return after cancellation")
			}
			if _, err := os.Stat(filepath.Join(root, "term-handled")); err != nil {
				t.Errorf("Pi fixture did not complete its SIGTERM handler: %v", err)
			}
			lock, err := os.Open(filepath.Join(root, "tool.lock"))
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			// The lock is released on exit even if the tool has not been reaped yet.
			waitForFixture(t, "tool exit", func() bool {
				err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
				if err != nil && !errors.Is(err, unix.EWOULDBLOCK) {
					t.Fatal(err)
				}
				return err == nil
			})
		})
	}
}

func waitForFixture(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestPiProcessFixture(t *testing.T) {
	if len(os.Args) != 4 || os.Args[2] != "--" {
		return
	}
	// Keep a fixture from leaking indefinitely if the regression test fails.
	time.AfterFunc(15*time.Second, func() { os.Exit(2) })
	mode := os.Args[3]
	if mode == "tool" {
		signal.Ignore(syscall.SIGTERM)
		lock, err := os.Create("tool.lock")
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("tool-ready", nil, 0600); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	defer signal.Stop(term)
	tool := exec.Command(os.Args[0], "-test.run=^TestPiProcessFixture$", "--", "tool")
	tool.Stdout = os.Stdout
	if mode != "stubborn-group-member" {
		tool.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := tool.Start(); err != nil {
		t.Fatal(err)
	}
	<-term
	if mode == "slow-separate-group" {
		// Model how long Pi waits for an MCP server that ignores SIGTERM before it kills it.
		time.Sleep(2500 * time.Millisecond)
	}
	if mode != "stubborn-group-member" {
		// Model Pi's print-mode cleanup of a tracked tool group.
		if err := syscall.Kill(-tool.Process.Pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		_ = tool.Wait()
	}
	if err := os.WriteFile("term-handled", nil, 0600); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

// setupFlags are the flags that leave out the agent setup of the Worker's owner.
var setupFlags = []string{"--no-extensions", "--no-skills", "--no-mcp", "--no-prompt-templates"}

// The project's own .pi never loads: --no-approve is what leaves it out.
func TestTicketRunUsesTheOwnersSetupWithoutTheProjects(t *testing.T) {
	root := t.TempDir()
	exe, log := filepath.Join(root, "pi"), filepath.Join(root, "args")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+log+"'\necho ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume=%v", resume), func(t *testing.T) {
			if resume {
				if err := os.WriteFile(filepath.Join(state, "1_thread.jsonl"), []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: root, StateDir: state, Prompt: "hi", ReplyLimit: 64, Resume: resume}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSpace(string(data)), "\n")
			if !slices.Contains(args, "--no-approve") || slices.Contains(args, "--session") != resume {
				t.Fatalf("args = %q", args)
			}
			for _, unwanted := range append([]string{"--approve"}, setupFlags...) {
				if slices.Contains(args, unwanted) {
					t.Errorf("args = %q, want no %s", args, unwanted)
				}
			}
		})
	}
}

func TestTextOnlyRunHasNoToolsSessionOrContextFiles(t *testing.T) {
	root := t.TempDir()
	exe, log := filepath.Join(root, "pi"), filepath.Join(root, "args")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+log+"'\necho ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	if _, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: state, Prompt: "hi", ReplyLimit: 64, TextOnly: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, want := range append([]string{"--no-tools", "--no-session", "--no-context-files"}, setupFlags...) {
		if !slices.Contains(args, want) {
			t.Fatalf("args = %q, missing %s", args, want)
		}
	}
	for _, unwanted := range []string{"--session-dir", "--session-id", "--session", "--no-approve"} {
		if slices.Contains(args, unwanted) {
			t.Fatalf("args = %q, want no %s", args, unwanted)
		}
	}
}

func TestRunReportsOnlyAUsedUpPlan(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		textOnly     bool
		want         error
	}{
		{"error message", `echo '{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"You have hit your ChatGPT usage limit (plus plan).","content":[{"type":"text","text":""}]}}'; exit 0`, false, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"error message with status 1", `echo '{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"You have hit your ChatGPT usage limit (plus plan).","content":[{"type":"text","text":""}]}}'; exit 1`, false, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"rejected key", `echo '{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"401 invalid api key","content":[{"type":"text","text":""}]}}'; exit 0`, false, errors.New("Pi did not complete successfully")},
		{"answer", `echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","errorMessage":"","content":[{"type":"text","text":"You have hit your ChatGPT usage limit (plus plan)."}]}}'; exit 1`, false, errors.New("Pi did not complete successfully")},
		{"tool output", `echo '{"type":"tool_execution_end","toolName":"bash","result":"insufficient_quota"}'; echo insufficient_quota >&2; exit 1`, false, errors.New("Pi did not complete successfully")},
		{"text only, stderr", `echo 'You have hit your ChatGPT usage limit (plus plan).' >&2; exit 1`, true, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"text only, answer", `echo 'You have hit your ChatGPT usage limit (plus plan).'; exit 1`, true, errors.New("Pi did not complete successfully")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			exe := filepath.Join(root, "pi")
			if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := Runner{Executable: exe}.Run(context.Background(), harness.Task{WorkDir: root, StateDir: root, ReplyLimit: 64, TextOnly: tc.textOnly})
			if err == nil || err.Error() != tc.want.Error() {
				t.Fatalf("Run = %v, want %v", err, tc.want)
			}
		})
	}
}
