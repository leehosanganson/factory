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
	// holds the device and inode of the checked folder, so that a restart deletes only that folder. After that it holds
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
// does not stop a process from outside Factory: everything is checked again after the rename, but what such a process
// writes into the folder after that is lost.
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
	if err := verifyWholeCopy(dir, dev, ino); err != nil {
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
	// A mark of an earlier removal says nothing about this copy.
	if err := root.Remove(id + removedSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The mark allows the deletion, so it comes only after the second check. After a crash before it, FinishRemovals puts
	// the copy back; after a crash behind it, FinishRemovals goes on with the deletion.
	if err := root.Rename(id, removing); err != nil {
		return err
	}
	moved := filepath.Join(threads, removing)
	ws.WorktreePath = filepath.Join(moved, "worktree")
	err = verifyWholeCopy(moved, dev, ino)
	if err == nil && !sent(ws) {
		err = errors.New("workspace changed during the removal")
	}
	if err == nil {
		err = writeMark(root, threads, id, removingMark(dev, ino))
	}
	if err != nil {
		if gone := root.Remove(id + removedSuffix); gone != nil && !errors.Is(gone, fs.ErrNotExist) {
			return errors.Join(err, gone)
		}
		return errors.Join(err, putBack(root, id))
	}
	if err := deleteTree(root, threads, removing, dev, ino); err != nil {
		return err
	}
	return writeMark(root, threads, id, removedMark)
}

// verifyWholeCopy refuses a copy that can hold work which the check of its commits and files does not see.
func verifyWholeCopy(dir string, dev, ino uint64) error {
	worktree := filepath.Join(dir, "worktree")
	if !identityMatches(dir, dev, ino) {
		return errors.New("another folder took the place of the workspace")
	}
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
	if err := openFolders(dir, dev, ino, 0o500); err != nil {
		return err
	}
	// A repository inside the worktree can hold work that the copy's own Git data does not show. A bare one has no .git.
	own := filepath.Join(worktree, ".git")
	return filepath.WalkDir(worktree, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == own {
			return err
		}
		if strings.EqualFold(entry.Name(), ".git") || entry.IsDir() && isGitDirectory(path) {
			return errors.New("workspace has a repository inside")
		}
		return nil
	})
}

// isGitDirectory looks for the three entries that make a folder a repository for Git.
func isGitDirectory(path string) bool {
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Lstat(filepath.Join(path, name)); err != nil {
			return false
		}
	}
	return true
}

// putBack gives a copy its name again. It never replaces a folder.
func putBack(root *os.Root, id string) error {
	if _, err := root.Lstat(id); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("the name of the workspace is taken")
	}
	return root.Rename(removingPrefix+id, id)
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
func openFolders(dir string, dev, ino uint64, want fs.FileMode) error {
	if err := verifyNoMounts(dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Another folder can have taken the name since the check.
	info, err := root.Stat(".")
	if err != nil {
		return err
	}
	if gotDev, gotIno, err := identityOf(info); err != nil || gotDev != dev || gotIno != ino {
		return errors.New("another folder took the place of the workspace")
	}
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

// FinishRemovals deletes what an interrupted RemoveTicket left behind. A copy without a mark was not checked to the end,
// so it gets its name back. Any other folder that is not the one in the ticket's mark stays, whatever its name.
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
		half := filepath.Join(threads, entry.Name())
		if _, missing := root.Lstat(id + removedSuffix); errors.Is(missing, fs.ErrNotExist) &&
			verifyProtectedDir(half) == nil && verifyExpectedWorkspace(half) == nil {
			err = errors.Join(err, putBack(root, id))
			continue
		}
		mark, markErr := readMark(threads, id)
		dev, ino, dirErr := directoryIdentity(half)
		if markErr != nil || dirErr != nil || mark != removingMark(dev, ino) {
			err = errors.Join(err, fmt.Errorf("%s is not the folder in its mark, so it stays", entry.Name()))
			continue
		}
		err = errors.Join(err, deleteTree(root, threads, entry.Name(), dev, ino))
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
func deleteTree(root *os.Root, threads, name string, dev, ino uint64) error {
	if err := openFolders(filepath.Join(threads, name), dev, ino, 0o700); err != nil {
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

// CreateFreshTicket is only for a confirmed fresh start. The caller holds the
// exclusive ticket lock. Creation publishes the source identity last, before
// the agent can run. Never infer an interruption from an unreadable identity.
func (m *Manager) CreateFreshTicket(ctx context.Context, id, job string) (Workspace, error) {
	if !validJobID(id) || !validJobID(job) || id == job {
		return Workspace{}, errors.New("invalid fresh ticket or job ID")
	}
	if err := m.verifyRoot(); err != nil {
		return Workspace{}, err
	}
	dir := filepath.Join(m.root, id)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return m.CreateContext(ctx, id)
	}
	if err := verifyProtectedDir(dir); err != nil {
		return Workspace{}, err
	}
	if _, err := os.Lstat(filepath.Join(dir, sourceRevisionName)); !errors.Is(err, fs.ErrNotExist) {
		return Workspace{}, errors.New("ticket already has a source identity")
	}
	// A legacy linked checkout has a .git file but no source identity.
	for _, name := range []string{"state", "output", "worktree", "worktree/.git"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := verifyWorktreeDir(path); err != nil {
			return Workspace{}, err
		}
	}
	kept := filepath.Join(m.root, ".kept-"+id+"-"+job)
	if _, err := os.Lstat(kept); !errors.Is(err, fs.ErrNotExist) {
		return Workspace{}, errors.New("kept ticket name is unavailable")
	}
	if err := os.Rename(dir, kept); err != nil {
		return Workspace{}, err
	}
	return m.CreateContext(ctx, id)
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
