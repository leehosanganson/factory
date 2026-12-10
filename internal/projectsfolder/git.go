package projectsfolder

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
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

// git runs one git command in dir with hooks, system and global configuration,
// and optional locks disabled. The environment is rebuilt from scratch so that
// variables such as GIT_DIR cannot redirect it.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	if ctx == nil {
		return "", ErrBadInput
	}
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
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = gitEnvironment()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(stdout.String()), fmt.Errorf("git %s failed: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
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
	if err != nil {
		return "", nil
	}
	return out, nil
}

// requireClean fails when the project has any change, including new files.
func requireClean(ctx context.Context, dir string) error {
	out, err := git(ctx, dir, "status", "--porcelain", "--untracked-files=all")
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
