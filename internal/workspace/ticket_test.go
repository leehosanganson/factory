package restworkspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A Worker can stop at any moment. Until the new copy is whole, nothing may have the ticket's name.
func TestCreateAgainShowsOnlyAWholeCopy(t *testing.T) {
	now := time.Now()
	var copyPath string
	steps, fail := 0, true
	manager, _, root := testManager(t, &now, func(ctx context.Context, dir string, args ...string) error {
		steps++
		if _, err := os.Lstat(copyPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the ticket's name is taken before git %v: %v", args, err)
		}
		if fail && steps == 3 {
			return errors.New("stopped")
		}
		return runGit(ctx, dir, args...)
	})
	copyPath = filepath.Join(root, testJobID)
	if _, err := manager.CreateAgain(t.Context(), testJobID); err == nil || steps != 3 {
		t.Fatalf("a stopped copy counts as made after %d steps: %v", steps, err)
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 0 {
		t.Fatalf("left behind: %v %v", left, err)
	}
	fail = false
	made, err := manager.CreateAgain(t.Context(), testJobID)
	if err != nil || made.WorktreePath != filepath.Join(copyPath, "worktree") {
		t.Fatalf("new copy: %+v %v", made, err)
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 1 {
		t.Fatalf("left behind: %v %v", left, err)
	}
	if _, err := manager.CreateAgain(t.Context(), testJobID); err == nil {
		t.Fatal("replaced a copy that is there")
	}
}

func yes(Workspace) bool { return true }

func finishedYes() bool { return true }

func ticketCopy(t *testing.T) (root, dir string) {
	t.Helper()
	now := time.Now()
	manager, _, root := testManager(t, &now, nil)
	if _, err := manager.CreateContext(t.Context(), testJobID); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, testJobID)
}

func writeTest(t *testing.T, path, content string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func identityMark(t *testing.T, dir string) string {
	t.Helper()
	dev, ino, err := directoryIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return removingMark(dev, ino)
}

// mounts replaces the list of mounts for one test.
func mounts(t *testing.T, points ...string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("only Linux has a list of mounts")
	}
	table := "1 1 0:1 / / rw - ext4 /dev/disk rw\n"
	for _, point := range points {
		table += "2 1 0:1 /elsewhere " + strings.ReplaceAll(point, " ", `\040`) + " rw - ext4 /dev/disk rw\n"
	}
	path := filepath.Join(t.TempDir(), "mountinfo")
	writeTest(t, path, table)
	setMountInfo(t, path)
}

func setMountInfo(t *testing.T, path string) {
	old := mountInfoPath
	mountInfoPath = path
	t.Cleanup(func() { mountInfoPath = old })
}

// What is mounted in a copy belongs to someone else, also when it is on the same disk.
func TestRemovalKeepsMounts(t *testing.T) {
	for _, recovery := range []bool{false, true} {
		root, dir := ticketCopy(t)
		if recovery {
			half := filepath.Join(root, removingPrefix+testJobID)
			if err := os.Rename(dir, half); err != nil {
				t.Fatal(err)
			}
			dir = half
			writeTest(t, filepath.Join(root, testJobID+removedSuffix), identityMark(t, dir))
		}
		remove := func() error {
			if recovery {
				return FinishRemovals(root)
			}
			return RemoveTicket(root, testJobID, yes, finishedYes)
		}
		mine := filepath.Join(dir, "worktree", "my cache", "mine")
		writeTest(t, mine, "mine")
		closed := filepath.Join(dir, "worktree", "a-closed")
		if err := os.Mkdir(closed, 0o100); err != nil {
			t.Fatal(err)
		}
		stays := func(reason string) {
			t.Helper()
			if err := remove(); err == nil {
				t.Errorf("recovery %v, %s: removed", recovery, reason)
			}
			if _, err := os.Stat(mine); err != nil {
				t.Fatalf("recovery %v, %s: %v", recovery, reason, err)
			}
			if info, err := os.Stat(closed); err != nil || info.Mode().Perm() != 0o100 {
				t.Fatalf("recovery %v, %s: changed permissions first: %v %v", recovery, reason, info, err)
			}
		}
		mounts(t, filepath.Dir(mine))
		stays("a mount")
		setMountInfo(t, filepath.Join(root, "missing"))
		stays("no list of mounts")
		damaged := filepath.Join(t.TempDir(), "mountinfo")
		writeTest(t, damaged, "1 1\n")
		setMountInfo(t, damaged)
		stays("a damaged list of mounts")
		mounts(t, dir+"-other", filepath.Dir(root))
		if err := remove(); err != nil {
			t.Fatalf("recovery %v: mounts elsewhere: %v", recovery, err)
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recovery %v: the copy stayed: %v", recovery, err)
		}
	}
}

// A link can take the place of a closed folder after the folder was found.
func TestOpenFolderStaysInTheCopy(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Chmod(outside, 0o500); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "closed")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// Lstat shows a link with every permission, so ask for one more bit to reach the change itself.
	if err := openFolder(root, dir, link, 0o1700); err == nil {
		t.Error("opened a link to a folder outside")
	}
	if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("changed a folder outside the copy: %v %v", info, err)
	}
}

// Another folder with the ticket's name was never checked.
func TestRemovalKeepsAReplacedFolder(t *testing.T) {
	root, dir := ticketCopy(t)
	err := RemoveTicket(root, testJobID, yes, func() bool {
		if err := os.Rename(dir, dir+"-moved"); err != nil {
			t.Fatal(err)
		}
		writeTest(t, filepath.Join(dir, "mine"), "mine")
		return true
	})
	if err == nil {
		t.Error("removed a folder that was not checked")
	}
	if _, err := os.Stat(filepath.Join(dir, "mine")); err != nil {
		t.Fatalf("the other folder is gone: %v", err)
	}
	if _, err := os.Lstat(dir + removedSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the mark stayed: %v", err)
	}
}

// The disk can give the inode of a deleted folder to another one, so a mark of the past must not match any folder.
func TestFinishedRemovalForgetsTheFolder(t *testing.T) {
	root, dir := ticketCopy(t)
	path := dir + removedSuffix
	check := func(reason string) {
		t.Helper()
		if mark, err := os.ReadFile(path); err != nil || string(mark) != removedMark {
			t.Fatalf("%s: mark %q %v", reason, mark, err)
		}
		if !TicketRemoved(root, testJobID) {
			t.Fatalf("%s: the ticket cannot start again", reason)
		}
	}
	if err := RemoveTicket(root, testJobID, yes, finishedYes); err != nil {
		t.Fatal(err)
	}
	check("removed")

	half := filepath.Join(root, removingPrefix+testJobID)
	writeTest(t, filepath.Join(half, "one"), "one")
	if err := FinishRemovals(root); err == nil {
		t.Error("took a new folder for the removed one")
	}
	if _, err := os.Stat(filepath.Join(half, "one")); err != nil {
		t.Fatal(err)
	}

	writeTest(t, path, identityMark(t, half))
	if err := FinishRemovals(root); err != nil {
		t.Fatal(err)
	}
	check("removed after a restart")

	// The Worker stopped after the deletion, but before it could change the mark.
	writeTest(t, path, "1 2\n")
	if err := FinishRemovals(root); err != nil {
		t.Fatal(err)
	}
	check("stopped after the deletion")
}

// Everything that a process leaves while the Worker waits counts, also what Git ignores.
func TestRemovalChecksTheWholeCopyAgain(t *testing.T) {
	for name, leave := range map[string]func(t *testing.T, dir string){
		"a repository": func(t *testing.T, dir string) {
			writeTest(t, filepath.Join(dir, "worktree", "cache", "inner", ".git", "HEAD"), "ref: refs/heads/main\n")
		},
		"a stopped push": func(t *testing.T, dir string) { writeTest(t, filepath.Join(dir, "held-one"), "{}") },
	} {
		t.Run(name, func(t *testing.T) {
			root, dir := ticketCopy(t)
			if err := RemoveTicket(root, testJobID, yes, func() bool { leave(t, dir); return true }); err == nil {
				t.Error("removed a copy that changed")
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("the copy did not get its name back: %v", err)
			}
			if TicketRemoved(root, testJobID) {
				t.Error("the ticket counts as removed")
			}
		})
	}
}

// A bare repository has no .git, and Git does not show it in an ignored folder.
func TestRemovalKeepsABareRepository(t *testing.T) {
	root, dir := ticketCopy(t)
	bare := filepath.Join(dir, "worktree", "cache", "backup.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := RemoveTicket(root, testJobID, yes, finishedYes); err == nil {
		t.Error("removed a repository")
	}
	if _, err := os.Stat(filepath.Join(bare, "HEAD")); err != nil {
		t.Fatal(err)
	}
}

// The mark allows the deletion, so a Worker that stops before the second check is done must not leave one.
func TestStopBeforeTheSecondCheckPutsTheCopyBack(t *testing.T) {
	root, dir := ticketCopy(t)
	half := filepath.Join(root, removingPrefix+testJobID)
	asked := 0
	_ = RemoveTicket(root, testJobID, func(Workspace) bool {
		if asked++; asked == 2 {
			if _, err := os.Lstat(dir + removedSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("marked before the second check: %v", err)
			}
		}
		return asked < 2
	}, finishedYes)
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
	draft := filepath.Join(dir, "worktree", "draft")
	writeTest(t, draft, "draft")
	if err := os.Rename(dir, half); err != nil {
		t.Fatal(err)
	}
	if err := FinishRemovals(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(draft); err != nil {
		t.Fatalf("the draft is gone: %v", err)
	}
}

// Another folder can take the name between the check and the change of permissions.
func TestOpenFoldersNeedsTheCheckedFolder(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	dev, ino, err := directoryIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(outside, 0o500), os.Remove(dir), os.Symlink(outside, dir)); err != nil {
		t.Fatal(err)
	}
	if err := openFolders(dir, dev, ino, 0o700); err == nil {
		t.Error("opened another folder")
	}
	if info, err := os.Stat(outside); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("changed a folder outside the copy: %v %v", info, err)
	}
}

func TestTicketRemovedNeedsAValidMark(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, testJobID+removedSuffix)
	for _, mark := range []string{removedMark, "1 2\n"} {
		writeTest(t, path, mark)
		if !TicketRemoved(root, testJobID) {
			t.Errorf("refused %q", mark)
		}
	}
	for _, mark := range []string{"", "1 2", "x\n", removedMark + removedMark} {
		writeTest(t, path, mark)
		if TicketRemoved(root, testJobID) {
			t.Errorf("accepted %q", mark)
		}
	}
	writeTest(t, path, removedMark)
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	if TicketRemoved(root, testJobID) {
		t.Error("accepted a mark that others can write")
	}
	if err := os.Rename(path, path+"-real"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(path+"-real", 0o600), os.Symlink(path+"-real", path)); err != nil {
		t.Fatal(err)
	}
	if TicketRemoved(root, testJobID) {
		t.Error("accepted a link")
	}
}
