package runtime

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/secretscan"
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
	ctx, cancel := context.WithTimeout(ctx, secretscan.Timeout)
	defer cancel()
	paths, err := git("diff", "--cached", "--raw", "--no-renames", "--no-abbrev", "--no-ext-diff", "--no-textconv", "-z", base)
	if err != nil {
		return err
	}
	existing, err := git("ls-tree", "-r", "-z", "--full-tree", base)
	if err != nil {
		return err
	}
	changed := paths != ""
	excluded := map[string]bool{}
	remaining := secretscan.MaxTotal
	for paths != "" {
		header, tail, _ := strings.Cut(paths, "\x00")
		name, tail, ok := strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if !ok || name == "" || len(fields) != 5 {
			return errors.New("invalid download path")
		}
		old, current, status := fields[2], fields[3], fields[4]
		paths = tail
		if !projectsfolder.IsSecretPath(name) {
			// The patch may repeat text that the project already has. Only a
			// finding that the change adds keeps a file out.
			if status == "D" {
				continue
			}
			blobs := []string{current, old}
			var pieces []secretscan.Piece
			if status == "A" {
				blobs = blobs[:1]
				pieces = append(pieces, secretscan.Piece{Path: "File name", Text: name})
			}
			if strings.Contains(existing, " blob "+current+"\t") {
				blobs = nil // moved, copied or only a new mode
			}
			var texts [2]string
			for i, id := range blobs {
				size, err := git("cat-file", "-s", id)
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(strings.TrimSpace(size))
				if err != nil {
					return err
				}
				if n > secretscan.MaxFile || n > remaining {
					info.TooLarge = true
					return errDownloadTooLarge
				}
				remaining -= n
				if texts[i], err = git("cat-file", "blob", id); err != nil {
					return err
				}
			}
			if !secretscan.BinaryImage(texts[0]) {
				pieces = append(pieces, secretscan.Piece{Path: "File", Text: texts[0], Old: texts[1]})
			}
			if secretscan.Scan(ctx, pieces).Clean() {
				continue
			}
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
	if info.Commit == "" && (!info.Unfinished || !changed) {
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
