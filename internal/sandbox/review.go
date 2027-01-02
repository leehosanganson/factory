package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ReviewFiles lists what an independent check needs beside its snapshot: the earlier version of each file that the
// build changed, under JobBeforeDir, and the names of all changed files in JobChangedFile. HEAD in project must be the
// project from before the build. It also returns the paths that the check cannot see.
//
// project must be a throw-away copy made from Git, so every file in it is the build's. ReviewFiles adds them all to
// the index, or a snapshot would leave out a built file that an ignore rule matches.
func ReviewFiles(ctx context.Context, project, scratch string) ([]SourceFile, []Skipped, error) {
	git := func(input []byte, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", project, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("list what the build changed: git %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
		}
		return out, nil
	}
	changedFiles := []string{"diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "-z", "HEAD", "--"}
	old, err := git(nil, changedFiles...)
	if err != nil {
		return nil, nil, err
	}
	before := filepath.Join(scratch, "before")
	if _, err := git(old, "checkout-index", "--prefix="+before+string(filepath.Separator), "-z", "--stdin"); err != nil {
		return nil, nil, err
	}
	untracked, err := git(nil, "ls-files", "-z", "--others")
	if err != nil {
		return nil, nil, err
	}
	var added []byte
	for name := range bytes.SplitSeq(untracked, []byte{0}) {
		// Git ends the name of a repository inside the project with a slash, and may refuse to add it.
		if len(name) > 0 && !bytes.HasSuffix(name, []byte("/")) {
			added = append(append(added, name...), 0)
		}
	}
	if len(added) > 0 {
		if _, err := git(added, "--literal-pathspecs", "add", "--force", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return nil, nil, err
		}
	}
	changed, err := git(nil, changedFiles...)
	if err != nil {
		return nil, nil, err
	}
	names := filepath.Join(scratch, "changed")
	if err := os.WriteFile(names, changed, 0o600); err != nil {
		return nil, nil, err
	}
	_, skipped, err := ProjectFiles(ctx, project)
	if err != nil {
		return nil, nil, err
	}
	files := []SourceFile{{Name: JobChangedFile, Path: names}}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(old), "\x00"), "\x00") {
		if name == "" {
			continue
		}
		reason, ok := projectFileReason(before, name)
		if ok {
			files = append(files, SourceFile{Name: JobBeforeDir + "/" + name, Path: filepath.Join(before, filepath.FromSlash(name))})
			continue
		}
		// A path that is there again is listed above, or is a file that the check can see.
		if _, err := os.Lstat(filepath.Join(project, filepath.FromSlash(name))); reason != "" && errors.Is(err, fs.ErrNotExist) {
			skipped = append(skipped, Skipped{Path: name, Reason: reason})
		}
	}
	return files, skipped, nil
}
