package sandbox

import (
	"cmp"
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
	labelWorker     = "factory.sandbox.worker"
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
	imageDigestPattern = regexp.MustCompile(`^([a-z0-9][a-z0-9._/:-]*@)?sha256:[0-9a-f]{64}$`)
	dockerJobIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	containerIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	networkPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	runtimePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	workerIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	gatewayTokenChars  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,256}$`)
)

// NoNetwork is the network of a run without gateway access: loopback only.
const NoNetwork = "none"

// networkCheckFormat reports the properties a gateway network must have: no
// route out, and no host address for the sandbox to reach.
const networkCheckFormat = `internal={{.Internal}} ipv6={{.EnableIPv6}} inhibit_ipv4={{index .Options "com.docker.network.bridge.inhibit_ipv4"}}`

// DockerConfig configures the Docker backend. Zero values take the defaults
// noted on each field; Image has no default.
type DockerConfig struct {
	// Binary is the docker CLI. Default "docker", found on PATH.
	Binary string
	// Image is the helper image, pinned as name@sha256:<digest> or by its
	// image ID, sha256:<id>. Docker resolves sha256:<id> only as an image ID,
	// never as a tag of a repository named sha256, so it always names the
	// image whose content hashes to it. The image must already be present:
	// containers start with --pull=never.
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
	// Runtime is the OCI runtime for containers, such as "runsc" for gVisor.
	// Default: the daemon's default runtime. Preflight picks it.
	Runtime string
	// WorkerID, when set, labels every container and network this worker
	// creates, so Sweep can remove this worker's leftovers and no other's.
	WorkerID string
	// Gateway is the model gateway's container name. CreateNetwork connects
	// it to each attempt network, where it is the sandbox's only peer.
	Gateway string
}

// Docker runs each attempt in a fresh, locked-down container through the
// docker CLI. See docs/roadmap/docker-sandbox-execution.md for the flags.
type Docker struct {
	cfg DockerConfig
}

// NewDocker checks cfg and fills its defaults. It refuses an image that is not
// pinned by digest or image ID.
func NewDocker(cfg DockerConfig) (*Docker, error) {
	if !imageDigestPattern.MatchString(cfg.Image) {
		return nil, fmt.Errorf("sandbox image %q must be pinned as name@sha256:<digest> or by its image ID, sha256:<id>", cfg.Image)
	}
	if cfg.MemoryBytes < 0 || cfg.ScratchBytes < 0 || cfg.CPUs < 0 || cfg.PIDs < 0 || cfg.RunTimeout < 0 || cfg.IdleTimeout < 0 {
		return nil, errors.New("sandbox limits and timeouts must not be negative")
	}
	if cfg.Binary == "" {
		cfg.Binary = "docker"
	}
	if cfg.Runtime != "" && !runtimePattern.MatchString(cfg.Runtime) {
		return nil, fmt.Errorf("sandbox runtime %q must be a runtime name such as runsc or runc", cfg.Runtime)
	}
	if cfg.WorkerID != "" && !workerIDPattern.MatchString(cfg.WorkerID) {
		return nil, fmt.Errorf("sandbox worker ID %q must be 1 to 64 letters, digits, '.', '_' or '-'", cfg.WorkerID)
	}
	if cfg.Gateway != "" && !networkPattern.MatchString(cfg.Gateway) {
		return nil, fmt.Errorf("sandbox gateway container %q must be a container name", cfg.Gateway)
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
// its own environment, or reads them from envFile, so the token is not on the
// command line.
func (d *Docker) runArgs(job Job, name string, labels []string, envFile string, envNames []string) []string {
	args := []string{"run", "--interactive", "--rm", "--pull=never"}
	if d.cfg.Runtime != "" {
		args = append(args, "--runtime="+d.cfg.Runtime)
	}
	args = append(args, "--name="+name)
	for _, label := range labels {
		args = append(args, "--label="+label)
	}
	args = append(args,
		"--user="+sandboxID+":"+sandboxID,
		"--read-only",
		"--tmpfs="+ScratchDir+":rw,nosuid,nodev,size="+strconv.FormatInt(d.cfg.ScratchBytes, 10)+",mode=0700,uid="+sandboxID+",gid="+sandboxID,
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--network="+cmp.Or(job.Gateway.Network, NoNetwork),
	)
	if !job.CheckDeadline.IsZero() {
		args = append(args, "--env=FACTORY_CHECK_DEADLINE="+job.CheckDeadline.UTC().Format(time.RFC3339Nano))
	}
	if envFile != "" {
		args = append(args, "--env-file="+envFile)
	}
	for _, env := range envNames {
		args = append(args, "--env="+env)
	}
	return append(args,
		"--sysctl=net.ipv6.conf.all.disable_ipv6=1",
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
	env, err := d.gatewayEnv(job.Gateway, job.LoginEnv)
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
		labels:      d.labels(job.ID, job.Generation, run),
		name:        "factory-sandbox-" + run,
		maxResult:   int64(frameHeadPrefix+maxJobIDBytes+digestBytes) + ResultLimits().rawTarBytes(),
		stderr:      &tailBuffer{max: stderrTailBytes},
		done:        make(chan struct{}),
		idleTimeout: d.cfg.IdleTimeout,
	}
	// A proxy variable in the docker CLI's own environment would also proxy
	// the CLI's calls to the daemon, so it reaches the container from a
	// private file instead, and the CLI keeps the worker's proxy settings.
	var named, proxies, envNames []string
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasSuffix(strings.ToUpper(name), "_PROXY") {
			proxies = append(proxies, entry)
			continue
		}
		named = append(named, entry)
		envNames = append(envNames, name)
	}
	envNames = append(envNames, job.LoginEnv...)
	if len(proxies) > 0 {
		if h.envFile, err = writeEnvFile(proxies); err != nil {
			stdinRead.Close()
			stdinWrite.Close()
			stdoutRead.Close()
			stdoutWrite.Close()
			return nil, err
		}
	}
	h.cmd = exec.Command(d.cfg.Binary, d.runArgs(job, h.name, h.labels, h.envFile, envNames)...)
	if len(named) > 0 {
		h.cmd.Env = dockerCLIEnv(named)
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
		h.removeEnvFile()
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

// labels are the labels of one run's container or one attempt network.
func (d *Docker) labels(jobID string, generation int64, run string) []string {
	labels := []string{labelSandbox + "=true"}
	if d.cfg.WorkerID != "" {
		labels = append(labels, labelWorker+"="+d.cfg.WorkerID)
	}
	return append(labels, labelJob+"="+jobID, labelGeneration+"="+strconv.FormatInt(generation, 10), labelRun+"="+run)
}

// gatewayEnv checks the run's gateway access, its network, and any login
// names, and returns the container's added environment apart from the login:
// the gateway's routes as the provider SDKs' base URLs, and the attempt token
// as their key. The routes are the model gateway's (internal/gateway). With a
// login it is only HTTPS_PROXY, the gateway with the token as its password,
// so nothing points the agent away from its own login. Without gateway access
// the run has no network and no environment.
func (d *Docker) gatewayEnv(access GatewayAccess, login []string) ([]string, error) {
	for _, name := range login {
		if err := checkLoginName(name); err != nil {
			return nil, err
		}
	}
	if access == (GatewayAccess{}) {
		if len(login) > 0 {
			return nil, errors.New("an operator login needs the model gateway's tunnel")
		}
		return nil, nil
	}
	if !networkPattern.MatchString(access.Network) || access.Network == NoNetwork || access.Network == "host" || access.Network == "bridge" {
		return nil, errors.New("sandbox gateway access needs the attempt's own internal network")
	}
	u, err := url.Parse(access.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("sandbox gateway URL must be an http or https origin")
	}
	if !gatewayTokenChars.MatchString(access.Token) {
		return nil, errors.New("sandbox gateway token must be 1 to 256 letters, digits, '.', '_' or '-'")
	}
	if err := d.checkNetwork(context.Background(), access.Network); err != nil {
		return nil, err
	}
	if len(login) > 0 {
		proxy := url.URL{Scheme: u.Scheme, User: url.UserPassword("factory", access.Token), Host: u.Host}
		return []string{"HTTPS_PROXY=" + proxy.String()}, nil
	}
	return []string{
		"ANTHROPIC_BASE_URL=" + access.URL + "/anthropic",
		"ANTHROPIC_API_KEY=" + access.Token,
		"OPENAI_BASE_URL=" + access.URL + "/openai/v1",
		"OPENAI_API_KEY=" + access.Token,
		"GOOGLE_GEMINI_BASE_URL=" + access.URL + "/google",
		"GEMINI_API_KEY=" + access.Token,
	}, nil
}

// writeEnvFile writes env, NAME=value lines, to a new file only this user can
// read, for docker run's --env-file. The docker CLI reads it at some point
// after it starts, so the run removes it once the CLI has exited. Until then
// it holds no more than the CLI's own environment would, for the same user.
func writeEnvFile(env []string) (string, error) {
	f, err := os.CreateTemp("", "factory-sandbox-env-")
	if err != nil {
		return "", fmt.Errorf("sandbox environment file: %w", err)
	}
	_, writeErr := io.WriteString(f, strings.Join(env, "\n")+"\n")
	if err := errors.Join(writeErr, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("sandbox environment file: %w", err)
	}
	return f.Name(), nil
}

// removeEnvFile removes the run's env file, if it has one.
func (h *dockerHandle) removeEnvFile() {
	if h.envFile != "" {
		os.Remove(h.envFile)
	}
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
	// envFile holds the variables the docker CLI must not use itself, until
	// the CLI exits; see writeEnvFile.
	envFile string

	mu     sync.Mutex
	reason error // why the run was stopped, or errFinished once it ended

	done   chan struct{} // closed once the CLI has exited and stdout is drained
	result *os.File      // the result frame, in an unlinked temporary file
	size   int64
	err    error

	terminate sync.Once // sends SIGTERM once; see Stop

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
	h.removeEnvFile()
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

// Stop sends SIGTERM to the container's first process, which passes it to the
// helper. A helper that does not know the request ends without a result, as a
// killed one does. The signal is repeated only until it is delivered, because
// a stop can arrive before the daemon has created the container.
func (h *dockerHandle) Stop() {
	h.terminate.Do(func() {
		go func() {
			for h.running() {
				if _, err := h.docker.command("kill", "--signal=TERM", h.name); err == nil {
					return
				}
				select {
				case <-h.done:
				case <-time.After(killRetryDelay):
				}
			}
		}()
	})
}

// running reports whether the run has neither ended nor been stopped.
func (h *dockerHandle) running() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reason == nil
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
		ids, err := h.containers(context.Background())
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
func (h *dockerHandle) containers(ctx context.Context) ([]string, error) {
	args := []string{"ps", "--all", "--quiet", "--no-trunc"}
	for _, label := range h.labels {
		args = append(args, "--filter=label="+label)
	}
	out, err := h.docker.commandContext(ctx, dockerCommandTimeout, args...)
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

// Ping checks that the docker CLI reaches the daemon. It is cheap enough to
// run every few seconds.
func (d *Docker) Ping(ctx context.Context) error {
	_, err := d.commandContext(ctx, dockerCommandTimeout, "version", "--format={{.Server.Version}}")
	return err
}

// command runs a short docker CLI command and returns its standard output.
func (d *Docker) command(args ...string) ([]byte, error) {
	return d.commandContext(context.Background(), dockerCommandTimeout, args...)
}

// commandContext is command bounded by ctx and timeout.
func (d *Docker) commandContext(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.cfg.Binary, args...)
	stderr := &tailBuffer{max: stderrTailBytes}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("docker %s: %w", args[0], ctxErr)
		}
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
