package restworkspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const (
	// removedSuffix marks a ticket whose copy was removed on purpose. A later run may then start a new copy. A missing
	// copy without the mark stays an error, because its work may have been lost. Until everything is deleted, the mark
	// holds the device and inode of the folder, so that a restart deletes only that folder. After that it holds
	// removedMark, because the disk can give the same inode to another folder.
	removedSuffix = ".removed"
	removedMark   = "removed\n"
	// removingPrefix names a copy whose removal has started. No run looks for this name.
	removingPrefix = ".removing-"
)

var (
	removingMarkPattern = regexp.MustCompile(`^[0-9]+ [0-9]+\n$`)
	mountInfoPath       = "/proc/self/mountinfo" // Tests replace it.
)

// RemoveTicket removes the private copy of a ticket. It keeps the copy unless sent says that everything in it has been
// sent, and finished, asked after that, that the ticket is still finished. The caller holds the ticket's lock. That lock
// does not stop a process from outside Factory: sent is asked again after the rename, but what such a process writes
// into the folder after that is lost.
func RemoveTicket(threads, id string, sent func(Workspace) bool, finished func() bool) error {
	if !validJobID(id) {
		return errors.New("invalid ticket ID")
	}
	if _, err := canonicalDirectory(threads); err != nil {
		return err
	}
	dir := filepath.Join(threads, id)
	if verifyProtectedDir(threads) != nil || verifyProtectedDir(dir) != nil || verifyExpectedWorkspace(dir) != nil {
		return errors.New("invalid workspace")
	}
	dev, ino, err := directoryIdentity(dir)
	if err != nil {
		return err
	}
	worktree := filepath.Join(dir, "worktree")
	if err := verifyPrivateRepository(worktree); err != nil {
		return err
	}
	if err := verifyStandaloneGitData(worktree); err != nil {
		return err
	}
	// The description of a stopped push waits here for a person's decision.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "held-") {
			return errors.New("workspace holds a stopped push")
		}
	}
	// An agent can have closed a folder. Open it, or neither the walk below nor Git sees what is in it.
	if err := openFolders(dir, dev, 0o500); err != nil {
		return err
	}
	// A repository inside the worktree can hold work that the copy's own Git data does not show.
	err = filepath.WalkDir(worktree, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && strings.EqualFold(entry.Name(), ".git") && path != filepath.Join(worktree, ".git") {
			return errors.New("workspace has a repository inside")
		}
		return err
	})
	if err != nil {
		return err
	}
	revision, err := new(Manager).readSourceRevision(dir, id, 0, worktree)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(threads)
	if err != nil {
		return err
	}
	defer root.Close()
	ws := Workspace{JobID: id, WorktreePath: worktree, SourceRevision: revision}
	if revision.Commit == "" || !sent(ws) || !finished() {
		return errors.New("workspace has unsent work, or that is unclear")
	}
	removing := removingPrefix + id
	if _, err := root.Lstat(removing); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("an earlier removal is not finished")
	}
	if err := writeMark(root, threads, id, removingMark(dev, ino)); err != nil {
		return err
	}
	// After the rename the copy is gone as a whole. A crash leaves only a folder for FinishRemovals.
	if err := root.Rename(id, removing); err != nil {
		_ = root.Remove(id + removedSuffix)
		return err
	}
	ws.WorktreePath = filepath.Join(threads, removing, "worktree")
	if !identityMatches(filepath.Join(threads, removing), dev, ino) || !sent(ws) {
		err := errors.New("workspace changed during the removal")
		if _, taken := root.Lstat(id); errors.Is(taken, fs.ErrNotExist) {
			err = errors.Join(err, root.Rename(removing, id))
		}
		// Without the mark nothing deletes the folder, whatever its name is now.
		return errors.Join(err, root.Remove(id+removedSuffix))
	}
	if err := deleteTree(root, threads, removing, dev); err != nil {
		return err
	}
	return writeMark(root, threads, id, removedMark)
}

func removingMark(dev, ino uint64) string { return fmt.Sprintf("%d %d\n", dev, ino) }

// writeMark replaces the mark as a whole, because a ticket with half a mark could never run again.
func writeMark(root *os.Root, threads, id, content string) error {
	temporary := id + removedSuffix + ".new"
	if err := root.Remove(temporary); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(content)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := root.Rename(temporary, id+removedSuffix); err != nil {
		return err
	}
	return syncDirectory(threads)
}

func readMark(threads, id string) (string, error) {
	path := filepath.Join(threads, id+removedSuffix)
	if err := verifyProtectedFile(path); err != nil {
		return "", err
	}
	mark, err := readProtectedFile(path)
	if err != nil {
		return "", err
	}
	if string(mark) != removedMark && !removingMarkPattern.Match(mark) {
		return "", errors.New("not a removal mark")
	}
	return string(mark), nil
}

// verifyNoMounts refuses a folder with a mount in it: what is mounted there belongs to someone else. A bind mount can be
// on the same disk, so on Linux the device alone does not show it. Elsewhere openFolders compares devices.
func verifyNoMounts(dir string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	table, err := os.ReadFile(mountInfoPath)
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(table), "\n"), "\n") {
		fields := strings.Split(line, " ")
		if len(fields) < 5 {
			return errors.New("cannot read the list of mounts")
		}
		// The kernel writes a space, tab, line break and backslash as an octal escape.
		point, err := strconv.Unquote(`"` + strings.ReplaceAll(fields[4], `"`, `\"`) + `"`)
		if err != nil {
			return errors.New("cannot read the list of mounts")
		}
		if point == dir || strings.HasPrefix(point, dir+string(filepath.Separator)) {
			return errors.New("workspace has a mount inside")
		}
	}
	return nil
}

// openFolders gives the owner the wanted permissions on every folder in dir. It refuses a mount before it changes
// anything; only what is behind a closed folder shows after that folder is open. It follows no links and changes
// nothing outside dir.
func openFolders(dir string, dev uint64, want fs.FileMode) error {
	if err := verifyNoMounts(dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for closed := []string{dir}; len(closed) > 0; closed = closed[1:] {
		from := closed[0]
		if err := openFolder(root, dir, from, want); err != nil {
			return err
		}
		err := filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			if device, _, err := directoryIdentity(path); err != nil || device != dev {
				return errors.New("workspace is not on one disk")
			}
			info, err := entry.Info()
			if err != nil || path == from || info.Mode().Perm()&want == want {
				return err
			}
			closed = append(closed, path)
			return fs.SkipDir
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// openFolder changes the folder through root, because a link can have taken its place since it was found.
func openFolder(root *os.Root, dir, path string, want fs.FileMode) error {
	name, err := filepath.Rel(dir, path)
	if err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if err != nil || info.Mode().Perm()&want == want {
		return err
	}
	return root.Chmod(name, info.Mode().Perm()|want)
}

// verifyStandaloneGitData refuses a copy whose Git data another checkout uses, lies partly elsewhere, or holds the
// commits of a submodule.
func verifyStandaloneGitData(worktree string) error {
	for _, name := range []string{"worktrees", "commondir", "modules", "objects/info/alternates", "objects/info/http-alternates"} {
		if _, err := os.Lstat(filepath.Join(worktree, ".git", name)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("workspace may share its Git data: .git/%s", name)
		}
	}
	return nil
}

// FinishRemovals deletes what an interrupted RemoveTicket left behind. A folder that is not the one in the ticket's
// mark stays, whatever its name.
func FinishRemovals(threads string) error {
	if _, err := canonicalDirectory(threads); err != nil {
		return err
	}
	root, err := os.OpenRoot(threads)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := os.ReadDir(threads)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), removingPrefix)
		if !ok || !validJobID(id) {
			continue
		}
		mark, markErr := readMark(threads, id)
		dev, ino, dirErr := directoryIdentity(filepath.Join(threads, entry.Name()))
		if markErr != nil || dirErr != nil || mark != removingMark(dev, ino) {
			err = errors.Join(err, fmt.Errorf("%s is not the folder in its mark, so it stays", entry.Name()))
			continue
		}
		err = errors.Join(err, deleteTree(root, threads, entry.Name(), dev))
	}
	// A mark whose folder is gone must not match a later folder. This also covers a stop right after the deletion.
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), removedSuffix)
		if !ok || !validJobID(id) {
			continue
		}
		if mark, markErr := readMark(threads, id); markErr != nil || mark == removedMark {
			continue
		}
		if _, left := root.Lstat(removingPrefix + id); !errors.Is(left, fs.ErrNotExist) {
			continue
		}
		err = errors.Join(err, writeMark(root, threads, id, removedMark))
		if _, missing := root.Lstat(id); missing == nil {
			ForgetRemoval(threads, id)
		}
	}
	return err
}

// deleteTree follows no links. An agent can have left folders that nobody may write to, so it opens them first.
func deleteTree(root *os.Root, threads, name string, dev uint64) error {
	if err := openFolders(filepath.Join(threads, name), dev, 0o700); err != nil {
		return err
	}
	return root.RemoveAll(name)
}

// TicketRemoved reports whether RemoveTicket removed the ticket's copy, so that the next run starts a new one.
func TicketRemoved(threads, id string) bool {
	if _, err := readMark(threads, id); err != nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(threads, id))
	return errors.Is(err, os.ErrNotExist)
}

// CreateAgain makes a new copy for a ticket whose copy was removed. It is made under another name, because a half-made
// copy under the ticket's name would fail every later run. A crash leaves the ticket as it was, and a folder nobody uses.
func (m *Manager) CreateAgain(ctx context.Context, id string) (Workspace, error) {
	dir := filepath.Join(m.root, id)
	if _, err := os.Lstat(dir); !validJobID(id) || !errors.Is(err, fs.ErrNotExist) {
		return Workspace{}, errors.New("ticket already has a copy")
	}
	temporary, err := os.MkdirTemp(m.root, ".new-")
	if err != nil {
		return Workspace{}, err
	}
	defer os.RemoveAll(temporary)
	maker, err := New(Config{RepositoryRoot: m.repoRoot, ResultsRoot: temporary, Now: m.now, RunGit: m.runGit})
	if err != nil {
		return Workspace{}, err
	}
	if _, err := maker.CreateContext(ctx, id); err != nil {
		return Workspace{}, err
	}
	if err := os.Rename(filepath.Join(temporary, id), dir); err != nil {
		return Workspace{}, err
	}
	return m.RetainedWorkspace(id)
}

// ForgetRemoval drops the mark once the ticket has a copy again. FinishRemovals still needs the mark of an unfinished
// removal. A mark that stays does no harm: the copy counts first.
func ForgetRemoval(threads, id string) {
	if _, err := os.Lstat(filepath.Join(threads, removingPrefix+id)); errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(filepath.Join(threads, id+removedSuffix))
	}
}
