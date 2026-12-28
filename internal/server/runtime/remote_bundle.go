package runtime

import (
	"context"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"strings"
)

type copyInfo struct {
	Base, Commit string
	Unfinished   bool
	LeftOut      int
	TooLarge     bool
}

// Filter the scratch index, not the workspace. A secret deleted by a later commit
// is still in a bundle, so inspect every parent diff, not just the final tree.
func filterDownload(ctx context.Context, worktree string, env []string, base string, info *copyInfo) error {
	git := func(args ...string) (string, error) {
		b, err := remoteChangesGit(ctx, worktree, env, args...).Output()
		return string(b), err
	}
	paths, err := git("diff", "--cached", "--no-renames", "--name-only", "-z", base)
	if err != nil {
		return err
	}
	excluded := map[string]bool{}
	for name := range strings.SplitSeq(paths, "\x00") {
		if name == "" || !projectsfolder.IsSecretPath(name) {
			continue
		}
		excluded[name] = true
		if _, err = git("--literal-pathspecs", "restore", "--staged", "--source="+base, "--", name); err != nil {
			return err
		}
	}
	info.LeftOut = len(excluded)
	if info.Commit != "" {
		history, err := git("log", "--format=", "--full-history", "--root", "-m", "--no-renames", "--name-only", "-z", info.Commit, "^"+base)
		if err != nil {
			return err
		}
		for name := range strings.SplitSeq(history, "\x00") {
			if name != "" && projectsfolder.IsSecretPath(name) {
				excluded[name] = true
			}
		}
		info.LeftOut = len(excluded)
	} else if !info.Unfinished || paths == "" {
		return nil
	}
	commit := info.Commit
	if info.Unfinished || info.LeftOut > 0 {
		tree, err := git("write-tree")
		if err != nil {
			return err
		}
		commit, err = git("-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit-tree", strings.TrimSpace(tree), "-p", base, "-m", "Private work copy")
		if err != nil {
			return err
		}
		if info.Unfinished {
			info.Commit = strings.TrimSpace(commit)
		}
	}
	_, err = git("update-ref", "refs/heads/factory-change", strings.TrimSpace(commit))
	return err
}
