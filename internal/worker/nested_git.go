package restworker

import (
	"context"
	"errors"
	"os"
	"strings"
)

// RemoveNestedRepositories removes the .git entry of every repository an agent left inside the worktree, so its files
// become ordinary files of the change. Git would otherwise record such a folder as a submodule: its files would be
// missing from the change, and later Git commands would run the programs named in that repository's own config. An
// empty repository makes git add fail. Ignored folders are left alone because Git never looks into them.
func RemoveNestedRepositories(ctx context.Context, worktree string) error {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return errors.New("open the worktree")
	}
	defer root.Close()
	// Removing one repository can uncover another inside it.
	for {
		output, err := providerGitCommand(ctx, worktree, "ls-files", "--others", "--exclude-standard", "-z").Output()
		if err != nil {
			return errors.New("list repositories inside the worktree")
		}
		found := false
		for _, path := range strings.Split(string(output), "\x00") {
			// Git lists a folder only when it holds a repository.
			if !strings.HasSuffix(path, "/") {
				continue
			}
			found = true
			entry := path + ".git"
			if _, err := root.Lstat(entry); err != nil {
				return errors.New("find a repository inside the worktree")
			}
			if err := root.RemoveAll(entry); err != nil {
				return errors.New("remove a repository inside the worktree")
			}
		}
		if !found {
			return nil
		}
	}
}
