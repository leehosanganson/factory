package restworkspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// removedSuffix marks a ticket whose copy was removed on purpose. A later run may then start a new copy. A missing
	// copy without the mark stays an error, because its work may have been lost. The mark holds the device and inode of
	// the removed folder, so that a restart deletes only that folder.
	removedSuffix = ".removed"
	// removingPrefix names a copy whose removal has started. No run looks for this name.
	removingPrefix = ".removing-"
)

// RemoveTicket removes the private copy of a ticket. It asks sent, last of all, whether everything in the copy has been
// sent, and keeps the copy on any doubt. The caller holds the ticket's lock.
func RemoveTicket(threads, id string, sent func(Workspace) bool) error {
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
	// Links are deleted, not followed. Another disk mounted inside the copy is not ours to empty. A repository inside the
	// worktree can hold work that the copy's own Git data does not show.
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.EqualFold(entry.Name(), ".git") && path != filepath.Join(worktree, ".git") && strings.HasPrefix(path, worktree+string(filepath.Separator)) {
			return errors.New("workspace has a repository inside")
		}
		if !entry.IsDir() {
			return nil
		}
		if device, _, err := directoryIdentity(path); err != nil || device != dev {
			return errors.New("workspace is not on one disk")
		}
		// An agent can have closed a folder. Open it, or neither this walk nor Git sees what is in it.
		info, err := entry.Info()
		if err != nil || info.Mode().Perm()&0o500 == 0o500 {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()|0o500)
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
	if revision.Commit == "" || !sent(Workspace{JobID: id, WorktreePath: worktree, SourceRevision: revision}) {
		return errors.New("workspace has unsent work, or that is unclear")
	}
	if !identityMatches(dir, dev, ino) {
		return errors.New("workspace was replaced")
	}
	if _, err := root.Lstat(removingPrefix + id); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("an earlier removal is not finished")
	}
	if err := root.Remove(id + removedSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	mark, err := root.OpenFile(id+removedSuffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = mark.WriteString(removalMark(dev, ino))
	if err = errors.Join(err, mark.Sync(), mark.Close(), syncDirectory(threads)); err != nil {
		return err
	}
	// After the rename the copy is gone as a whole. A crash leaves only a folder for FinishRemovals.
	if err := root.Rename(id, removingPrefix+id); err != nil {
		_ = root.Remove(id + removedSuffix)
		return err
	}
	return deleteTree(root, removingPrefix+id)
}

func removalMark(dev, ino uint64) string { return fmt.Sprintf("%d %d\n", dev, ino) }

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
		mark, markErr := readProtectedFile(filepath.Join(threads, id+removedSuffix))
		dev, ino, dirErr := directoryIdentity(filepath.Join(threads, entry.Name()))
		if markErr != nil || dirErr != nil || string(mark) != removalMark(dev, ino) {
			err = errors.Join(err, fmt.Errorf("%s is not the folder in its mark, so it stays", entry.Name()))
			continue
		}
		if failed := deleteTree(root, entry.Name()); failed != nil {
			err = errors.Join(err, failed)
		} else if _, missing := root.Lstat(id); missing == nil {
			ForgetRemoval(threads, id)
		}
	}
	return err
}

// deleteTree follows no links. An agent can have left folders that nobody may write to, so it opens them first.
func deleteTree(root *os.Root, name string) error {
	_ = fs.WalkDir(root.FS(), name, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = root.Chmod(path, 0o700)
		}
		return nil
	})
	return root.RemoveAll(name)
}

// TicketRemoved reports whether RemoveTicket removed the ticket's copy, so that the next run starts a new one.
func TicketRemoved(threads, id string) bool {
	mark, err := os.Lstat(filepath.Join(threads, id+removedSuffix))
	if err != nil || !mark.Mode().IsRegular() {
		return false
	}
	_, err = os.Lstat(filepath.Join(threads, id))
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
