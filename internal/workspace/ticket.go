package restworkspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// removedSuffix marks a ticket whose copy was removed on purpose. A later run may then start a new copy. A missing
	// copy without the mark stays an error, because its work may have been lost.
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
	// Links are deleted, not followed. Another disk mounted inside the copy is not ours to empty.
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		if device, _, err := directoryIdentity(path); err != nil || device != dev {
			return errors.New("workspace is not on one disk")
		}
		return nil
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
		return errors.New("workspace has unsent work")
	}
	if !identityMatches(dir, dev, ino) {
		return errors.New("workspace was replaced")
	}
	mark, err := root.OpenFile(id+removedSuffix, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := mark.Close(); err != nil {
		return err
	}
	// After the rename the copy is gone as a whole. A crash leaves only a folder for FinishRemovals.
	if err := root.Rename(id, removingPrefix+id); err != nil {
		_ = root.Remove(id + removedSuffix)
		return err
	}
	return deleteTree(root, removingPrefix+id)
}

// FinishRemovals deletes what an interrupted RemoveTicket left behind.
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
		if id, ok := strings.CutPrefix(entry.Name(), removingPrefix); ok && validJobID(id) {
			err = errors.Join(err, deleteTree(root, entry.Name()))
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

// ForgetRemoval drops the mark once the ticket has a copy again. A mark that stays does no harm: the copy counts first.
func ForgetRemoval(threads, id string) { _ = os.Remove(filepath.Join(threads, id+removedSuffix)) }
