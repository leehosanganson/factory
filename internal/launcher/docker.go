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
	// problemDockerStopped is Docker stopping while Factory was starting.
	problemDockerStopped problemKind = "docker_stopped"
	problemPort          problemKind = "port"
	problemDownload      problemKind = "download"
	// problemDiskFull is Docker reporting that the disk is full.
	problemDiskFull problemKind = "disk_full"
	// problemNotReady is the stack not becoming ready, after `up --wait` fails.
	problemNotReady problemKind = "not_ready"
	// problemSettings is a FACTORY_* setting that cannot be used.
	problemSettings problemKind = "settings"
	problemFailed   problemKind = "failed"
)

// startError wraps a failure with its kind. Its message is the wrapped error's.
type startError struct {
	kind problemKind
	// port is the UI port another program holds, for problemPort. Zero means
	// that no port was free in the search.
	port int
	err  error
}

func (e *startError) Error() string { return e.err.Error() }

func (e *startError) Unwrap() error { return e.err }

// startFailure returns the Start failure in err, or nil for any other error.
func startFailure(err error) *startError {
	var start *startError
	if errors.As(err, &start) {
		return start
	}
	return nil
}

// problemOf returns the kind of a Start failure, or problemFailed for any other error.
func problemOf(err error) problemKind {
	if start := startFailure(err); start != nil {
		return start.kind
	}
	return problemFailed
}

// outOfSpaceText is the message Docker and the kernel print when a disk is full.
const outOfSpaceText = "no space left on device"

// outputReportsOutOfSpace reports whether one line of command output says the disk is full.
func outputReportsOutOfSpace(line string) bool {
	return strings.Contains(strings.ToLower(line), outOfSpaceText)
}

// stepProblem picks the problem for a failed Docker step from the Docker check
// made after the failure and whether the step's output reported a full disk.
// A stopped daemon outranks the step, because it makes any step fail. Anything
// else keeps the kind the step names.
func stepProblem(docker DockerState, outOfSpace bool, fallback problemKind) problemKind {
	switch {
	case docker == DockerMissing:
		return problemDockerMissing
	case docker == DockerNotRunning:
		return problemDockerStopped
	case outOfSpace:
		return problemDiskFull
	}
	return fallback
}

// failStep wraps the error of a Docker step that failed. It checks Docker
// again first, so a Docker that stopped mid-start is reported as such.
func failStep(ctx context.Context, session *session, fallback problemKind, err error) error {
	kind := stepProblem(CheckDocker(ctx).State, session.reportedOutOfSpace(), fallback)
	return &startError{kind: kind, err: err}
}

// runDocker runs one quiet docker command and reports only whether it succeeded.
func runDocker(parent context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, dockerCheckTimeout)
	defer cancel()
	command := dockerCommand(ctx, nil, args...)
	command.WaitDelay = 2 * time.Second
	return command.Run()
}
