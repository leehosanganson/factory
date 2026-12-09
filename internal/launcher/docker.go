package launcher

import (
	"context"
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

// runDocker runs one quiet docker command and reports only whether it succeeded.
func runDocker(parent context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, dockerCheckTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "docker", args...)
	command.WaitDelay = 2 * time.Second
	return command.Run()
}
