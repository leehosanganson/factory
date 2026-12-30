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
		{"failed read", `*" merge-tree "*`, "1"},
		{"abort refused", `*" merge --abort "*`, "2"},
		{"cleanup refused", `*" merge --abort "*|*" reset --merge "*`, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkout := t.TempDir()
			nestedGit(t, source, "clone", source, checkout)
			nestedGit(t, checkout, "switch", "--detach", "HEAD^")
			head := nestedGit(t, checkout, "rev-parse", "HEAD")
			bin := t.TempDir()
			nestedWrite(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
case " $* " in %s) exit 2;; esac
"%s" "$@" || exit $?
case " $* " in *" merge --no-ff "*) exit %s;; esac
`, tc.refuse, git, tc.exit))
			path := os.Getenv("PATH")
			t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
			begin := func() (*ReviewMerge, error) {
				if err := SettleReviewMerge(t.Context(), checkout, head, base, "Test", "test@example.invalid"); err != nil {
					return nil, err
				}
				return BeginReviewMerge(t.Context(), checkout, source, head, base, "Test", "test@example.invalid")
			}
			for attempt := 1; attempt <= 2; attempt++ {
				if _, err := begin(); err == nil {
					t.Fatalf("accepted failed merge on attempt %d", attempt)
				}
			}
			if got := nestedGit(t, checkout, "status", "--porcelain"); tc.name != "cleanup refused" && got != "" {
				t.Fatalf("failed merge left changes: %s", got)
			}
			t.Setenv("PATH", path)
			if active, err := begin(); active == nil || active.Conflict() != "" || err != nil {
				t.Fatalf("retry: %v %v", active, err)
			}
		})
	}
}

func TestSettleReviewMerge(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for name, action := range map[string]string{
		"late edit":    "echo changed > README.md",
		"failed read":  "exit 1",
		"move refused": "mv output gone",
	} {
		t.Run(name, func(t *testing.T) {
			dir := nestedWorktree(t)
			run := func(args ...string) { nestedGit(t, dir, args...) }
			nestedWrite(t, filepath.Join(dir, ".gitignore"), "output\n")
			run("add", ".")
			run("commit", "-m", "ignore output")
			run("switch", "--detach", "HEAD^")
			head, base := nestedGit(t, dir, "rev-parse", "HEAD"), nestedGit(t, dir, "rev-parse", "main")
			if _, err := BeginReviewMerge(t.Context(), dir, dir, head, base, "Test", "test@example.invalid"); err != nil {
				t.Fatal(err)
			}
			base = head // Force a restart.
			nestedWrite(t, filepath.Join(dir, "output"), "result")
			bin := t.TempDir()
			nestedWrite(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
"%s" "$@" || exit $?
case " $* " in *" ls-files --others "*) %s;; esac
`, git, action))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err == nil {
				t.Fatal("accepted incomplete cleanup")
			}
		})
	}
}

func TestReviewExposedOutput(t *testing.T) {
	for _, mode := range []string{"clean", "resolution", "retry", "staged", "new-work", "resolved-new-work", "committed-new-work"} {
		resolve := mode == "resolution" || mode == "staged" || mode == "resolved-new-work" || mode == "committed-new-work"
		t.Run(mode, func(t *testing.T) {
			source, dir := t.TempDir(), filepath.Join(t.TempDir(), "checkout")
			git := func(args ...string) string { return nestedGit(t, source, args...) }
			git("init", "-b", "main")
			const keep = "node_modules/\nbuild/cache\n"
			nestedWrite(t, filepath.Join(source, ".gitignore"), keep+"build/\n")
			git("add", ".")
			git("commit", "-m", "start")
			git("clone", source, dir)
			if resolve {
				nestedWrite(t, filepath.Join(dir, ".gitignore"), keep+"build/\nticket\n")
				nestedGit(t, dir, "commit", "-am", "ticket")
			}
			nestedWrite(t, filepath.Join(source, ".gitignore"), keep)
			nestedWrite(t, filepath.Join(source, "build", "checked"), "project")
			git("add", "build/checked")
			git("commit", "-am", "project")
			base := git("rev-parse", "HEAD")
			head := nestedGit(t, dir, "rev-parse", "HEAD")
			report := filepath.Join("build", strings.Repeat("x", 150))
			for _, file := range []string{report, "build/cache", "node_modules/lib/index.js"} {
				nestedWrite(t, filepath.Join(dir, file), "private")
			}
			var merge *ReviewMerge
			var err error
			for round := 0; ; round++ {
				merge, err = BeginReviewMerge(t.Context(), dir, source, head, base, "Test", "test@example.invalid")
				if err != nil || merge == nil || resolve != (merge.Conflict() == ".gitignore") {
					t.Fatal(merge, err)
				}
				if mode != "retry" || round > 0 {
					break
				}
				if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err != nil {
					t.Fatal(err)
				}
			}
			if resolve {
				nestedWrite(t, filepath.Join(dir, ".gitignore"), keep)
			}
			want := ".gitignore\nagent\nbuild/checked"
			if mode == "staged" {
				nestedGit(t, dir, "add", "-A")
			}
			if strings.HasSuffix(mode, "new-work") {
				nestedWrite(t, filepath.Join(dir, "build/source"), "new")
				want += "\nbuild/source"
			}
			nestedWrite(t, filepath.Join(dir, "agent"), "new")
			if mode == "committed-new-work" {
				nestedGit(t, dir, "add", "-A")
				nestedGit(t, dir, "commit", "-m", "check")
			}
			tree, err := merge.Freeze(t.Context(), dir, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tree.Commit(t.Context(), dir, "Test", "test@example.invalid", "merge"); err != nil {
				t.Fatal(err)
			}
			if got := nestedGit(t, dir, "ls-tree", "-r", "--name-only", "HEAD"); got != want {
				t.Errorf("published %q", got)
			}
			kept, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "review-output-*", report))
			if len(kept) != 1 || readText(t, kept[0]) != "private" {
				t.Fatal("missing report", kept)
			}
			for _, file := range []string{"build/cache", "node_modules/lib/index.js"} {
				if readText(t, filepath.Join(dir, file)) != "private" {
					t.Fatal(file)
				}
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
			begin := func() (*ReviewMerge, error) {
				return BeginReviewMerge(t.Context(), dir, source, head, base, "Test", "test@example.invalid")
			}
			merge, err := begin()
			finish := func() (string, error) {
				tree, err := merge.Freeze(t.Context(), dir, false)
				if err != nil {
					return "", err
				}
				return tree.Commit(t.Context(), dir, "Test", "test@example.invalid", "Update review")
			}

			if merge == nil || err != nil || conflict != (merge.Conflict() == "map.ts") {
				t.Fatalf("start %v %v", merge, err)
			}
			if conflict {
				if _, err := finish(); err == nil {
					t.Fatal("published markers")
				}
				nestedGit(t, dir, "add", "-A")
				if _, err := finish(); err == nil {
					t.Fatal("published staged markers")
				}
				path := filepath.Join(dir, "map.ts")
				partial := "progress\n<<<<<<< HEAD\nticket\n=======\nproject\n>>>>>>> main\n"
				nestedWrite(t, path, partial)
				draft := strings.Repeat("x", 150)
				nestedWrite(t, filepath.Join(dir, draft), "draft")
				git("switch", "main")
				write("later", "newer")
				base = save()
				git("switch", "ticket")
				if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err != nil {
					t.Fatal(err)
				}
				if merge, err = begin(); merge == nil || merge.Conflict() != "map.ts" || err != nil {
					t.Fatalf("restart %v %v", merge, err)
				}
				copyRef := nestedGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/factory/review-copies")
				if copyRef == "" || nestedGit(t, dir, "show", copyRef+":map.ts") != strings.TrimSpace(partial) || nestedGit(t, dir, "show", copyRef+":"+draft) != "draft" {
					t.Fatal("lost partial conflict resolution")
				}
				if nestedGit(t, dir, "rev-list", "--all", "--not", head, base) == "" {
					t.Fatal("ticket cleanup cannot see the unsent copy")
				}
				nestedWrite(t, filepath.Join(dir, "map.ts"), "project\nticket\n=======\n")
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
			if err := ReviewPublished(dir); err != nil {
				t.Fatal(err)
			}
			if active, err := begin(); active != nil || err != nil || nestedGit(t, dir, "rev-parse", "HEAD") != tip {
				t.Fatal("repeat", err)
			}
		})
	}
}
