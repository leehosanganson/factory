package restworker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	draftText  = "one\ndraft\nthree\nfour\nfive\nsix\nseven\n"
	mergedText = "one\ntwo\nthree\nfour\nfive\nsix\nproject\n"
)

func reviewTicket(t *testing.T, moved bool) (source, dir, head, base string) {
	t.Helper()
	source, dir = t.TempDir(), filepath.Join(t.TempDir(), "checkout")
	git := func(args ...string) string { return nestedGit(t, source, args...) }
	nestedGit(t, source, "init", "-b", "main")
	nestedWrite(t, filepath.Join(source, "list"), "one\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	git("add", ".")
	git("commit", "-m", "start")
	git("clone", source, dir)
	head = git("rev-parse", "HEAD")
	if moved {
		nestedWrite(t, filepath.Join(source, "list"), "one\ntwo\nthree\nfour\nfive\nsix\nproject\n")
		nestedWrite(t, filepath.Join(source, ".gitignore"), "output\n")
		git("add", ".")
		git("commit", "-m", "advance")
	}
	base = git("rev-parse", "HEAD")
	return
}

func readText(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestReviewKeepsUndeliveredEdits(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("moved=%v", moved), func(t *testing.T) {
			source, dir, head, base := reviewTicket(t, moved)
			nestedWrite(t, filepath.Join(dir, "list"), draftText)
			nestedWrite(t, filepath.Join(dir, "new"), "new")
			for round := range 3 {
				if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err != nil {
					t.Fatal(round, err)
				}
				active, file, err := BeginReviewMerge(t.Context(), dir, source, head, base, "Test", "test@example.invalid")
				if active || file != "" || err != nil {
					t.Fatal(round, active, file, err)
				}
				if got := readText(t, filepath.Join(dir, "list")); got != draftText || readText(t, filepath.Join(dir, "new")) != "new" {
					t.Fatalf("round %d: %q", round, got)
				}
				if nestedGit(t, dir, "rev-parse", "HEAD") != head {
					t.Fatal("the draft entered the history")
				}
			}
		})
	}
}

// A stop after any Git command must leave a checkout from which the next run reaches the same result.
func TestReviewMergeStoppedAtEveryStep(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")

	stops := 0
	for stop := 1; ; stop++ {
		source, dir, head, base := reviewTicket(t, true)
		prepare := func() error {
			if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err != nil {
				return err
			}
			_, _, err := BeginReviewMerge(t.Context(), dir, source, head, base, "Test", "test@example.invalid")
			return err
		}
		if err := prepare(); err != nil {
			t.Fatal(err)
		}
		// A new project commit requires starting over.
		nestedGit(t, source, "commit", "--allow-empty", "-m", "advance again")
		base = nestedGit(t, source, "rev-parse", "HEAD")
		// The agent works in the merge and leaves output that only the project's new rule ignores.
		nestedWrite(t, filepath.Join(dir, "output"), "result")
		nestedWrite(t, filepath.Join(dir, "agent"), "edit")
		bin := t.TempDir()
		count := filepath.Join(bin, "count")
		nestedWrite(t, count, "")
		run := `"` + git + `" "$@"; code=$?`
		// From the chosen command on, every Git command fails, like a Worker that is gone.
		nestedWrite(t, filepath.Join(bin, "git"), fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nn=$(wc -c < %q)\n[ \"$n\" -gt %d ] && exit 137\n%s\n[ \"$n\" -eq %d ] && exit 137\nexit $code\n", count, count, stop, run, stop))
		if err := os.Chmod(filepath.Join(bin, "git"), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
		stopped := prepare()
		t.Setenv("PATH", path)
		if stopped == nil {
			break
		}
		stops++
		name := fmt.Sprintf("command %d", stop)
		if err := prepare(); err != nil {
			t.Fatalf("%s: stuck: %v", name, err)
		}
		want, files := mergedText, ".gitignore\nlist"

		if got := readText(t, filepath.Join(dir, "list")); got != want {
			t.Fatalf("%s: %q", name, got)
		}
		if got := nestedGit(t, dir, "ls-files"); got != files {
			t.Fatalf("%s: files %q", name, got)
		}
		if nestedGit(t, dir, "rev-parse", "HEAD") != head || nestedGit(t, dir, "rev-parse", "MERGE_HEAD") != base {
			t.Fatal(name, "wrong history")
		}
		found := false
		for _, ref := range strings.Fields(nestedGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/factory/review-copies")) {
			found = found || strings.Contains(nestedGit(t, dir, "ls-tree", "--name-only", ref), "agent")
		}
		if !found {
			t.Fatal(name, "the agent's work was not kept")
		}
		kept, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "review-output-*", "output"))
		if _, err := os.Stat(filepath.Join(dir, "output")); err != nil && len(kept) != 1 {
			t.Fatal(name, "output lost", kept)
		}
	}
	if stops < 10 {
		t.Fatalf("only %d stops tried", stops)
	}
}

func TestReviewMergeAfterKilledGit(t *testing.T) {
	source, dir, head, base := reviewTicket(t, true)
	prepare := func() error {
		if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err != nil {
			return err
		}
		_, _, err := BeginReviewMerge(t.Context(), dir, source, head, base, "Test", "test@example.invalid")
		return err
	}
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	for _, lock := range []string{"index.lock", "HEAD.lock", "packed-refs.lock", "refs/factory/review-advance.lock", "refs/heads/main.lock"} {
		path := filepath.Join(dir, ".git", lock)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		nestedWrite(t, path, "")
	}
	if err := prepare(); err != nil {
		t.Fatal("stuck", err)
	}
	if got := readText(t, filepath.Join(dir, "list")); got != mergedText {
		t.Fatal(got)
	}
}

func TestStoppedGitRemovesItsLock(t *testing.T) {
	_, dir, _, _ := reviewTicket(t, false)
	nestedWrite(t, filepath.Join(dir, "list"), draftText)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := RemoteChangesGit(ctx, dir, nil, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.editor=sleep 5 #", "commit", "-a")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, ".git", "index.lock")
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(lock); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("Git took no lock")
		}
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("Git was not stopped")
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("lock left behind", err)
	}
}

// Git writes the files of a merge before it records the merge. A stop in between leaves files that nobody edited.
func TestReviewMergeStoppedInside(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")

	source, dir, head, _ := reviewTicket(t, true)
	want := "one\ntwo\nthree\nfour\nfive\nsix\nseven\n"
	// The project now tracks a file that the ticket's rules ignore.
	nestedWrite(t, filepath.Join(dir, ".git", "info", "exclude"), "hidden\n")
	nestedWrite(t, filepath.Join(dir, "hidden"), "mine")
	nestedWrite(t, filepath.Join(source, "hidden"), "project")
	nestedGit(t, source, "add", ".")
	nestedGit(t, source, "commit", "-m", "track")
	base := nestedGit(t, source, "rev-parse", "HEAD")
	bin := t.TempDir()
	nestedWrite(t, filepath.Join(bin, "git"), fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' merge '*) printf half > list; printf 'output\\n' > .gitignore; printf half > output; printf half > hidden; kill -9 $$;; esac\nexec %q \"$@\"\n", real))
	if err := os.Chmod(filepath.Join(bin, "git"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	if _, _, err := BeginReviewMerge(ctx, dir, source, head, base, "Test", "test@example.invalid"); err == nil {
		t.Fatal("the merge was not stopped")
	}
	cancel()
	t.Setenv("PATH", path)
	for range 2 {
		if err := SettleReviewMerge(t.Context(), dir, head, base, "Test", "test@example.invalid"); err != nil {
			t.Fatal(err)
		}
		if got := readText(t, filepath.Join(dir, "list")); got != want {
			t.Fatalf("%q", got)
		}
		if got := nestedGit(t, dir, "status", "--porcelain"); got != "" {
			t.Fatalf("half a merge stayed: %q", got)
		}
		if nestedGit(t, dir, "rev-parse", "HEAD") != head {
			t.Fatal("wrong history")
		}
	}
	if active, _, err := BeginReviewMerge(t.Context(), dir, source, head, base, "Test", "test@example.invalid"); !active || err != nil {
		t.Fatal("stuck", active, err)
	}
	if got := readText(t, filepath.Join(dir, "hidden")); got != "project" {
		t.Fatal(got)
	}
	found := false
	kept, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "review-output-*", "hidden"))
	for _, file := range kept {
		found = found || readText(t, file) == "mine"
	}
	if !found {
		t.Fatal("the ignored file is gone", kept)
	}
	if got, err := pendingReview(dir); err != nil || got == nil || got.Project != base {
		t.Fatal(got, err)
	}
}
