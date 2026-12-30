package restworker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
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

func PrepareRemoteChangesGitDir(scratch, commonDir, objectFormat string) error {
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

// RemoteChangesGit builds a git command in worktree. A nil env is the minimal
// environment used for commands that only read refs and config. The agent can
// write a commit-graph file with false parents, so Git never reads one here.
func RemoteChangesGit(ctx context.Context, worktree string, env []string, args ...string) *exec.Cmd {
	gitArgs := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.commitGraph=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Dir = worktree
	// Git removes its lock files when it is asked to stop, not when it is killed.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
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
