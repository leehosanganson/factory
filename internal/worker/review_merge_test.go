package restworker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewMergeCommandFailure(t *testing.T) {
	source := t.TempDir()
	nestedGit(t, source, "init", "-b", "main")
	nestedGit(t, source, "commit", "--allow-empty", "-m", "start")
	nestedWrite(t, filepath.Join(source, "project"), "new\n")
	nestedGit(t, source, "add", "project")
	nestedGit(t, source, "commit", "-m", "advance")
	base := nestedGit(t, source, "rev-parse", "HEAD")

	// Fail after Git writes MERGE_HEAD but without any conflicted files.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, refuse, exit string }{
		{"fatal", `""`, "2"},
		{"no conflicts", `""`, "1"},
		{"failed read", `*" diff --name-only "*`, "1"},
		{"abort refused", `*" merge --abort "*`, "2"},
		{"cleanup refused", `*" merge --abort "*|*" reset --merge "*`, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkout := t.TempDir()
			nestedGit(t, source, "clone", source, checkout)
			nestedGit(t, checkout, "switch", "--detach", "HEAD^")
			bin := t.TempDir()
			nestedWrite(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
case " $* " in %s) exit 2;; esac
"%s" "$@" || exit $?
case " $* " in *" merge --no-ff "*) exit %s;; esac
`, tc.refuse, git, tc.exit))
			path := os.Getenv("PATH")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
			begin := func() (bool, string, error) {
				return BeginReviewMerge(t.Context(), checkout, source, base, "Test", "test@example.invalid")
			}
			for attempt := 1; attempt <= 2; attempt++ {
				if _, _, err := begin(); err == nil {
					t.Fatalf("accepted failed merge on attempt %d", attempt)
				}
			}
			if got := nestedGit(t, checkout, "status", "--porcelain"); tc.name != "cleanup refused" && got != "" {
				t.Fatalf("failed merge left changes: %s", got)
			}
			t.Setenv("PATH", path)
			if active, file, err := begin(); !active || file != "" || err != nil {
				t.Fatalf("retry: %v %q %v", active, file, err)
			}
		})
	}
}

func TestReviewMerge(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprintf("conflict=%v", conflict), func(t *testing.T) {
			source, dir := t.TempDir(), t.TempDir()
			git := func(args ...string) string { return nestedGit(t, source, args...) }
			write := func(path, text string) { nestedWrite(t, filepath.Join(source, path), text) }
			save := func() string { git("add", "."); git("commit", "-m", "change"); return git("rev-parse", "HEAD") }
			git("init", "-b", "main")
			write("map.ts", "start\n")
			write("README.md", "Example\n=======\n")
			save()
			git("switch", "-c", "ticket")
			write("map.ts", "ticket\n")
			for i := 1; i < 8; i++ {
				write(fmt.Sprintf("ticket%d", i), "edit")
			}
			head := save()
			git("clone", "--depth=1", "file://"+source, dir)
			git("switch", "main")
			for i := range 61 {
				write(fmt.Sprintf("project%d", i), "project")
			}
			if conflict {
				write("map.ts", "project\n")
			}
			base := save()
			git("switch", "ticket")
			begin := func() (bool, string, error) {
				return BeginReviewMerge(t.Context(), dir, source, base, "Test", "test@example.invalid")
			}
			finish := func() (string, error) {
				return FinishReviewMerge(t.Context(), dir, base, "Test", "test@example.invalid", "Update review")
			}
			active, file, err := begin()
			if !active || err != nil || conflict != (file == "map.ts") {
				t.Fatalf("start %v %q %v", active, file, err)
			}
			if conflict {
				if _, err := finish(); err == nil {
					t.Fatal("published markers")
				}
				path := filepath.Join(dir, "map.ts")
				partial := "progress\n<<<<<<< HEAD\nticket\n=======\nproject\n>>>>>>> main\n"
				nestedWrite(t, path, partial)
				if active, file, err := begin(); !active || file != "map.ts" || err != nil {
					t.Fatalf("resume %v %q %v", active, file, err)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != partial {
					t.Fatalf("lost pending edits: %q %v", got, err)
				}
				draft := strings.Repeat("x", 150)
				nestedWrite(t, filepath.Join(dir, draft), "draft")
				git("switch", "main")
				write("later", "newer")
				base = save()
				git("switch", "ticket")
				if active, file, err := begin(); !active || file != "map.ts" || err != nil {
					t.Fatalf("restart %v %q %v", active, file, err)
				}
				copyRef := nestedGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/factory/review-copies")
				if copyRef == "" || nestedGit(t, dir, "show", copyRef+":map.ts") != strings.TrimSpace(partial) || nestedGit(t, dir, "show", copyRef+":"+draft) != "draft" {
					t.Fatal("lost partial conflict resolution")
				}
				if nestedGit(t, dir, "rev-list", "--all", "--not", head, base) == "" {
					t.Fatal("ticket cleanup cannot see the unsent copy")
				}
				nestedWrite(t, filepath.Join(dir, "map.ts"), "project\nticket\n")
			}
			tip, err := finish()
			if err != nil {
				t.Fatal(err)
			}
			if got := nestedGit(t, dir, "rev-list", "--parents", "-1", "HEAD"); got != tip+" "+head+" "+base {
				t.Fatal(got)
			}
			if got := nestedGit(t, dir, "diff", "--name-only", base+"...HEAD"); len(strings.Fields(got)) != 8 || strings.Contains(got, "project") {
				t.Fatal(got)
			}
			if active, _, err := begin(); active || err != nil || nestedGit(t, dir, "rev-parse", "HEAD") != tip {
				t.Fatal("repeat", err)
			}
		})
	}
}
