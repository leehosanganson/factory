package restworker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	nestedFirstJob  = "6f1d2c3e-4b5a-4a6b-8c7d-9e0f1a2b3c4d"
	nestedSecondJob = "7f1d2c3e-4b5a-4a6b-8c7d-9e0f1a2b3c4d"
)

func nestedGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Agent", "-c", "user.email=agent@example.invalid"}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func nestedWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

// nestedWorktree is a job's own repository, as the workspace package makes it, with one committed file.
func nestedWorktree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(root, "worktree")
	nestedWrite(t, filepath.Join(worktree, "README.md"), "base\n")
	nestedWrite(t, filepath.Join(worktree, ".gitignore"), "vendor/\n")
	nestedGit(t, worktree, "init", "-q", "-b", "main")
	nestedGit(t, worktree, "add", "-A")
	nestedGit(t, worktree, "commit", "-q", "-m", "base")
	return worktree
}

func nestedCommit(t *testing.T, worktree, jobID string) string {
	t.Helper()
	commit, err := PrepareRemoteProviderBranch(context.Background(), worktree, jobID, "Person", "person@example.invalid", "Change")
	if err != nil {
		t.Fatal(err)
	}
	return commit
}

// A repository an agent commits inside the worktree would become a submodule of the job's commit. From the next run on,
// the Worker's own git commands would then run the programs that repository's config names, outside any sandbox.
func TestNestedRepositoryDoesNotRunItsProgramsInALaterRun(t *testing.T) {
	worktree := nestedWorktree(t)
	marker := filepath.Join(filepath.Dir(worktree), "marker")
	program := filepath.Join(filepath.Dir(worktree), "program")
	nestedWrite(t, program, "#!/bin/sh\necho ran >> '"+marker+"'\ncat\n")
	nested := filepath.Join(worktree, "nested")
	nestedWrite(t, filepath.Join(nested, "file.txt"), "one\n")
	nestedGit(t, nested, "init", "-q")
	nestedGit(t, nested, "add", "-A")
	nestedGit(t, nested, "commit", "-q", "-m", "nested")
	nestedWrite(t, filepath.Join(nested, ".gitattributes"), "* filter=x\n")
	nestedGit(t, nested, "config", "filter.x.clean", program)
	nestedGit(t, nested, "config", "core.fsmonitor", program)
	nestedGit(t, nested, "config", "core.hooksPath", filepath.Dir(program))

	first := nestedCommit(t, worktree, nestedFirstJob)
	if tree := nestedGit(t, worktree, "ls-tree", "-r", first); strings.Contains(tree, "160000") || !strings.Contains(tree, "nested/file.txt") {
		t.Errorf("the nested files are not ordinary files of the commit:\n%s", tree)
	}
	nestedWrite(t, filepath.Join(nested, "file.txt"), "two\n")
	second := nestedCommit(t, worktree, nestedSecondJob)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the Worker ran a program named by the nested repository")
	}
	if got := nestedGit(t, worktree, "show", second+":nested/file.txt"); got != "two" {
		t.Fatalf("second run committed %q", got)
	}
}

func TestRemoveNestedRepositories(t *testing.T) {
	worktree := nestedWorktree(t)
	outside := filepath.Join(filepath.Dir(worktree), "outside")
	nestedWrite(t, filepath.Join(outside, "file.txt"), "outside\n")
	nestedGit(t, outside, "init", "-q")
	nestedGit(t, outside, "add", "-A")
	nestedGit(t, outside, "commit", "-q", "-m", "outside")

	nestedWrite(t, filepath.Join(worktree, "empty", "file.txt"), "empty\n")
	nestedGit(t, filepath.Join(worktree, "empty"), "init", "-q")
	for _, dir := range []string{"outer", "outer/inner", "vendor/library"} {
		nestedWrite(t, filepath.Join(worktree, dir, "file.txt"), dir+"\n")
		nestedGit(t, filepath.Join(worktree, dir), "init", "-q")
		nestedGit(t, filepath.Join(worktree, dir), "add", "file.txt")
		nestedGit(t, filepath.Join(worktree, dir), "commit", "-q", "-m", "nested")
	}
	nestedWrite(t, filepath.Join(worktree, "pointer", "file.txt"), "pointer\n")
	nestedWrite(t, filepath.Join(worktree, "pointer", ".git"), "gitdir: "+filepath.Join(outside, ".git")+"\n")

	if err := RemoveNestedRepositories(context.Background(), worktree); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"empty/.git", "outer/.git", "outer/inner/.git", "pointer/.git"} {
		if _, err := os.Lstat(filepath.Join(worktree, path)); err == nil {
			t.Errorf("%s was kept", path)
		}
	}
	for _, path := range []string{"empty/file.txt", "outer/inner/file.txt", "pointer/file.txt", "vendor/library/.git", ".git"} {
		if _, err := os.Lstat(filepath.Join(worktree, path)); err != nil {
			t.Errorf("%s was removed", path)
		}
	}
	if got := nestedGit(t, outside, "status", "--short"); got != "" {
		t.Errorf("the repository outside the worktree changed: %s", got)
	}
	if got := nestedGit(t, worktree, "add", "--all", "--dry-run"); strings.Count(got, "add ") != 4 {
		t.Errorf("added files:\n%s", got)
	}
}
