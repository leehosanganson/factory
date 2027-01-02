package runtime

import (
	"bufio"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/secretscan"
)

type copyInfo struct {
	Base, Commit string
	Unfinished   bool
	LeftOut      int
	leftOutNames []string // only names from this change, at most maxLeftOutNames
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
	private, err := knownBlobs(ctx, worktree, env, paths)
	if err != nil {
		return err
	}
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
		// The patch also repeats the old content, and the name of a deleted file.
		known := private[old] || private[current] || len(secretscan.FindKnown(ctx, name, "")) > 0
		if !known && !projectsfolder.IsSecretPath(name) {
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
		if len(info.leftOutNames) < maxLeftOutNames {
			info.leftOutNames = append(info.leftOutNames, leftOutName(ctx, name))
		}
		if _, err = git("--literal-pathspecs", "restore", "--staged", "--source="+base, "--", name); err != nil {
			return err
		}
	}
	if info.Commit != "" {
		// Try again sends the original commits, so also count a secret that a later commit deleted. Do not name it: the
		// work can be of a run that this person may not open.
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

const maxLeftOutNames = 20

// leftOutName is name for the README, without a secret in it.
func leftOutName(ctx context.Context, name string) string {
	var secrets []knownSecret
	for _, known := range secretscan.Known(ctx) {
		secrets = append(secrets, knownSecret{known, len(known)})
	}
	name = hideSecrets(name, secrets)
	if !remoteDownloadValidPath(name) || !secretscan.Scan(ctx, []secretscan.Piece{{Path: "File name", Text: name}}).Clean() {
		return "a file with a name that cannot be shown"
	}
	return name
}

// leftOutNote says which files are missing. It names as many as it can.
func (info *copyInfo) leftOutNote() string {
	if info.LeftOut == 0 {
		return ""
	}
	if len(info.leftOutNames) == 0 {
		return "\nSome files are not in this copy, because they can hold secrets.\n"
	}
	note := "\nNot in this copy, because they can hold secrets:\n   - " + strings.Join(info.leftOutNames, "\n   - ") + "\n"
	if more := info.LeftOut - len(info.leftOutNames); more > 0 {
		note += "   and " + strconv.Itoa(more) + " more\n"
	}
	return note
}

// knownBlobs are the blobs in the output of git diff --raw -z, old and new, that hold a known text.
func knownBlobs(ctx context.Context, worktree string, env []string, raw string) (map[string]bool, error) {
	if len(secretscan.Known(ctx)) == 0 {
		return nil, nil
	}
	ids := map[string]bool{}
	for raw != "" {
		header, tail, _ := strings.Cut(raw, "\x00")
		_, raw, _ = strings.Cut(tail, "\x00")
		fields := strings.Fields(header)
		if len(fields) != 5 {
			return nil, errors.New("invalid download path")
		}
		for i, mode := range []string{strings.TrimPrefix(fields[0], ":"), fields[1]} {
			if mode != "000000" && mode != "160000" {
				ids[fields[2+i]] = false
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := remoteChangesGit(ctx, worktree, env, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(slices.Collect(maps.Keys(ids)), "\n") + "\n")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	out := bufio.NewReader(pipe)
	for range ids {
		header, err := out.ReadString('\n')
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			return nil, errors.New("cannot read a changed file")
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return nil, err
		}
		blob := io.LimitReader(out, size+1) // a line break follows
		if ids[fields[0]], err = secretscan.KnownIn(ctx, blob); err != nil {
			return nil, err
		}
		if _, err = io.Copy(io.Discard, blob); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
