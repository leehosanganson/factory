package sandbox

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// ApplyPatch applies the patch in a result bundle to the project at target:
// it deletes the listed files, then writes the changed and added ones.
//
// Every path in the patch is checked before anything changes: no path may be
// or lie in .git (in any letter case) or JobDir, and no path may be both
// written and deleted. That check covers the paths alone. What is on disk is
// checked as each file is applied: no folder on a path may be a link or a
// nested repository, and only regular files are replaced or deleted, so a
// project that breaks one of these rules stops the apply part way. Each file
// is written to a temporary file and renamed into place. If applying fails,
// target may be partly changed and the caller should discard it.
//
// Nothing else may write to target while the patch is applied, since the
// checks on disk and the writes are separate steps. target may hold files the
// snapshot left out, such as ignored files in a worktree kept from an earlier
// job, so the caller first runs CheckPatchSent.
func ApplyPatch(bundle Bundle, target string) error {
	writes, deletes, err := readPatch(bundle)
	if err != nil {
		return err
	}
	for _, name := range deletes {
		if err := deleteProjectFile(target, name); err != nil {
			return err
		}
	}
	for _, name := range writes {
		source := filepath.Join(bundle.Dir, filepath.FromSlash(PatchFilesDir+"/"+name))
		if err := writeProjectFile(target, name, source); err != nil {
			return err
		}
	}
	return nil
}

// KeepWork applies the patch in a result bundle to the project at target and
// replaces stateDir with its state, or, if any of it fails, leaves both as they
// were. ApplyPatch's and ReplaceState's rules hold, and the caller first runs
// CheckPatchSent. scratch is a private folder on target's file system.
func KeepWork(bundle Bundle, target, stateDir, scratch string) error {
	writes, deletes, err := readPatch(bundle)
	if err != nil {
		return err
	}
	undo, err := newPatchUndo(target, slices.Concat(writes, deletes), scratch)
	if err != nil {
		return err
	}
	err = ApplyPatch(bundle, target)
	if err == nil {
		// Last, because it needs no undoing: it swaps the whole state or none.
		err = ReplaceState(bundle, stateDir)
	}
	if err != nil {
		return errors.Join(err, undo.restore())
	}
	return nil
}

// patchUndo remembers what a patch's paths held before it was applied. A file
// is kept as a hard link: ApplyPatch replaces and removes names and never
// writes to a file in place, so the link still holds the old one.
type patchUndo struct {
	target  string
	kept    map[string]string // project path to link
	absent  []string          // project paths with no file
	folders []string          // folders with nothing there, outermost first
}

func newPatchUndo(target string, names []string, scratch string) (patchUndo, error) {
	undo := patchUndo{target: target, kept: map[string]string{}}
	dir, err := os.MkdirTemp(scratch, "undo-")
	if err != nil {
		return undo, err
	}
	missing := map[string]bool{}
	for i, name := range names {
		for at, char := range name {
			if char != '/' || missing[name[:at]] {
				continue
			}
			info, err := os.Lstat(filepath.Join(target, filepath.FromSlash(name[:at])))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				missing[name[:at]] = true
				undo.folders = append(undo.folders, name[:at])
			case err != nil:
				return undo, err
			case !info.IsDir():
				return undo, fmt.Errorf("%w: %q is under a link or a file", ErrUnsafe, name)
			}
		}
		path := filepath.Join(target, filepath.FromSlash(name))
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			undo.absent = append(undo.absent, name)
			continue
		}
		if err != nil {
			return undo, err
		}
		if !info.Mode().IsRegular() {
			return undo, fmt.Errorf("%w: patch path %q is not a regular file", ErrUnsafe, name)
		}
		link := filepath.Join(dir, strconv.Itoa(i))
		if err := os.Link(path, link); err != nil {
			return undo, err
		}
		undo.kept[name] = link
	}
	return undo, nil
}

func (u patchUndo) restore() error {
	var errs []error
	for _, name := range u.absent {
		if err := os.Remove(filepath.Join(u.target, filepath.FromSlash(name))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, name := range slices.Backward(u.folders) {
		if err := os.Remove(filepath.Join(u.target, filepath.FromSlash(name))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for name, link := range u.kept {
		path := filepath.Join(u.target, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		// Rename does nothing when both names are still the same file.
		if err := os.Rename(link, path); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CheckPatchSent refuses a patch that writes or deletes a project path that
// exists under target but was not one of the files sent in the snapshot. The
// agent never saw such a file, so a patch that replaces it would overwrite
// something the snapshot left out, such as an ignored .env file or a build
// output, and the checks in the sandbox ran without it. Nothing changes.
func CheckPatchSent(bundle Bundle, target string, sent []SourceFile) error {
	writes, deletes, err := readPatch(bundle)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(sent))
	for _, file := range sent {
		seen[file.Name] = true
	}
	for _, name := range slices.Concat(writes, deletes) {
		if seen[name] {
			continue
		}
		if _, err := os.Lstat(filepath.Join(target, filepath.FromSlash(name))); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: the result replaces %q, which the sandbox was not sent", ErrUnsafe, name)
		}
	}
	return nil
}

// readPatch lists the project paths a result writes and deletes, and checks
// them all.
func readPatch(bundle Bundle) (writes, deletes []string, err error) {
	written := map[string]bool{}
	for _, file := range bundle.Files {
		if file.Kind != KindPatch || file.Path == PatchDeleted {
			continue
		}
		name, ok := strings.CutPrefix(file.Path, PatchFilesDir+"/")
		if !ok {
			return nil, nil, fmt.Errorf("%w: unknown patch entry %q", ErrUnsafe, file.Path)
		}
		if err := checkProjectPath(name); err != nil {
			return nil, nil, err
		}
		written[name] = true
		writes = append(writes, name)
	}
	list, found, err := readBundleFile(bundle, PatchDeleted, ResultLimits().MaxFileBytes)
	if err != nil || !found {
		return writes, nil, err
	}
	deleted := map[string]bool{}
	for _, name := range strings.SplitAfter(string(list), "\n") {
		if name == "" {
			break
		}
		name, ok := strings.CutSuffix(name, "\n")
		if !ok {
			return nil, nil, fmt.Errorf("%w: unterminated deleted path", ErrUnsafe)
		}
		if err := checkProjectPath(name); err != nil {
			return nil, nil, err
		}
		if deleted[name] || written[name] {
			return nil, nil, fmt.Errorf("%w: %q is deleted twice or both written and deleted", ErrUnsafe, name)
		}
		deleted[name] = true
		deletes = append(deletes, name)
	}
	return writes, deletes, nil
}

// checkProjectPath refuses paths a result may never touch.
func checkProjectPath(name string) error {
	if !validPath(name) || len(name) > ResultLimits().MaxPathBytes || hasGitComponent(name) || reservedJobPath(name) {
		return fmt.Errorf("%w: patch path %q is not allowed", ErrUnsafe, name)
	}
	return nil
}

// projectFolder checks each folder on name's path under target, and with
// create makes the missing ones. It returns the folder that holds name, or
// "" when a folder is missing and create is false.
func projectFolder(target, name string, create bool) (string, error) {
	current := target
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return "", nil
			}
			if err := os.Mkdir(current, 0o755); err != nil {
				return "", err
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%w: %q is under a link or a file", ErrUnsafe, name)
		}
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return "", fmt.Errorf("%w: %q is inside a nested repository", ErrUnsafe, name)
		}
	}
	return current, nil
}

func deleteProjectFile(target, name string) error {
	folder, err := projectFolder(target, name, false)
	if err != nil || folder == "" {
		return err
	}
	path := filepath.Join(folder, filepath.Base(filepath.FromSlash(name)))
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: deleted path %q is not a regular file", ErrUnsafe, name)
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	// Git keeps no folders, so a folder the deletion emptied goes too. Remove
	// fails on the first folder that still has entries.
	for dir := folder; dir != target; dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break
		}
	}
	return nil
}

func writeProjectFile(target, name, source string) error {
	folder, err := projectFolder(target, name, true)
	if err != nil {
		return err
	}
	path := filepath.Join(folder, filepath.Base(filepath.FromSlash(name)))
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%w: written path %q is not a regular file", ErrUnsafe, name)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return copyFileInto(folder, path, source, 0o644)
}

// copyFileInto copies the staged file source to path through a temporary
// file in folder. The staged file's owner-execute bit chooses between perm and
// perm with execute bits.
func copyFileInto(folder, path, source string, perm os.FileMode) error {
	in, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Mode()&0o100 != 0 {
		perm |= (perm & 0o444) >> 2
	}
	temp, err := os.CreateTemp(folder, ".factory-apply-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, copyErr := io.Copy(temp, in)
	chmodErr := temp.Chmod(perm)
	if err := errors.Join(copyErr, chmodErr, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// renameState moves the state folders in ReplaceState. A test replaces it to
// fail the swap, which no file system state can make fail on its own.
var renameState = os.Rename

// ReplaceState replaces stateDir with the agent state in a result bundle. It
// builds the new state beside stateDir and then swaps it in, so a failure
// leaves the old state in place. The state was written by the sandboxed agent,
// so stateDir must only ever feed later sandboxed runs: a harness running
// outside a sandbox would read its configuration from there.
func ReplaceState(bundle Bundle, stateDir string) error {
	parent := filepath.Dir(stateDir)
	fresh, err := os.MkdirTemp(parent, ".state-new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(fresh)
	for _, file := range bundle.Files {
		if file.Kind != KindState {
			continue
		}
		name := strings.TrimPrefix(file.Path, string(KindState)+"/")
		path := filepath.Join(fresh, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := copyFileInto(filepath.Dir(path), path, filepath.Join(bundle.Dir, filepath.FromSlash(file.Path)), 0o600); err != nil {
			return err
		}
	}
	old, err := os.MkdirTemp(parent, ".state-old-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(old)
	if err := renameState(stateDir, filepath.Join(old, "state")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := renameState(fresh, stateDir); err != nil {
		if restoreErr := renameState(filepath.Join(old, "state"), stateDir); restoreErr != nil && !errors.Is(restoreErr, fs.ErrNotExist) {
			return errors.Join(err, restoreErr)
		}
		return err
	}
	return nil
}
