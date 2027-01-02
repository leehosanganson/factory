package projectsfolder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var objectIDPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
var shortIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{3,39}$`)

// factoryIdentity names commits Factory makes in a project. It is a neutral
// system name, not a person, and is passed on each command rather than saved
// in the project's configuration.
const (
	factoryName  = "Factory"
	factoryEmail = "factory@localhost"
)

// ErrUnsafeGitConfig means a project's own Git settings would make Git run other
// programs or work somewhere else. Factory refuses the project until they are removed.
var ErrUnsafeGitConfig = errors.New(unsafeGitConfigReason)

const unsafeGitConfigReason = "This project's Git settings ask Factory to run other programs, so Factory won't touch it. Remove those settings to use it."

// allowedProjectConfig reports whether a key in the project's own .git/config is
// harmless. Every other key is refused, which covers filter.*, merge.*, diff.*,
// core.worktree, core.hooksPath, include.*, credential.*, url.*, uploadpack.* and
// remote.*.uploadpack, since each can run a program or redirect the work tree.
func allowedProjectConfig(key, value string) bool {
	switch key {
	case "core.bare":
		return value == "false"
	case "extensions.objectformat":
		return value == "sha1" || value == "sha256"
	case "core.repositoryformatversion", "core.filemode", "core.logallrefupdates", "core.ignorecase",
		"core.precomposeunicode", "core.symlinks", "core.autocrlf", "core.eol", "core.trustctime",
		"init.defaultbranch", "user.name", "user.email":
		return true
	}
	if strings.HasPrefix(key, "remote.") && len(key) > len("remote..url") {
		return strings.HasSuffix(key, ".url") || strings.HasSuffix(key, ".fetch")
	}
	if strings.HasPrefix(key, "branch.") {
		for _, suffix := range []string{".remote", ".merge", ".rebase", ".description"} {
			if strings.HasSuffix(key, suffix) && len(key) > len("branch.")+len(suffix) {
				return true
			}
		}
	}
	return false
}

// checkProjectConfig reads the project's own configuration and refuses it unless every
// key is allowed. It runs before each project Git command, so a project whose settings
// change between calls is still refused.
func checkProjectConfig(ctx context.Context, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ErrNotVersioned
	}
	out, err := gitRun(ctx, dir, "config", "--local", "-z", "--list")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		key, value, _ := strings.Cut(entry, "\n")
		if !allowedProjectConfig(key, value) {
			return ErrUnsafeGitConfig
		}
	}
	return nil
}

// git runs one git command in dir after refusing a project whose own configuration is
// not allowed. The check is skipped only for init, which creates the repository, and
// for config, which the check itself reads.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitRaw(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

// gitRaw is git without trimming its output. Porcelain output whose first field starts
// with a space, such as " M pages/x.md", must keep that space.
func gitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	if ctx == nil {
		return "", ErrBadInput
	}
	if len(args) > 0 && args[0] != "init" && args[0] != "config" {
		if err := checkProjectConfig(ctx, dir); err != nil {
			return "", err
		}
	}
	return gitRunRaw(ctx, dir, args...)
}

// gitRun runs one git command in dir with hooks, system and global configuration,
// and optional locks disabled. The environment is rebuilt from scratch so that
// variables such as GIT_DIR cannot redirect it.
func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitRunRaw(ctx, dir, args...)
	return strings.TrimSpace(out), err
}

// gitRunRaw is gitRun without trimming stdout.
func gitRunRaw(ctx context.Context, dir string, args ...string) (string, error) {
	return gitInput(ctx, dir, "", args...)
}

func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	full := append([]string{
		// The projects folder may be owned by another account inside a container,
		// so git must trust this exact repository path.
		"-c", "safe.directory=" + dir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.excludesFile=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "protocol.file.allow=always",
		"-c", "advice.detachedHead=false",
		"-c", "core.attributesFile=/dev/null",
		// A page may have any letters in its name, and Git's own output must name it with them.
		"-c", "core.quotePath=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = gitEnvironment()
	return cmd
}

func gitInput(ctx context.Context, dir, input string, args ...string) (string, error) {
	cmd := gitCommand(ctx, dir, args...)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s failed: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// actorIdentity returns the identity flags for a commit made for a notebook page change.
func actorIdentity(actor Actor) []string {
	if actor == ActorFactory {
		return gitIdentity()
	}
	return []string{"-c", "user.name=You", "-c", "user.email=you@localhost"}
}

// gitIdentity returns command-line identity flags for commits Factory makes.
func gitIdentity() []string {
	return []string{"-c", "user.name=" + factoryName, "-c", "user.email=" + factoryEmail}
}

func gitEnvironment() []string {
	env := []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=file",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_ATTR_NOSYSTEM=1",
		// A page name may hold [, ], ! and (, which would otherwise be a pattern that matches other files.
		"GIT_LITERAL_PATHSPECS=1",
	}
	for _, name := range []string{"PATH", "LANG"} {
		if value := os.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// revParse returns the object a ref points to, or "" when the ref is missing.
func revParse(ctx context.Context, dir, ref string) (string, error) {
	out, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if errors.Is(err, ErrUnsafeGitConfig) {
		return "", err
	}
	if err != nil {
		return "", nil
	}
	return out, nil
}

// requireClean fails when the project has any change, including new files.
func requireClean(ctx context.Context, dir string) error {
	out, err := git(ctx, dir, "status", "--porcelain", "--untracked-files=all")
	if errors.Is(err, ErrUnsafeGitConfig) {
		return err
	}
	if err != nil {
		return ErrUnsupportedLayout
	}
	if out != "" {
		return ErrDirty
	}
	return nil
}

// branchRef maps a result's short ID to its branch in the project repository.
func branchRef(shortID string) string { return "refs/heads/factory/" + shortID }

func validShortID(shortID string) bool { return shortIDPattern.MatchString(shortID) }
