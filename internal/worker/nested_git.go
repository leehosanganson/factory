package restworker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"strings"
)

// RemoveNestedRepositories removes the .git entry of every repository an agent left inside the worktree, so its files
// become ordinary files of the change. Git would otherwise record such a folder as a submodule: its files would be
// missing from the change, and later Git commands would run the programs named in that repository's own config. An
// empty repository makes git add fail.
//
// The entries are found on disk, because Git does not list a repository that took the place of a tracked file. One in
// an ignored folder that holds no tracked file is kept: Git never looks there, and build tools keep their downloads in
// such folders.
func RemoveNestedRepositories(ctx context.Context, worktree string) error {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return errors.New("open the worktree")
	}
	defer root.Close()
	entries, err := nestedGitEntries(root)
	if err != nil {
		return errors.New("look for repositories inside the worktree")
	}
	if len(entries) == 0 {
		return nil
	}
	ignored, err := ignoredFolders(ctx, worktree, entries)
	if err != nil {
		return errors.New("list repositories inside the worktree")
	}
	for _, entry := range entries {
		if ignored[path.Dir(entry)] {
			continue
		}
		if err := root.RemoveAll(entry); err != nil {
			return errors.New("remove a repository inside the worktree")
		}
	}
	return nil
}

// nestedGitEntries lists every .git entry below the top folder. Links are not followed.
func nestedGitEntries(root *os.Root) ([]string, error) {
	var entries []string
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.EqualFold(entry.Name(), ".git") {
			if path.Dir(name) != "." {
				entries = append(entries, name)
			}
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		// Git can use the files of a folder that it cannot list, so an unreadable folder must not hide a repository.
		info, err := entry.Info()
		if err == nil && info.Mode().Perm()&0o500 != 0o500 {
			err = root.Chmod(name, info.Mode().Perm()|0o500)
		}
		return err
	})
	return entries, err
}

// ignoredFolders reports which folders of entries Git ignores and never looks into. A folder at the place of a tracked
// file, or with one inside, is not such a folder.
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
	tracked, err := providerGitCommand(ctx, worktree, "ls-files", "-z").Output()
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(string(tracked), "\x00") {
		for ; name != "." && name != ""; name = path.Dir(name) {
			delete(ignored, name)
		}
	}
	return ignored, nil
}

// refuseStagedRepositories fails when the index holds a submodule entry that HEAD does not have.
func refuseStagedRepositories(ctx context.Context, worktree string) error {
	output, err := providerGitCommand(ctx, worktree, "diff", "--cached", "--raw", "--no-renames", "--no-ext-diff", "-z", "HEAD").Output()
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
