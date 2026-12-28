package harness_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/claude"
	"github.com/leehosanganson/factory/internal/harness/pi"
)

func TestShellSteps(t *testing.T) {
	for _, cmd := range []string{"go test ./...", "npm test", "python -m pytest", "cargo test", "make test", "cd ui && npx playwright test", "pnpm exec vitest run", "./node_modules/.bin/jest"} {
		if harness.ToolStep(harness.StepRunning, cmd) != "testing" {
			t.Errorf("missed %q", cmd)
		}
	}
	for _, cmd := range []string{"echo go test", "cat pytest.py", "go build", "ls tests", "make testing"} {
		if harness.ToolStep(harness.StepRunning, cmd) != "running" {
			t.Errorf("matched %q", cmd)
		}
	}
}

func TestTaskEventOutput(t *testing.T) {
	for _, name := range []string{"claude", "pi"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, name)
			var runner harness.Runner = claude.Runner{Executable: exe}
			flags := "--output-format stream-json --verbose"
			events := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"private.txt"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./private"}}]}}`
			final := `{"type":"result","subtype":"success","result":"saved\nanswer"}`
			if name == "pi" {
				runner = pi.Runner{Executable: exe}
				flags = "--mode json"
				events = `{"type":"tool_execution_start","toolName":"read","args":{"path":"private.txt"}}
{"type":"tool_execution_end","toolName":"read","result":{}}
{"type":"tool_execution_start","toolName":"bash","args":{"command":"go test ./private"}}`
				final = `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"old"}]}}
{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"saved"},{"type":"text","text":"answer"}]}}`
			}
			for _, tc := range []struct {
				ending, want string
				fail         bool
			}{{final, "saved\nanswer", false}, {"", "", false}, {final, "", true}} {
				script := "#!/bin/sh\ncase \"$*\" in *'" + flags + "'*) ;; *) exit 5;; esac\nprintf '%03000000d\\n' 0\ncat <<'END'\nbroken\n" + events + "\nEND\n"
				script += "cat <<'END'\n" + tc.ending + "\nEND\n"
				if tc.fail {
					script += "exit 7\n"
				}
				if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				var steps []string
				var log strings.Builder
				reply, err := runner.Run(context.Background(), harness.Task{WorkDir: dir, StateDir: dir, ReplyLimit: 64, Log: &log, OnStep: func(code string) { steps = append(steps, code) }})
				if (err != nil) != tc.fail || reply.Text != tc.want || log.Len() != 0 || !slices.Equal(steps, []string{"reading", "thinking", "testing"}) {
					t.Fatalf("reply=%+v err=%v steps=%v log bytes=%d", reply, err, steps, log.Len())
				}
			}
		})
	}
}
