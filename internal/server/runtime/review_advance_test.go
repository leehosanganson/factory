package runtime

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A Worker can stop while Git is still writing the files of the newer commit.
func TestReviewAdvanceStoppedHalfway(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(real, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(args, string(out))
		}
		return string(out[:max(len(out)-1, 0)])
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source, dir := t.TempDir(), filepath.Join(t.TempDir(), "checkout")
	git(source, "init", "-b", "main")
	write(source, "list", "old\n")
	write(source, ".gitignore", "local*\nreport\n")
	git(source, "add", ".")
	git(source, "commit", "-m", "start")
	git(source, "clone", source, dir)
	write(dir, "report", "private")
	write(source, ".gitignore", "local*\n")
	write(source, "list", "newer\n")
	write(source, "added", "added\n")
	write(source, "local", "theirs\n")
	git(source, "add", "--force", ".")
	git(source, "commit", "-m", "advance")
	head := git(source, "rev-parse", "HEAD")

	bin, path := t.TempDir(), os.Getenv("PATH")
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' checkout '*) printf 'newer\\n' > list; printf add > added; kill -9 $$;; esac\nexec %q \"$@\"\n", real)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	if advanceReview(t.Context(), dir, source, head, "Test", "test@example.invalid") {
		t.Fatal("the move was not stopped")
	}
	t.Setenv("PATH", path)
	write(dir, "mine", "mine\n") // Somebody can look into the folder before the next run.
	write(dir, "local", "secret\n")
	write(dir, "local2", "stays\n")

	if !advanceReview(t.Context(), dir, source, head, "Test", "test@example.invalid") {
		t.Fatal("the ticket is stuck")
	}
	if got := git(dir, "rev-parse", "HEAD"); got != head {
		t.Fatal(got)
	}
	if got := git(dir, "status", "--porcelain"); got != "" {
		t.Fatal(got)
	}

	if got := git(dir, "show", git(dir, "for-each-ref", "--format=%(refname)", "refs/factory/review-copies")+":mine"); got != "mine" {
		t.Fatal(got)
	}

	reports, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "review-output-*", "report"))
	if len(reports) != 1 {
		t.Fatal("missing report", reports)
	}
	kept, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "review-output-*", "local"))
	if len(kept) != 1 {
		t.Fatal("the ignored file is gone", kept)
	}
	for file, want := range map[string]string{kept[0]: "secret\n", filepath.Join(dir, "local"): "theirs\n", filepath.Join(dir, "local2"): "stays\n"} {
		if text, _ := os.ReadFile(file); string(text) != want {
			t.Fatal(file, string(text))
		}
	}

	// Work that an agent left later is not part of a move, so it stays.
	write(dir, "list", "draft\n")
	if !advanceReview(t.Context(), dir, source, head, "Test", "test@example.invalid") {
		t.Fatal("an unchanged review refused the draft")
	}
	write(source, "added", "again\n")
	git(source, "commit", "-am", "again")
	if advanceReview(t.Context(), dir, source, git(source, "rev-parse", "HEAD"), "Test", "test@example.invalid") {
		t.Fatal("moved over a draft")
	}
	if text, _ := os.ReadFile(filepath.Join(dir, "list")); string(text) != "draft\n" {
		t.Fatal(string(text))
	}
}
