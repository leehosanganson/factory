package restworker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// RemoveNestedRepositories removes the .git entry of every repository an agent left inside the worktree, so its files
// become ordinary files of the change. Git would otherwise record such a folder as a submodule: its files would be
// missing from the change, and later Git commands would run the programs named in that repository's own config. An
// empty repository makes git add fail.
//
// The entries are found on disk, because Git does not list a repository that took the place of a tracked file. One in
// an ignored folder that holds no tracked file is kept: Git never looks there, and build tools keep their downloads in
// such folders. A folder that another account closed, such as a database's, only matters when it holds a tracked file:
// Git passes over it otherwise.
//
// The error names the folder, for the Worker's log.
func RemoveNestedRepositories(ctx context.Context, worktree string) error {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return fmt.Errorf("open the worktree: %w", err)
	}
	defer root.Close()
	entries, closed, err := nestedGitEntries(ctx, root, ".")
	if err != nil {
		return fmt.Errorf("look for repositories inside the worktree: %w", quotePath(err))
	}
	if len(entries)+len(closed) == 0 {
		return nil
	}
	tracked, err := trackedPaths(ctx, worktree)
	if err != nil {
		return fmt.Errorf("list the project's files: %w", err)
	}
	for _, folder := range closed {
		if tracked[folder] {
			return fmt.Errorf("the Worker may not open %q, which holds files of the project", folder)
		}
	}
	ignored, err := ignoredFolders(ctx, worktree, entries)
	if err != nil {
		return fmt.Errorf("list repositories inside the worktree: %w", err)
	}
	for _, entry := range entries {
		if dir := path.Dir(entry); ignored[dir] && !tracked[dir] {
			continue
		}
		if err := root.RemoveAll(entry); err != nil {
			return fmt.Errorf("remove a repository inside the worktree: %w", quotePath(err))
		}
	}
	return nil
}

// quotePath quotes the name in an error of the file system. An agent chose that name, and a line break in it would
// write a line of its own into the Worker's log.
func quotePath(err error) error {
	if failed := (*fs.PathError)(nil); errors.As(err, &failed) {
		failed.Path = strconv.Quote(failed.Path)
	}
	return err
}

// chmodFolder is a variable because a test cannot make a folder of another account.
var chmodFolder = (*os.Root).Chmod

// nestedGitEntries lists every .git entry below the top folder, and every folder below dir that the Worker cannot
// open. Links are not followed. It does not use fs.WalkDir, which refuses a folder name that is not UTF-8.
func nestedGitEntries(ctx context.Context, root *os.Root, dir string) (entries, closed []string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	folder, err := root.Open(dir)
	if err != nil {
		return nil, nil, err
	}
	children, err := folder.ReadDir(-1)
	folder.Close()
	if err != nil {
		return nil, nil, err
	}
	for _, child := range children {
		name := path.Join(dir, child.Name())
		if strings.EqualFold(child.Name(), ".git") {
			if dir != "." {
				entries = append(entries, name)
			}
			continue
		}
		if !child.IsDir() {
			continue
		}
		// Git can use the files of a folder that it cannot list, so an unreadable folder must not hide a repository.
		info, err := child.Info()
		if err == nil && info.Mode().Perm()&0o500 != 0o500 {
			err = chmodFolder(root, name, info.Mode().Perm()|0o500)
		}
		var below, belowClosed []string
		if err == nil {
			below, belowClosed, err = nestedGitEntries(ctx, root, name)
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Something that still runs, such as a test server, removed it.
		case errors.Is(err, fs.ErrPermission):
			closed = append(closed, name)
		case err != nil:
			return nil, nil, err
		}
		entries, closed = append(entries, below...), append(closed, belowClosed...)
	}
	return entries, closed, nil
}

// ignoredFolders reports which folders of entries Git ignores.
func ignoredFolders(ctx context.Context, worktree string, entries []string) (map[string]bool, error) {
	var folders strings.Builder
	for _, entry := range entries {
		// Without the "./", a name that starts with ":" has a special meaning to Git.
		folders.WriteString("./" + path.Dir(entry) + "\x00")
	}
	command := providerGitCommand(ctx, worktree, "-c", "core.excludesFile=/dev/null", "check-ignore", "--no-index", "--stdin", "-z")
	command.Stdin = strings.NewReader(folders.String())
	output, err := command.Output()
	// Exit code 1 means that nothing is ignored.
	if exit := (*exec.ExitError)(nil); err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return nil, err
	}
	ignored := map[string]bool{}
	for _, dir := range strings.Split(string(output), "\x00") {
		ignored[strings.TrimPrefix(dir, "./")] = true
	}
	return ignored, nil
}

// trackedPaths holds every tracked file and every folder with one inside.
func trackedPaths(ctx context.Context, worktree string) (map[string]bool, error) {
	output, err := providerGitCommand(ctx, worktree, "ls-files", "-z").Output()
	if err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	for _, name := range strings.Split(string(output), "\x00") {
		for ; name != "" && name != "." && !tracked[name]; name = path.Dir(name) {
			tracked[name] = true
		}
	}
	return tracked, nil
}

// refuseStagedRepositories fails when the index holds a submodule entry that HEAD does not have.
func refuseStagedRepositories(ctx context.Context, worktree string) error {
	output, err := providerGitCommand(ctx, worktree, "diff", "--cached", "--raw", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", "-z", "HEAD").Output()
	if err != nil {
		return errors.New("list verified provider changes")
	}
	return RefuseRepositoryEntries(string(output))
}

// RefuseRepositoryEntries fails when raw, the output of git diff --raw --no-renames -z, adds or changes a submodule
// entry. Factory accepts no project with submodules, so such an entry is a repository an agent made that
// RemoveNestedRepositories missed.
func RefuseRepositoryEntries(raw string) error {
	// Each record is ":<old mode> <new mode> <old> <new> <status>" and then a path.
	for i, field := range strings.Split(raw, "\x00") {
		if modes := strings.Fields(field); i%2 == 0 && len(modes) > 1 && modes[1] == "160000" {
			return ErrRepositoryInChange
		}
	}
	return nil
}

// ErrRepositoryInChange means a change holds a repository in place of ordinary files.
var ErrRepositoryInChange = errors.New("the change holds a repository in place of files")
