package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestChangeCollectionDoesNotRunGitStateLeftByAgent plants the Git state an agent can write in a worktree: attributes that
// name filter and textconv drivers, a nested repository with its own fsmonitor, a gitfile that points elsewhere, and a
// link named like a tracked folder. The repository's own config defines the drivers and the fsmonitor hook, so a control
// step first shows that plain git runs them. Change collection must then leave the marker unwritten and must not read
// the file the link points at.
func TestChangeCollectionDoesNotRunGitStateLeftByAgent(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is needed for this test")
	}
	root := t.TempDir()
	worktree := filepath.Join(root, "worktree")
	outside := filepath.Join(root, "outside")
	marker := filepath.Join(outside, "marker")
	hook := filepath.Join(root, "hook.sh")
	mustWrite(t, hook, "#!/bin/sh\necho ran >> "+marker+"\ncat\n", 0o700)
	mustWrite(t, filepath.Join(outside, "secret.txt"), "SECRET-OUTSIDE\n", 0o600)
	mustMkdir(t, worktree)
	testGit(t, worktree, "init", "-q")
	testGit(t, worktree, "config", "user.name", "Test")
	testGit(t, worktree, "config", "user.email", "test@example.com")
	testGit(t, worktree, "config", "core.fsmonitor", hook)
	testGit(t, worktree, "config", "filter.marker.clean", hook)
	testGit(t, worktree, "config", "filter.marker.smudge", hook)
	testGit(t, worktree, "config", "diff.marker.textconv", hook)
	mustWrite(t, filepath.Join(worktree, "tracked", "keep.txt"), "kept\n", 0o600)
	testGit(t, worktree, "add", "-A")
	testGit(t, worktree, "commit", "-qm", "init")

	// Control: plain git with this repository's config runs the filter, so the marker proves the mechanism works.
	mustWrite(t, filepath.Join(worktree, ".gitattributes"), "* filter=marker diff=marker\n", 0o600)
	testGit(t, worktree, "add", "-A")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("control: plain git did not run the planted filter, so the test proves nothing")
	}
	testGit(t, worktree, "reset", "-q")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// The agent's leftovers.
	mustWrite(t, filepath.Join(worktree, ".gitattributes"), "* filter=marker diff=marker\n", 0o600)
	mustWrite(t, filepath.Join(worktree, "sub", ".git", "config"), "[core]\n\tfsmonitor = "+hook+"\n", 0o600)
	mustWrite(t, filepath.Join(worktree, "sub", "file.txt"), "nested\n", 0o600)
	mustWrite(t, filepath.Join(worktree, "other", ".git"), "gitdir: "+outside+"/repo/.git\n", 0o600)
	if err := os.RemoveAll(filepath.Join(worktree, "tracked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(worktree, "tracked")); err != nil {
		t.Fatal(err)
	}

	changes, _, err := remoteChangedFilesSince(context.Background(), worktree, "HEAD")
	if err != nil {
		t.Fatalf("change collection failed on agent-planted Git state: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("change collection ran a program named by the agent's Git state")
	}
	// The folder the link replaced is gone, so its tracked file is listed as deleted: tracked/keep.txt with no added line.
	// The link itself is one new file whose content is the link's target. Nothing behind the link is listed.
	var got []string
	for _, change := range changes {
		got = append(got, fmt.Sprintf("%s +%d -%d", change.Path, change.Added, change.Deleted))
		if strings.Contains(change.Preview, "SECRET-OUTSIDE") {
			t.Errorf("change collection read through the link: %+v", change)
		}
	}
	want := []string{".gitattributes +1 -0", "sub/file.txt +1 -0", "tracked +1 -0", "tracked/keep.txt +0 -1"}
	if !slices.Equal(got, want) {
		t.Fatalf("collected changes = %q, want %q", got, want)
	}
}

func testGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "maintenance.auto=false"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func mustWrite(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}
