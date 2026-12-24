package restworker

import (
	"context"
	"errors"
	"io/fs"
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

// Git does not list these repositories: the first took the place of a tracked file in an ignored folder, the second is
// in a folder that cannot be listed.
func TestRepositoriesGitDoesNotListAreRemoved(t *testing.T) {
	worktree := nestedWorktree(t)
	nestedWrite(t, filepath.Join(worktree, "vendor", "tracked"), "tracked\n")
	nestedWrite(t, filepath.Join(worktree, "closed", "tracked"), "tracked\n")
	nestedGit(t, worktree, "add", "--force", "-A")
	nestedGit(t, worktree, "commit", "-q", "-m", "tracked")
	repositories := []string{"vendor/tracked", "closed/tracked", ":odd"}
	for _, name := range repositories {
		path := filepath.Join(worktree, name)
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		nestedWrite(t, filepath.Join(path, "file.txt"), "file\n")
		nestedGit(t, path, "init", "-q")
		nestedGit(t, path, "add", "-A")
		nestedGit(t, path, "commit", "-q", "-m", "nested")
	}
	if err := os.Chmod(filepath.Join(worktree, "closed"), 0o300); err != nil {
		t.Fatal(err)
	}
	if err := RemoveNestedRepositories(context.Background(), worktree); err != nil {
		t.Fatal(err)
	}
	for _, name := range repositories {
		if _, err := os.Lstat(filepath.Join(worktree, name, ".git")); err == nil {
			t.Errorf("%s is still a repository", name)
		}
		if _, err := os.Lstat(filepath.Join(worktree, name, "file.txt")); err != nil {
			t.Errorf("%s lost its file", name)
		}
	}
}

// An older Factory could store a nested repository as a submodule entry. A later run must still not run its programs.
func TestSubmoduleEntryOfAnOlderFactoryIsHarmless(t *testing.T) {
	worktree := nestedWorktree(t)
	marker := filepath.Join(filepath.Dir(worktree), "marker")
	program := filepath.Join(filepath.Dir(worktree), "program")
	nestedWrite(t, program, "#!/bin/sh\necho ran >> '"+marker+"'\ncat\n")
	nested := filepath.Join(worktree, "nested")
	nestedWrite(t, filepath.Join(nested, "file.txt"), "one\n")
	nestedGit(t, nested, "init", "-q")
	nestedGit(t, nested, "add", "-A")
	nestedGit(t, nested, "commit", "-q", "-m", "nested")
	nestedGit(t, worktree, "add", "-A")
	nestedGit(t, worktree, "commit", "-q", "-m", "older Factory")
	nestedWrite(t, filepath.Join(nested, ".gitattributes"), "* filter=x\n")
	nestedWrite(t, filepath.Join(nested, "file.txt"), "two\n")
	nestedGit(t, nested, "config", "filter.x.clean", program)
	nestedGit(t, nested, "config", "core.fsmonitor", program)
	nestedWrite(t, filepath.Join(worktree, "README.md"), "changed\n")
	commit := nestedCommit(t, worktree, nestedFirstJob)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the Worker ran a program named by the nested repository")
	}
	if got := nestedGit(t, worktree, "show", commit+":README.md"); got != "changed" {
		t.Fatalf("committed %q", got)
	}
}

func TestCommitRefusesARepositoryEntry(t *testing.T) {
	worktree := nestedWorktree(t)
	// Git keeps a submodule entry whose folder is not a repository, so this one survives until the commit.
	if err := os.Mkdir(filepath.Join(worktree, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	nestedGit(t, worktree, "update-index", "--add", "--cacheinfo", "160000,"+nestedGit(t, worktree, "rev-parse", "HEAD")+",nested")
	head := nestedGit(t, worktree, "rev-parse", "HEAD")
	_, err := PrepareRemoteProviderBranch(context.Background(), worktree, nestedFirstJob, "Person", "person@example.invalid", "Change")
	if !errors.Is(err, ErrRepositoryInChange) {
		t.Fatalf("err = %v, want ErrRepositoryInChange", err)
	}
	if now := nestedGit(t, worktree, "rev-parse", "HEAD"); now != head {
		t.Fatal("the entry was committed")
	}
}

// Projects have such folder names in test data and old archives, and Git takes them.
func TestAFolderNameNeedNotBeUTF8(t *testing.T) {
	worktree := nestedWorktree(t)
	name := "caf\xe9"
	nestedWrite(t, filepath.Join(worktree, name, "file.txt"), "one\n")
	nestedGit(t, filepath.Join(worktree, name), "init", "-q")
	commit := nestedCommit(t, worktree, nestedFirstJob)
	if tree := nestedGit(t, worktree, "ls-tree", "-rz", commit); !strings.Contains(tree, name+"/file.txt") || strings.Contains(tree, "160000") {
		t.Errorf("committed %q", tree)
	}
}

// Docker Compose makes such a folder when an agent starts a project's database: it belongs to another account.
func TestAFolderOfAnotherAccount(t *testing.T) {
	real := chmodFolder
	defer func() { chmodFolder = real }()
	chmodFolder = func(*os.Root, string, fs.FileMode) error { return fs.ErrPermission }
	worktree := nestedWorktree(t)
	data := filepath.Join(worktree, "data")
	nestedWrite(t, filepath.Join(data, "postgres", "table"), "table\n")
	nestedWrite(t, filepath.Join(worktree, "README.md"), "changed\n")
	closed := filepath.Join(data, "postgres")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(closed, 0o700)
	nestedCommit(t, worktree, nestedFirstJob)

	// The project's own files are there now, so the run must stop and the log must name the folder.
	if err := os.Chmod(closed, 0o700); err != nil {
		t.Fatal(err)
	}
	nestedGit(t, worktree, "add", "-A")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	if err := RemoveNestedRepositories(context.Background(), worktree); err == nil || !strings.Contains(err.Error(), `"data/postgres"`) {
		t.Errorf("err = %v, want one that names the folder", err)
	}
}

func TestLookingForRepositoriesStopsWithTheJob(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := RemoveNestedRepositories(ctx, nestedWorktree(t)); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

// An agent can tell Git to leave submodules out of what it lists.
func TestCommitRefusesAHiddenRepositoryEntry(t *testing.T) {
	worktree := nestedWorktree(t)
	if err := os.Mkdir(filepath.Join(worktree, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	nestedWrite(t, filepath.Join(worktree, ".gitmodules"), "[submodule \"nested\"]\n\tpath = nested\n\turl = x\n\tignore = all\n")
	nestedGit(t, worktree, "update-index", "--add", "--cacheinfo", "160000,"+nestedGit(t, worktree, "rev-parse", "HEAD")+",nested")
	if _, err := PrepareRemoteProviderBranch(context.Background(), worktree, nestedFirstJob, "Person", "person@example.invalid", "Change"); !errors.Is(err, ErrRepositoryInChange) {
		t.Fatalf("err = %v, want ErrRepositoryInChange", err)
	}
}

// The error goes into the Worker's log, and the agent chose the name.
func TestAnErrorQuotesTheNameOfTheFolder(t *testing.T) {
	worktree := nestedWorktree(t)
	outer := filepath.Join(worktree, "a\njob 7: published\x1b[2J")
	nestedWrite(t, filepath.Join(outer, ".git", "config"), "")
	if err := os.Chmod(outer, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(outer, 0o700)
	err := RemoveNestedRepositories(context.Background(), worktree)
	if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") || !strings.Contains(err.Error(), "published") {
		t.Errorf("err = %q, want one line that names the folder", err)
	}
}
