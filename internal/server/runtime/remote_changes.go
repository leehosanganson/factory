package runtime

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworker "github.com/leehosanganson/factory/internal/worker"
)

// remoteChangedFiles lists the paths the attempt changed relative to HEAD.
func remoteChangedFiles(ctx context.Context, worktree string) ([]restjobs.ChangedFile, bool, error) {
	return remoteChangedFilesSince(ctx, worktree, "HEAD")
}

// remoteChangedFilesSince lists the paths that differ from the since commit. Git runs
// against a throwaway git directory so that repository-local config, attributes,
// filters, fsmonitor hooks, and textconv drivers never execute, and the worktree,
// the real index, and the real object store are left unchanged.
func remoteChangedFilesSince(ctx context.Context, worktree, since string) ([]restjobs.ChangedFile, bool, error) {
	base, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--verify", since+"^{commit}"))
	if err != nil {
		return nil, false, errors.New("compute changed files")
	}
	commonDir, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--git-common-dir"))
	if err != nil {
		return nil, false, errors.New("compute changed files")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(worktree, commonDir)
	}
	if strings.Contains(commonDir, string(os.PathListSeparator)) {
		return nil, false, errors.New("compute changed files")
	}
	objectFormat, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--show-object-format"))
	if err != nil || (objectFormat != "sha1" && objectFormat != "sha256") {
		return nil, false, errors.New("compute changed files")
	}
	scratch, err := os.MkdirTemp("", "factory-changes-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(scratch)
	if err := prepareRemoteChangesGitDir(scratch, commonDir, objectFormat); err != nil {
		return nil, false, err
	}
	env := remoteChangesEnv(scratch, worktree, commonDir)
	for _, args := range [][]string{{"read-tree", base}, {"add", "-A"}} {
		if _, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, env, args...)); err != nil {
			return nil, false, errors.New("compute changed files")
		}
	}
	if err := refuseRepositoryEntries(ctx, worktree, env, base); err != nil {
		return nil, false, err
	}
	output, err := remoteChangesGit(ctx, worktree, env, "diff", "--cached", "-M", "--no-ext-diff", "--no-textconv", "--numstat", "-z", base).Output()
	if err != nil {
		return nil, false, errors.New("compute changed files")
	}
	parsed, err := parseRemoteNumstat(output)
	if err != nil {
		return nil, false, err
	}
	changes := parsed[:0]
	for _, change := range parsed {
		if restjobs.ValidChangedFile(change) {
			changes = append(changes, change)
		}
	}
	if len(parsed) > 0 && len(changes) == 0 {
		return nil, false, errors.New("no changed path can be listed")
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	truncated := len(changes) > restjobs.MaxChangedFiles
	if truncated {
		changes = changes[:restjobs.MaxChangedFiles]
	}
	budget := restjobs.MaxChangesPreviewBytes
	for i := range changes {
		if changes[i].Binary || budget <= 0 {
			continue
		}
		output, err := remoteChangesGit(ctx, worktree, env, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=3", base, "--", ":(literal)"+changes[i].Path).Output()
		if err != nil {
			continue
		}
		preview, cut := remoteChangePreview(string(output), min(budget, restjobs.MaxChangedFilePreviewBytes))
		// A per-path diff cannot pair a renamed file with its old name, so it would
		// show the whole file as new. Keep a preview only when its lines agree with
		// the counts, so the preview never claims a different change.
		added, deleted := remoteDiffLineCounts(preview)
		if cut && (added > changes[i].Added || deleted > changes[i].Deleted) || !cut && (added != changes[i].Added || deleted != changes[i].Deleted) {
			continue
		}
		changes[i].Preview, changes[i].PreviewTruncated = preview, cut
		budget -= len(preview)
	}
	if !restjobs.ValidChangedFiles(changes, truncated) {
		return nil, false, errors.New("computed changed files are invalid")
	}
	return changes, truncated, nil
}

// refuseRepositoryEntries fails when the scratch index of env holds a submodule entry that base does not have.
func refuseRepositoryEntries(ctx context.Context, worktree string, env []string, base string) error {
	output, err := remoteChangesGit(ctx, worktree, env, "diff", "--cached", "--raw", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", "-z", base).Output()
	if err != nil {
		return errors.New("compute changed files")
	}
	return restworker.RefuseRepositoryEntries(string(output))
}

// remoteDiffLineCounts counts the added and deleted lines in diff hunks.
func remoteDiffLineCounts(hunks string) (added, deleted int) {
	for _, line := range strings.Split(hunks, "\n") {
		if strings.HasPrefix(line, "+") {
			added++
		} else if strings.HasPrefix(line, "-") {
			deleted++
		}
	}
	return added, deleted
}

// remoteChangePreview keeps the hunks of one file's diff, dropping the git headers,
// and cuts at a line end to fit limit. Text that is not plain printable text gets no
// preview, so control characters never reach the browser.
func remoteChangePreview(diff string, limit int) (string, bool) {
	start := strings.Index(diff, "@@")
	if start < 0 || (start > 0 && diff[start-1] != '\n') {
		return "", false
	}
	hunks := diff[start:]
	cut := len(hunks) > limit
	if cut {
		end := strings.LastIndexByte(hunks[:limit], '\n')
		if end <= 0 {
			return "", false
		}
		hunks = hunks[:end+1]
	}
	if !restjobs.ValidChangedFile(restjobs.ChangedFile{Path: "preview", Preview: hunks, PreviewTruncated: cut}) {
		return "", false
	}
	return hunks, cut
}

// prepareRemoteChangesGitDir creates a git directory whose only config is the object
// format, which must match the real repository or alternate objects are not found.
// Its info/attributes overrides the worktree's .gitattributes so no filter or ident
// conversion runs; text detection stays automatic so binary files are still reported.
// Excludes come from the real repository so ignored files stay ignored.
func prepareRemoteChangesGitDir(scratch, commonDir, objectFormat string) error {
	for _, dir := range []string{"objects", "refs", "info"} {
		if err := os.MkdirAll(filepath.Join(scratch, dir), 0700); err != nil {
			return err
		}
	}
	files := map[string]string{
		"HEAD":            "ref: refs/heads/factory-changes\n",
		"config":          "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tobjectformat = " + objectFormat + "\n",
		"info/attributes": "* -filter -ident -working-tree-encoding -eol\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(scratch, name), []byte(content), 0600); err != nil {
			return err
		}
	}
	exclude, err := os.ReadFile(filepath.Join(commonDir, "info", "exclude"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		return os.WriteFile(filepath.Join(scratch, "info", "exclude"), exclude, 0600)
	}
	return nil
}

func remoteChangesEnv(scratch, worktree, commonDir string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_DIR=" + scratch,
		"GIT_WORK_TREE=" + worktree,
		"GIT_INDEX_FILE=" + filepath.Join(scratch, "index"),
		"GIT_OBJECT_DIRECTORY=" + filepath.Join(scratch, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + filepath.Join(commonDir, "objects"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	}
}

// remoteChangesGit builds a git command in worktree. A nil env is the minimal
// environment used for commands that only read refs and config.
func remoteChangesGit(ctx context.Context, worktree string, env []string, args ...string) *exec.Cmd {
	gitArgs := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Dir = worktree
	if env == nil {
		env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	}
	cmd.Env = env
	return cmd
}

func remoteChangesOutput(cmd *exec.Cmd) (string, error) {
	output, err := cmd.Output()
	return strings.TrimSpace(string(output)), err
}

// parseRemoteNumstat reads `git diff --numstat -z` records. A plain record is
// "added\tdeleted\tpath\0"; a rename is "added\tdeleted\t\0old\0new\0", and the new
// path is reported. Binary files report "-" counts.
func parseRemoteNumstat(output []byte) ([]restjobs.ChangedFile, error) {
	fields := bytes.Split(output, []byte{0})
	if len(fields) > 0 && len(fields[len(fields)-1]) == 0 {
		fields = fields[:len(fields)-1]
	}
	var changes []restjobs.ChangedFile
	for index := 0; index < len(fields); index++ {
		parts := strings.SplitN(string(fields[index]), "\t", 3)
		if len(parts) != 3 {
			return nil, errors.New("parse changed files")
		}
		path := parts[2]
		if path == "" {
			if index+2 >= len(fields) {
				return nil, errors.New("parse changed files")
			}
			path = string(fields[index+2])
			index += 2
		}
		change := restjobs.ChangedFile{Path: path}
		if parts[0] == "-" && parts[1] == "-" {
			change.Binary = true
		} else {
			added, addErr := strconv.Atoi(parts[0])
			deleted, deleteErr := strconv.Atoi(parts[1])
			if addErr != nil || deleteErr != nil || added < 0 || deleted < 0 {
				return nil, errors.New("parse changed files")
			}
			change.Added, change.Deleted = added, deleted
		}
		changes = append(changes, change)
	}
	return changes, nil
}

// Legacy executors use the list for display only, not to decide whether to save the result.
func remoteChangesEvidence(ctx context.Context, worktree string) ([]restjobs.ChangedFile, bool) {
	changes, truncated, _ := remoteChangedFiles(ctx, worktree)
	return changes, truncated
}

// folderChangesEvidence is the change list of a follow-up whose result was just published to its project. The saved
// branch builds on the ticket's earlier changes, so the list names what Approve would bring in now: the earlier
// changes that are not in the project's history yet, and the run's own.
func folderChangesEvidence(ctx context.Context, root, alias, worktree, jobID string, own []restjobs.ChangedFile, ownTruncated bool) ([]restjobs.ChangedFile, bool) {
	folder, err := openProjectsFolder(root)
	if err != nil {
		return own, ownTruncated
	}
	base, err := folder.ApplyBase(ctx, alias, jobID[:8])
	if err != nil {
		return own, ownTruncated
	}
	all, truncated, err := remoteChangedFilesSince(ctx, worktree, base)
	if err != nil || len(all) == 0 {
		// The run took back every earlier change, so its own list is the one that says so.
		return own, ownTruncated
	}
	return all, truncated
}
