package restworker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func prepareChangesObjects(scratch, objectFormat string) error {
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
	return nil
}

func prepareRemoteChangesGitDir(scratch, commonDir, objectFormat string) error {
	if err := prepareChangesObjects(scratch, objectFormat); err != nil {
		return err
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

func RemoteChangesEnv(scratch, worktree, commonDir string) []string {
	return changesEnv(scratch, worktree, commonDir, false)
}

func changesEnv(scratch, worktree, commonDir string, publish bool) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_DIR=" + scratch,
		"GIT_WORK_TREE=" + worktree,
		"GIT_INDEX_FILE=" + filepath.Join(scratch, "index"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	}
	if publish {
		return append(env, "GIT_OBJECT_DIRECTORY="+filepath.Join(commonDir, "objects"))
	}
	return append(env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(commonDir, "objects"))
}

// ProjectIndex builds a private index of a saved commit or the files publication would stage.
func ProjectIndex(ctx context.Context, worktree, scratch, commit string, warnings io.Writer) ([]string, error) {
	env, err := prepareProjectIndex(ctx, worktree, scratch, false)
	if err != nil {
		return nil, err
	}
	if commit != "" {
		return env, RemoteChangesGit(ctx, worktree, env, "read-tree", commit).Run()
	}
	return env, stageProjectFiles(ctx, worktree, env, warnings)
}

func prepareProjectIndex(ctx context.Context, worktree, scratch string, publish bool) ([]string, error) {
	common, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, nil, "rev-parse", "--path-format=absolute", "--git-common-dir"))
	if err != nil || !filepath.IsAbs(common) || strings.ContainsRune(common, os.PathListSeparator) {
		return nil, errors.New("resolve project Git directory")
	}
	format, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, nil, "rev-parse", "--show-object-format"))
	if err != nil || (format != "sha1" && format != "sha256") {
		return nil, errors.New("resolve project object format")
	}
	if err := prepareRemoteChangesGitDir(scratch, common, format); err != nil {
		return nil, err
	}
	return changesEnv(scratch, worktree, common, publish), nil
}

// Seed both indexes with explicitly staged paths, including force-added ignored files.
// Import only file settings, never repository hooks, filters or other executable config.
func stageProjectFiles(ctx context.Context, worktree string, env []string, warnings io.Writer) error {
	list := RemoteChangesGit(ctx, worktree, nil, "ls-files", "--stage", "-z")
	list.Stderr = warnings
	entries, err := list.Output()
	if err != nil {
		return err
	}
	seed := RemoteChangesGit(ctx, worktree, env, "update-index", "-z", "--index-info")
	seed.Stdin = bytes.NewReader(entries)
	seed.Stderr = warnings
	if err := seed.Run(); err != nil {
		return err
	}
	config := RemoteChangesGit(ctx, worktree, nil, "config", "-z", "--get-regexp", `^core\.(ignorecase|filemode|symlinks|autocrlf|eol|safecrlf|excludesfile|precomposeunicode)$`)
	config.Stderr = warnings
	settings, err := config.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return err
		}
	}
	var args []string
	for setting := range bytes.SplitSeq(settings, []byte{0}) {
		if len(setting) != 0 {
			args = append(args, "-c", strings.Replace(string(setting), "\n", "=", 1))
		}
	}
	add := RemoteChangesGit(ctx, worktree, env, append(args, "add", "--all")...)
	add.Stderr = warnings
	return add.Run()
}

func stageProviderChanges(ctx context.Context, worktree string) error {
	scratch, err := os.MkdirTemp("", "factory-publish-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	env, err := prepareProjectIndex(ctx, worktree, scratch, true)
	if err != nil {
		return err
	}
	if err := stageProjectFiles(ctx, worktree, env, nil); err != nil {
		return err
	}
	tree, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, env, "write-tree"))
	if err != nil {
		return err
	}
	return RemoteChangesGit(ctx, worktree, nil, "read-tree", tree).Run()
}

// RemoteChangesGit builds a git command in worktree. A nil env is the minimal
// environment used for commands that only read refs and config. The agent can
// write a commit-graph file with false parents, so Git never reads one here.
func RemoteChangesGit(ctx context.Context, worktree string, env []string, args ...string) *exec.Cmd {
	gitArgs := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.commitGraph=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Dir = worktree
	if env == nil {
		env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	}
	cmd.Env = env
	return cmd
}

func RemoteChangesOutput(cmd *exec.Cmd) (string, error) {
	output, err := cmd.Output()
	return strings.TrimSpace(string(output)), err
}
