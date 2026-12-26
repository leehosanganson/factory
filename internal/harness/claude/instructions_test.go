package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

// runForInstructions runs a stand-in for Claude Code and returns the text it was given as project instructions, "" for
// none. The stand-in reads the file itself, as Claude Code does.
func runForInstructions(t *testing.T, task harness.Task) string {
	t.Helper()
	exe, log := fakeClaude(t, `while [ $# -gt 0 ]; do
  if [ "$1" = --append-system-prompt-file ]; then cat "$2" > "$0.instructions" || exit 1; fi
  shift
done
echo ok
`)
	task.Prompt, task.ReplyLimit = "the task", 64
	if _, err := (Runner{Executable: exe}).Run(context.Background(), task); err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if got := read(t, log+".stdin"); got != "the task" {
		t.Fatalf("task on stdin = %q", got)
	}
	data, err := os.ReadFile(exe + ".instructions")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestTicketRunFollowsTheProjectsInstructions(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "host-file")
	mustWriteFile(t, outside, "HOST-SECRET")
	link := func(target string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}
	}
	text := func(s string) func(*testing.T, string) {
		return func(t *testing.T, path string) { mustWriteFile(t, path, s) }
	}
	for _, tc := range []struct {
		name          string
		files         map[string]func(*testing.T, string)
		want, without string
	}{
		{name: "neither file"},
		{name: "CLAUDE.md wins", files: map[string]func(*testing.T, string){"CLAUDE.md": text("Use tabs."), "AGENTS.md": text("Use spaces.")}, want: "Use tabs.", without: "Use spaces."},
		{name: "AGENTS.md alone", files: map[string]func(*testing.T, string){"AGENTS.md": text("Use spaces.")}, want: "Use spaces."},
		{name: "import is not expanded", files: map[string]func(*testing.T, string){"CLAUDE.md": text("See @AGENTS.md"), "AGENTS.md": text("Use spaces.")}, want: "See @AGENTS.md", without: "Use spaces."},
		{name: "link inside the project", files: map[string]func(*testing.T, string){"CLAUDE.md": link("AGENTS.md"), "AGENTS.md": text("Use spaces.")}, want: "Use spaces."},
		{name: "link out of the project", files: map[string]func(*testing.T, string){"CLAUDE.md": link(outside), "AGENTS.md": link(outside)}},
		{name: "unusable CLAUDE.md", files: map[string]func(*testing.T, string){"CLAUDE.md": link(outside), "AGENTS.md": text("Use spaces.")}, want: "Use spaces.", without: "HOST-SECRET"},
		{name: "pipe and folder", files: map[string]func(*testing.T, string){
			"CLAUDE.md": func(t *testing.T, path string) {
				if err := syscall.Mkfifo(path, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			"AGENTS.md": func(t *testing.T, path string) { mustWriteFile(t, filepath.Join(path, "x"), "x") },
		}},
		{name: "empty", files: map[string]func(*testing.T, string){"CLAUDE.md": text(" \n")}},
		{name: "project settings", files: map[string]func(*testing.T, string){".claude/CLAUDE.md": text("x"), ".claude/settings.json": text("{}"), ".mcp.json": text("{}")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			for name, make := range tc.files {
				make(t, filepath.Join(work, name))
			}
			got := runForInstructions(t, harness.Task{WorkDir: work, StateDir: t.TempDir()})
			if tc.want == "" && got != "" {
				t.Fatalf("instructions = %q, want none", got)
			}
			if !strings.Contains(got, tc.want) || tc.without != "" && strings.Contains(got, tc.without) {
				t.Fatalf("instructions = %q, want %q and not %q", got, tc.want, tc.without)
			}
		})
	}
}

func TestLongProjectInstructionsAreCutAndSaySo(t *testing.T) {
	work := t.TempDir()
	mustWriteFile(t, filepath.Join(work, "CLAUDE.md"), "START "+strings.Repeat("é", maxInstructionsBytes)+" END")
	got := runForInstructions(t, harness.Task{WorkDir: work, StateDir: t.TempDir()})
	if !strings.Contains(got, "START") || strings.Contains(got, " END") || !strings.Contains(got, "CLAUDE.md is longer than this") {
		t.Fatalf("long instructions of %d bytes were not cut with a note", len(got))
	}
	if len(got) > maxInstructionsBytes+1024 {
		t.Fatalf("instructions are %d bytes", len(got))
	}
}

func TestResumedRunGetsTheCurrentInstructionsWithoutFollowingAPlantedLink(t *testing.T) {
	work, state := t.TempDir(), t.TempDir()
	mustWriteFile(t, filepath.Join(work, "CLAUDE.md"), "Old rule.")
	runForInstructions(t, harness.Task{WorkDir: work, StateDir: state})

	host := filepath.Join(t.TempDir(), "host-file")
	mustWriteFile(t, host, "HOST")
	planted := filepath.Join(state, instructionsFile)
	if err := os.Remove(planted); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(host, planted); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(work, "CLAUDE.md"), "New rule.")
	got := runForInstructions(t, harness.Task{WorkDir: work, StateDir: state, Resume: true})
	if !strings.Contains(got, "New rule.") || readFile(t, host) != "HOST" {
		t.Fatalf("instructions = %q, host file = %q", got, readFile(t, host))
	}
}

func TestRunGoesOnWhenInstructionsCannotBeWritten(t *testing.T) {
	work, state := t.TempDir(), t.TempDir()
	mustWriteFile(t, filepath.Join(work, "CLAUDE.md"), "Use tabs.")
	mustWriteFile(t, filepath.Join(state, instructionsFile, "in-the-way"), "x")
	if got := runForInstructions(t, harness.Task{WorkDir: work, StateDir: state}); got != "" {
		t.Fatalf("instructions = %q, want none", got)
	}
}

func TestTextOnlyReplyGetsNoProjectInstructions(t *testing.T) {
	work := t.TempDir()
	mustWriteFile(t, filepath.Join(work, "CLAUDE.md"), "Use tabs.")
	if got := runForInstructions(t, harness.Task{WorkDir: work, TextOnly: true}); got != "" {
		t.Fatalf("instructions = %q, want none", got)
	}
	if entries, _ := os.ReadDir(work); len(entries) != 1 {
		t.Fatalf("the reply left files in its folder: %v", entries)
	}
}
