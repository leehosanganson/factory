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

// Filter the scratch index, not the workspace. The bundle gets one new commit with
// the final files: earlier commits can hold a deleted secret, or the work of a run
// that the person who downloads the copy may not open.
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
	if info.Commit != "" {
		// Try again sends the original commits, so also count a secret that a later commit deleted.
		history, err := git("log", "--format=", "--full-history", "--root", "-m", "--no-renames", "--name-only", "-z", info.Commit, "^"+base)
		if err != nil {
			return err
		}
		for name := range strings.SplitSeq(history, "\x00") {
			if name != "" && projectsfolder.IsSecretPath(name) {
				excluded[name] = true
			}
		}
	}
	info.LeftOut = len(excluded)
	if info.Commit == "" && (!info.Unfinished || paths == "") {
		return nil
	}
	tree, err := git("write-tree")
	if err != nil {
		return err
	}
	commit, err := git("-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit-tree", strings.TrimSpace(tree), "-p", base, "-m", "Private work copy")
	if err != nil {
		return err
	}
	if info.Unfinished {
		info.Commit = strings.TrimSpace(commit)
	}
	_, err = git("update-ref", "refs/heads/factory-change", strings.TrimSpace(commit))
	return err
}
