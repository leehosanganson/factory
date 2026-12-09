package launcher

import (
	"context"
	"errors"
	"os/exec"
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

// CheckDocker runs `docker version` and `docker compose version`, each with a
// timeout and no shell.
func CheckDocker(ctx context.Context) DockerCheck {
	if _, err := exec.LookPath("docker"); err != nil {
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
	command := exec.CommandContext(ctx, "docker", args...)
	command.WaitDelay = 2 * time.Second
	return command.Run()
}
