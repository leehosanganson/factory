package restworker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// ReviewFiles is what an independent check in the Docker sandbox needs beside the snapshot of its project.
type ReviewFiles struct {
	// Files holds the earlier version of each file that the build changed, under sandbox.JobBeforeDir, the names of all
	// changed files in sandbox.JobChangedFile, and the built files that a snapshot leaves out because of ignore rules that only this
	// computer has.
	Files []sandbox.SourceFile
	// Missing are the paths of the project that the check cannot see. MissingBefore are changed paths that had
	// something before the build that it cannot see, so Git shows less than what changed.
	Missing, MissingBefore []sandbox.Skipped
}

// ListReviewFiles reads project, a throw-away copy made from Git, so every file in it is the build's. HEAD must be
// the project from before the build. The build chose the attributes of these files, so all comparing is done with a
// private index and without the filters of the computer.
func ListReviewFiles(ctx context.Context, project, scratch string) (ReviewFiles, error) {
	none := ReviewFiles{}
	head, err := RemoteChangesOutput(RemoteChangesGit(ctx, project, nil, "rev-parse", "--verify", "HEAD^{commit}"))
	if err != nil {
		return none, errors.New("find the commit before the build")
	}
	_, env, cleanup, err := DownloadIndex(ctx, project, head)
	if err != nil {
		return none, err
	}
	defer cleanup()
	git := func(input []byte, args ...string) ([]byte, error) {
		cmd := RemoteChangesGit(ctx, project, env, args...)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("list what the build changed: git %s: %w", args[0], err)
		}
		return out, nil
	}
	// The name of a repository inside the project is enough. Looking inside would use that repository's own settings.
	old, err := git(nil, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "-z", head, "--")
	if err != nil {
		return none, err
	}
	before := filepath.Join(scratch, "before")
	if _, err := git(old, "checkout-index", "--prefix="+before+string(filepath.Separator), "-z", "--stdin"); err != nil {
		return none, err
	}
	added, err := git(nil, "ls-files", "-z", "--others")
	if err != nil {
		return none, err
	}
	sent, missing, err := sandbox.ProjectFiles(ctx, project)
	if err != nil {
		return none, err
	}
	// Git still lists a tracked file that is a folder now. That is no submodule: the files in it are the build's.
	addedNames, folders := splitNames(added), map[string]bool{}
	for _, name := range addedNames {
		for dir := path.Dir(strings.TrimSuffix(name, "/")); dir != "." && !folders[dir]; dir = path.Dir(dir) {
			folders[dir] = true
		}
	}
	missing = slices.DeleteFunc(missing, func(skipped sandbox.Skipped) bool {
		return skipped.Reason == sandbox.SkipSubmodule && folders[skipped.Path]
	})
	listed := map[string]bool{}
	for _, file := range sent {
		listed[file.Name] = true
	}
	for _, skipped := range missing {
		listed[skipped.Path] = true
	}
	names := filepath.Join(scratch, "changed")
	files := ReviewFiles{Files: []sandbox.SourceFile{{Name: sandbox.JobChangedFile, Path: names}}, Missing: missing}
	changed := bytes.Clone(old)
	for _, name := range addedNames {
		if !strings.HasSuffix(name, "/") {
			changed = append(append(changed, name...), 0)
		}
		if listed[strings.TrimSuffix(name, "/")] {
			continue
		}
		if reason, ok := sandbox.ProjectFileReason(project, name); ok {
			files.Files = append(files.Files, sandbox.SourceFile{Name: name, Path: filepath.Join(project, filepath.FromSlash(name))})
		} else {
			files.Missing = append(files.Missing, sandbox.Skipped{Path: strings.TrimSuffix(name, "/"), Reason: reason})
		}
	}
	if err := os.WriteFile(names, changed, 0o600); err != nil {
		return none, err
	}
	for _, name := range splitNames(old) {
		if reason, ok := sandbox.ProjectFileReason(before, name); ok {
			files.Files = append(files.Files, sandbox.SourceFile{Name: sandbox.JobBeforeDir + "/" + name, Path: filepath.Join(before, filepath.FromSlash(name))})
		} else {
			files.MissingBefore = append(files.MissingBefore, sandbox.Skipped{Path: name, Reason: reason})
		}
	}
	return files, nil
}

// splitNames splits what git prints with -z.
func splitNames(out []byte) []string {
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
}
