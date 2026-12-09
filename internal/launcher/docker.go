package launcher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// DockerState is the typed outcome of CheckDocker.
type DockerState string

const (
	// DockerOK means the Docker CLI, a reachable daemon and Compose are present.
	DockerOK DockerState = "ok"
	// DockerMissing means the Docker CLI or the Compose plugin is not installed.
	DockerMissing DockerState = "missing"
	// DockerNotRunning means the Docker CLI is installed but its daemon does not answer.
	DockerNotRunning DockerState = "not_running"
)

// DockerCheck reports whether Docker can run the Factory stack, with a plain
// message for the person to act on.
type DockerCheck struct {
	State   DockerState
	Message string
}

const dockerCheckTimeout = 15 * time.Second

// dockerFallbackDirs are where Docker's CLI is installed on a desktop. A
// double-click starts with a minimal PATH that can leave them out, so they are
// searched only after PATH lookup fails.
var dockerFallbackDirs = defaultDockerFallbackDirs()

func defaultDockerFallbackDirs() []string {
	dirs := []string{"/usr/local/bin"}
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			dirs = append(dirs, filepath.Join(home, ".docker", "bin"))
		}
	}
	return dirs
}

// findDocker returns the docker executable. When PATH does not hold it, it
// returns the fallback directory that does, so the child PATH can include it.
func findDocker() (path, dir string, found bool) {
	if path, err := exec.LookPath("docker"); err == nil {
		return path, "", true
	}
	for _, dir := range dockerFallbackDirs {
		candidate := filepath.Join(dir, "docker")
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, dir, true
		}
	}
	return "docker", "", false
}

// dockerCommand builds a docker invocation with no shell. A nil env inherits
// the process environment. A fallback directory is prepended to the child PATH,
// so the Compose plugin and credential helpers beside docker are found too.
func dockerCommand(ctx context.Context, env []string, args ...string) *exec.Cmd {
	path, dir, _ := findDocker()
	if env == nil {
		env = os.Environ()
	}
	if dir != "" {
		env = prependPath(env, dir)
	}
	command := exec.CommandContext(ctx, path, args...)
	command.Env = env
	return command
}

// prependPath puts dir first on the PATH entry of env, adding one if needed.
func prependPath(env []string, dir string) []string {
	for i, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			if value != "" {
				dir += string(os.PathListSeparator) + value
			}
			env[i] = "PATH=" + dir
			return env
		}
	}
	return append(env, "PATH="+dir)
}

// CheckDocker runs `docker version` and `docker compose version`, each with a
// timeout and no shell.
func CheckDocker(ctx context.Context) DockerCheck {
	if _, _, found := findDocker(); !found {
		return DockerCheck{DockerMissing, "Docker is not installed. Install Docker Desktop (macOS) or Docker Engine with the Compose plugin (Linux), then run Factory again."}
	}
	if err := runDocker(ctx, "version", "--format", "{{.Server.Version}}"); err != nil {
		return DockerCheck{DockerNotRunning, "Docker is installed but not running. Start Docker, wait until it is ready, then run Factory again."}
	}
	if err := runDocker(ctx, "compose", "version", "--short"); err != nil {
		return DockerCheck{DockerMissing, "The Docker Compose plugin is missing. Install Docker Compose, then run Factory again."}
	}
	return DockerCheck{DockerOK, "Docker is running."}
}

// problemKind classifies a launcher failure so the status page can show the right screen.
type problemKind string

const (
	problemDockerMissing    problemKind = "docker_missing"
	problemDockerNotRunning problemKind = "docker_not_running"
	problemPort             problemKind = "port"
	problemDownload         problemKind = "download"
	problemFailed           problemKind = "failed"
)

// startError wraps a failure with its kind. Its message is the wrapped error's.
type startError struct {
	kind problemKind
	err  error
}

func (e *startError) Error() string { return e.err.Error() }

func (e *startError) Unwrap() error { return e.err }

// problemOf returns the kind of a Start failure, or problemFailed for any other error.
func problemOf(err error) problemKind {
	var start *startError
	if errors.As(err, &start) {
		return start.kind
	}
	return problemFailed
}

// runDocker runs one quiet docker command and reports only whether it succeeded.
func runDocker(parent context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, dockerCheckTimeout)
	defer cancel()
	command := dockerCommand(ctx, nil, args...)
	command.WaitDelay = 2 * time.Second
	return command.Run()
}
