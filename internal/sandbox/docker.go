package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrTimeout reports a run stopped because it ran longer than its run timeout
// or a stream stalled longer than its idle timeout.
var ErrTimeout = errors.New("sandbox run timed out")

const (
	// ScratchDir is the only writable path in a sandbox container.
	ScratchDir = "/work"
	// sandboxID is the numeric user and group every container runs as. It
	// owns the scratch tmpfs.
	sandboxID = "65532"

	labelSandbox    = "factory.sandbox"
	labelJob        = "factory.sandbox.job"
	labelGeneration = "factory.sandbox.generation"
	labelRun        = "factory.sandbox.run"

	dockerCommandTimeout = 30 * time.Second
	killGrace            = 10 * time.Second
	killRetryDelay       = 500 * time.Millisecond
	removeAttempts       = 25
	removeRetryDelay     = 200 * time.Millisecond
	stderrTailBytes      = 1024
)

var (
	imageDigestPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	dockerJobIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	containerIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	networkPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	gatewayTokenChars  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,256}$`)
)

// NoNetwork is the default DockerConfig.Network: loopback only.
const NoNetwork = "none"

// networkCheckFormat reports the properties a gateway network must have: no
// route out, and no host address for the sandbox to reach.
const networkCheckFormat = `internal={{.Internal}} ipv6={{.EnableIPv6}} inhibit_ipv4={{index .Options "com.docker.network.bridge.inhibit_ipv4"}}`

// DockerConfig configures the Docker backend. Zero values take the defaults
// noted on each field; Image has no default.
type DockerConfig struct {
	// Binary is the docker CLI. Default "docker", found on PATH.
	Binary string
	// Image is the helper image, pinned as name@sha256:<digest>. The image
	// must already be present: containers start with --pull=never.
	Image string
	// MemoryBytes caps the container's memory, including its scratch tmpfs.
	// Swap is disabled. Default 4 GiB.
	MemoryBytes int64
	// ScratchBytes caps the tmpfs at ScratchDir. It must be smaller than
	// MemoryBytes, because tmpfs pages count against the memory cap and the
	// agent and its checks need the rest. Default 2 GiB.
	ScratchBytes int64
	// CPUs caps CPU time in cores. Default 1.
	CPUs float64
	// PIDs caps processes and threads. Default 256.
	PIDs int
	// RunTimeout bounds the whole run, from Start to the end of the result
	// stream. Default 30 minutes.
	RunTimeout time.Duration
	// IdleTimeout bounds each stall while the snapshot is written and, once
	// the first result byte arrives, each stall in the result stream. Default
	// 2 minutes.
	IdleTimeout time.Duration
	// Network is NoNetwork (the default), or the name of a Docker network
	// where the model gateway is the only other endpoint. With a network,
	// every job must carry gateway access, and Start refuses the network
	// unless it is internal (no route out) and the host has no address on it:
	//
	//	docker network create --internal --opt com.docker.network.bridge.inhibit_ipv4=true NAME
	Network string
}

// Docker runs each attempt in a fresh, locked-down container through the
// docker CLI. See docs/roadmap/docker-sandbox-execution.md for the flags.
type Docker struct {
	cfg DockerConfig
}

// NewDocker checks cfg and fills its defaults. It refuses an image that is not
// pinned by digest.
func NewDocker(cfg DockerConfig) (*Docker, error) {
	if !imageDigestPattern.MatchString(cfg.Image) {
		return nil, fmt.Errorf("sandbox image %q must be pinned as name@sha256:<digest>", cfg.Image)
	}
	if cfg.MemoryBytes < 0 || cfg.ScratchBytes < 0 || cfg.CPUs < 0 || cfg.PIDs < 0 || cfg.RunTimeout < 0 || cfg.IdleTimeout < 0 {
		return nil, errors.New("sandbox limits and timeouts must not be negative")
	}
	if cfg.Binary == "" {
		cfg.Binary = "docker"
	}
	if cfg.Network == "" {
		cfg.Network = NoNetwork
	}
	if !networkPattern.MatchString(cfg.Network) || cfg.Network == "host" || cfg.Network == "bridge" {
		return nil, fmt.Errorf("sandbox network %q must be %q or the name of an internal network", cfg.Network, NoNetwork)
	}
	if cfg.MemoryBytes == 0 {
		cfg.MemoryBytes = 4 << 30
	}
	if cfg.ScratchBytes == 0 {
		cfg.ScratchBytes = 2 << 30
	}
	if cfg.ScratchBytes >= cfg.MemoryBytes {
		return nil, errors.New("sandbox scratch space must be smaller than its memory, which the scratch tmpfs counts against")
	}
	if cfg.CPUs == 0 {
		cfg.CPUs = 1
	}
	if cfg.PIDs == 0 {
		cfg.PIDs = 256
	}
	if cfg.RunTimeout == 0 {
		cfg.RunTimeout = 30 * time.Minute
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 2 * time.Minute
	}
	return &Docker{cfg: cfg}, nil
}

// runArgs is the full docker command line for one run. The container gets no
// environment, mounts, devices, or network beyond what is listed here.
// Environment flags carry names only: the docker CLI copies their values from
// its own environment, so the token is not on the command line.
func (d *Docker) runArgs(job Job, name string, labels []string, envNames []string) []string {
	args := []string{"run", "--interactive", "--rm", "--pull=never", "--name=" + name}
	for _, label := range labels {
		args = append(args, "--label="+label)
	}
	args = append(args,
		"--user="+sandboxID+":"+sandboxID,
		"--read-only",
		"--tmpfs="+ScratchDir+":rw,noexec,nosuid,nodev,size="+strconv.FormatInt(d.cfg.ScratchBytes, 10)+",mode=0700,uid="+sandboxID+",gid="+sandboxID,
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--network="+d.cfg.Network,
	)
	for _, env := range envNames {
		args = append(args, "--env="+env)
	}
	return append(args,
		"--ipc=private",
		"--pids-limit="+strconv.Itoa(d.cfg.PIDs),
		"--memory="+strconv.FormatInt(d.cfg.MemoryBytes, 10),
		"--memory-swap="+strconv.FormatInt(d.cfg.MemoryBytes, 10),
		"--cpus="+strconv.FormatFloat(d.cfg.CPUs, 'f', -1, 64),
		"--log-driver=none",
		d.cfg.Image,
		"--job-id="+job.ID,
		"--generation="+strconv.FormatInt(job.Generation, 10),
	)
}

// Start launches the container and streams the whole snapshot frame into it.
// If anything fails, Start removes the container before it returns.
func (d *Docker) Start(ctx context.Context, job Job, snapshot io.Reader) (Handle, error) {
	if !dockerJobIDPattern.MatchString(job.ID) || len(job.ID) > maxJobIDBytes || job.Generation < 0 {
		return nil, errors.New("sandbox job needs an ID of letters, digits, '.', '_' or '-' and a non-negative generation")
	}
	env, err := d.gatewayEnv(job.Gateway)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	run := hex.EncodeToString(id[:])
	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		stdinRead.Close()
		stdinWrite.Close()
		return nil, err
	}
	h := &dockerHandle{
		docker:      d,
		labels:      []string{labelSandbox + "=true", labelJob + "=" + job.ID, labelGeneration + "=" + strconv.FormatInt(job.Generation, 10), labelRun + "=" + run},
		name:        "factory-sandbox-" + run,
		maxResult:   int64(frameHeadPrefix+maxJobIDBytes+digestBytes) + ResultLimits().rawTarBytes(),
		stderr:      &tailBuffer{max: stderrTailBytes},
		done:        make(chan struct{}),
		idleTimeout: d.cfg.IdleTimeout,
	}
	var envNames []string
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		envNames = append(envNames, name)
	}
	h.cmd = exec.Command(d.cfg.Binary, d.runArgs(job, h.name, h.labels, envNames)...)
	if len(env) > 0 {
		h.cmd.Env = dockerCLIEnv(env)
	}
	h.cmd.Stdin = stdinRead
	h.cmd.Stdout = stdoutWrite
	h.cmd.Stderr = h.stderr
	startErr := h.cmd.Start()
	stdinRead.Close()
	stdoutWrite.Close()
	if startErr != nil {
		stdinWrite.Close()
		stdoutRead.Close()
		return nil, fmt.Errorf("start sandbox container: %w", startErr)
	}
	go h.collect(stdoutRead)
	go h.supervise(d.cfg.RunTimeout)
	if err := h.send(ctx, snapshot, stdinWrite); err != nil {
		h.stop(err)
		<-h.done
		return nil, errors.Join(fmt.Errorf("%w%s", err, h.stderr.describe()), h.Cleanup())
	}
	return h, nil
}

// gatewayEnv checks the run's gateway access against the configured network
// and returns the container's whole added environment: the gateway's routes
// as the provider SDKs' base URLs, and the attempt token as their key. The
// routes are the model gateway's (internal/gateway). Without a network there
// is no gateway access and no environment.
func (d *Docker) gatewayEnv(access GatewayAccess) ([]string, error) {
	if d.cfg.Network == NoNetwork {
		if access != (GatewayAccess{}) {
			return nil, errors.New("sandbox has no network, so it cannot take gateway access")
		}
		return nil, nil
	}
	u, err := url.Parse(access.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("sandbox gateway URL must be an http or https origin")
	}
	if !gatewayTokenChars.MatchString(access.Token) {
		return nil, errors.New("sandbox gateway token must be 1 to 256 letters, digits, '.', '_' or '-'")
	}
	out, err := d.command("network", "inspect", "--format="+networkCheckFormat, d.cfg.Network)
	if err != nil {
		return nil, fmt.Errorf("check sandbox network: %w", err)
	}
	if strings.TrimSpace(string(out)) != "internal=true ipv6=false inhibit_ipv4=true" {
		return nil, fmt.Errorf("sandbox network %q must be internal, without IPv6, and give the host no address; create it with docker network create --internal --opt com.docker.network.bridge.inhibit_ipv4=true", d.cfg.Network)
	}
	return []string{
		"ANTHROPIC_BASE_URL=" + access.URL + "/anthropic",
		"ANTHROPIC_API_KEY=" + access.Token,
		"OPENAI_BASE_URL=" + access.URL + "/openai/v1",
		"OPENAI_API_KEY=" + access.Token,
	}, nil
}

// dockerCLIEnv is the docker CLI's environment for a run with env: the
// worker's own environment with env's names replaced, so a key the worker
// holds under the same name can never be copied into the container.
func dockerCLIEnv(env []string) []string {
	replaced := map[string]bool{}
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		replaced[name] = true
	}
	var out []string
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); !replaced[name] {
			out = append(out, entry)
		}
	}
	return append(out, env...)
}

type dockerHandle struct {
	docker      *Docker
	cmd         *exec.Cmd
	labels      []string
	name        string
	maxResult   int64
	idleTimeout time.Duration
	stderr      *tailBuffer

	mu     sync.Mutex
	reason error // why the run was stopped, or errFinished once it ended

	done   chan struct{} // closed once the CLI has exited and stdout is drained
	result *os.File      // the result frame, in an unlinked temporary file
	size   int64
	err    error

	cleanup sync.Mutex
}

// send copies the snapshot into the container's standard input and closes it,
// which is how the helper sees the end of the frame.
func (h *dockerHandle) send(ctx context.Context, snapshot io.Reader, stdin *os.File) error {
	copied := make(chan error, 1)
	go func() {
		err := copyWithIdleTimeout(stdin, snapshot, h.idleTimeout)
		if closeErr := stdin.Close(); err == nil {
			err = closeErr
		}
		copied <- err
	}()
	select {
	case err := <-copied:
		if err != nil {
			return fmt.Errorf("send snapshot to sandbox: %w", err)
		}
		return nil
	case <-ctx.Done():
		// Unblock a pending write; Run closes the snapshot once Start returns,
		// which ends a pending read.
		_ = stdin.SetWriteDeadline(time.Unix(1, 0))
		return ctx.Err()
	}
}

func copyWithIdleTimeout(dst *os.File, src io.Reader, idle time.Duration) error {
	buf := make([]byte, 64<<10)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if err := dst.SetWriteDeadline(time.Now().Add(idle)); err != nil {
				return err
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				if errors.Is(err, os.ErrDeadlineExceeded) {
					return fmt.Errorf("%w: snapshot stream idle for %s", ErrTimeout, idle)
				}
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// collect reads the result frame, then reaps the docker CLI.
func (h *dockerHandle) collect(stdout *os.File) {
	result, size, readErr := h.readResult(stdout)
	if readErr != nil {
		h.stop(readErr)
	}
	stdout.Close()
	waitErr := h.cmd.Wait()
	h.mu.Lock()
	reason := h.reason
	h.reason = errFinished
	h.mu.Unlock()
	switch {
	case reason != nil:
		h.err = reason
	case readErr != nil:
		h.err = readErr
	case waitErr != nil:
		h.err = fmt.Errorf("sandbox container failed: %v%s", waitErr, h.stderr.describe())
	default:
		h.result, h.size = result, size
	}
	if h.result == nil && result != nil {
		result.Close()
	}
	close(h.done)
}

// errFinished marks a run that has ended, so a later stop changes nothing.
var errFinished = errors.New("sandbox run finished")

// readResult copies standard output to its end into a temporary file, so a
// result frame of up to maxResult bytes never sits in the worker's memory.
// The file is unlinked at once and closed by Cleanup. The helper writes only
// at the end of the run, so the idle timeout starts with the first byte.
func (h *dockerHandle) readResult(stdout *os.File) (*os.File, int64, error) {
	file, err := os.CreateTemp("", "factory-sandbox-result-")
	if err != nil {
		return nil, 0, err
	}
	if err := os.Remove(file.Name()); err != nil {
		file.Close()
		return nil, 0, err
	}
	var size int64
	buf := make([]byte, 64<<10)
	for {
		n, err := stdout.Read(buf)
		if size+int64(n) > h.maxResult {
			return file, 0, fmt.Errorf("%w: result stream is larger than %d bytes", ErrLimit, h.maxResult)
		}
		if _, writeErr := file.Write(buf[:n]); writeErr != nil {
			return file, 0, fmt.Errorf("store sandbox result: %w", writeErr)
		}
		size += int64(n)
		if errors.Is(err, io.EOF) {
			return file, size, nil
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return file, 0, fmt.Errorf("%w: result stream idle for %s", ErrTimeout, h.idleTimeout)
		}
		if err != nil {
			return file, 0, fmt.Errorf("read sandbox result: %w", err)
		}
		if size > 0 {
			if err := stdout.SetReadDeadline(time.Now().Add(h.idleTimeout)); err != nil {
				return file, 0, err
			}
		}
	}
}

func (h *dockerHandle) supervise(runTimeout time.Duration) {
	timer := time.NewTimer(runTimeout)
	defer timer.Stop()
	select {
	case <-h.done:
	case <-timer.C:
		h.stop(fmt.Errorf("%w: run exceeded %s", ErrTimeout, runTimeout))
	}
}

// stop records why the run is being stopped and kills the container. Only the
// first reason counts, and a finished run is left alone.
func (h *dockerHandle) stop(reason error) {
	h.mu.Lock()
	if h.reason != nil {
		h.mu.Unlock()
		return
	}
	h.reason = reason
	h.mu.Unlock()
	go h.kill()
}

// kill stops the container through the daemon, which also removes it because
// of --rm. Killing only the CLI would leave the container running, so the CLI
// is killed only if it has not exited within killGrace. The kill is repeated
// because a stop can arrive before the daemon has created the container.
func (h *dockerHandle) kill() {
	grace := time.NewTimer(killGrace)
	defer grace.Stop()
	for {
		_, _ = h.docker.command("kill", "--signal=KILL", h.name)
		select {
		case <-h.done:
			return
		case <-grace.C:
			_ = h.cmd.Process.Kill()
			return
		case <-time.After(killRetryDelay):
		}
	}
}

func (h *dockerHandle) Wait(ctx context.Context) (io.ReadCloser, error) {
	select {
	case <-h.done:
	case <-ctx.Done():
		h.stop(ctx.Err())
		<-h.done
	}
	if h.err != nil {
		return nil, h.err
	}
	return io.NopCloser(io.NewSectionReader(h.result, 0, h.size)), nil
}

func (h *dockerHandle) Cancel() { h.stop(ErrCanceled) }

// Cleanup stops the run, waits for the CLI, then removes any container that
// carries all of this run's labels. A container that is already gone counts
// as removed.
func (h *dockerHandle) Cleanup() error {
	h.stop(ErrCanceled)
	<-h.done
	h.cleanup.Lock()
	defer h.cleanup.Unlock()
	if h.result != nil {
		h.result.Close()
	}
	for attempt := 1; ; attempt++ {
		ids, err := h.containers()
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if attempt > removeAttempts {
			return fmt.Errorf("sandbox container %s is still present after cleanup", h.name)
		}
		// A container that --rm is already removing makes this fail; the next
		// listing shows whether it is gone.
		if _, err := h.docker.command(append([]string{"rm", "--force"}, ids...)...); err != nil {
			time.Sleep(removeRetryDelay)
		}
	}
}

// containers lists the IDs of containers that carry every label of this run.
func (h *dockerHandle) containers() ([]string, error) {
	args := []string{"ps", "--all", "--quiet", "--no-trunc"}
	for _, label := range h.labels {
		args = append(args, "--filter=label="+label)
	}
	out, err := h.docker.command(args...)
	if err != nil {
		return nil, fmt.Errorf("list sandbox containers: %w", err)
	}
	ids := strings.Fields(string(out))
	for _, id := range ids {
		if !containerIDPattern.MatchString(id) {
			return nil, fmt.Errorf("docker listed an unexpected container ID %q", id)
		}
	}
	return ids, nil
}

// command runs a short docker CLI command and returns its standard output.
func (d *Docker) command(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.cfg.Binary, args...)
	stderr := &tailBuffer{max: stderrTailBytes}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %v%s", args[0], err, stderr.describe())
	}
	return out, nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu   sync.Mutex
	max  int
	data []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > t.max {
		t.data = t.data[len(t.data)-t.max:]
	}
	return len(p), nil
}

// describe renders the tail as printable text for an error message. It may
// come from the sandbox, so everything outside printable ASCII is replaced.
func (t *tailBuffer) describe() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	text := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return ' '
		}
		return r
	}, string(t.data))
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	return ": " + text
}
