package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func TestResumeWithoutUsableTranscriptWrapsSessionUnavailable(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"missing":   {},
		"empty":     {"thread_thread.jsonl": ""},
		"ambiguous": {"a_thread.jsonl": "{}\n", "b_thread.jsonl": "{}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			for file, content := range files {
				if err := os.WriteFile(filepath.Join(state, file), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := (Runner{Executable: filepath.Join(state, "never-run")}).Run(context.Background(), harness.Task{WorkDir: state, StateDir: state, Resume: true})
			if !errors.Is(err, harness.ErrSessionUnavailable) {
				t.Fatalf("err=%v, want wrapped harness.ErrSessionUnavailable", err)
			}
		})
	}
}

func TestFreshPiRunRemovesStaleTranscriptsOnly(t *testing.T) {
	state := t.TempDir()
	work := t.TempDir()
	exe := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > args.txt\ncat >/dev/null\nprintf done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"old_thread.jsonl", "stale_thread.jsonl"} {
		if err := os.WriteFile(filepath.Join(state, file), []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(state, "dir_thread.jsonl"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "notes.jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: work, StateDir: state, Prompt: "start over"}); err != nil {
		t.Fatalf("fresh run err=%v", err)
	}
	args, err := os.ReadFile(filepath.Join(work, "args.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(strings.TrimSpace(string(args)), "\n"), "--session-id") {
		t.Fatalf("fresh run args=%q, want --session-id", args)
	}
	for _, gone := range []string{"old_thread.jsonl", "stale_thread.jsonl"} {
		if _, err := os.Lstat(filepath.Join(state, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s survived the fresh run: %v", gone, err)
		}
	}
	for _, kept := range []string{"dir_thread.jsonl", "notes.jsonl"} {
		if _, err := os.Lstat(filepath.Join(state, kept)); err != nil {
			t.Fatalf("%s was removed: %v", kept, err)
		}
	}
}
