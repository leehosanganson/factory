// Package launcher starts the local Factory Compose stack for a first run
// without a terminal: it prepares a private state directory, picks a free
// port, pulls and starts the Factory images, and opens the browser setup page.
package launcher

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/localstack"
)

const (
	// DefaultProject is the Compose project name, distinct from the project
	// `make up` creates from the repository directory.
	DefaultProject = "factory-desktop"
	// DefaultRegistry is where the release workflow publishes the images.
	DefaultRegistry = "ghcr.io/leehosanganson"
	// DefaultPort is the first port tried for the browser UI.
	DefaultPort = 8443
	// DefaultPortAttempts bounds how many consecutive ports are tried.
	DefaultPortAttempts = 10
	// devTag is the image tag for images built locally with docker build.
	devTag       = "dev"
	probeTimeout = 3 * time.Second
)

var (
	tagPattern      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	registryPattern = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)
	projectPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	// releaseVersion matches a tagged build such as v1.2.3 or v1.2.3-rc.1. Git
	// descriptions with commits or a dirty tree contain another hyphen, so they
	// do not match.
	releaseVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)
)

// Options configures one launcher command. The zero value is not usable; use
// OptionsFromEnv for a real run.
type Options struct {
	// Home is the state directory. It holds runtime/, .env, the Compose file and launcher.log.
	Home string
	// Project is the Compose project name.
	Project string
	// Version is the build version, used as the image tag when ImageTag is empty.
	Version string
	// ImageTag is FACTORY_IMAGE_TAG; empty means Version.
	ImageTag string
	// Registry is FACTORY_REGISTRY, the image name prefix.
	Registry string
	// UIPort is FACTORY_UI_PORT; empty chooses a port or reuses the recorded one.
	UIPort string
	// ProjectsDir is the absolute projects folder Factory manages. It is created
	// if missing and recorded as FACTORY_PROJECTS_DIR in the state .env.
	ProjectsDir string
	// projectsDirFromProcess is true when FACTORY_PROJECTS_DIR came from the process
	// environment, which outranks the value recorded in the state .env.
	projectsDirFromProcess bool
	// SkipPull is FACTORY_SKIP_PULL=1.
	SkipPull bool
	// NoBrowser is FACTORY_NO_BROWSER=1.
	NoBrowser bool
	// PortStart and PortAttempts bound the port search. Zero values mean the defaults.
	PortStart    int
	PortAttempts int
	// UID and GID are the host identity the containers run as, so they can read the private runtime files.
	UID, GID int
	// Out receives progress messages and Compose output.
	Out io.Writer
	// progress is set by RunStatusPage. Start then reports each step to the page,
	// and the page opens Factory itself. Nil on the terminal route.
	progress *statusPage
}

// OptionsFromEnv reads the FACTORY_* variables the launcher documents.
func OptionsFromEnv(getenv func(string) string, version string) (Options, error) {
	home := getenv("FACTORY_HOME")
	if home == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return Options{}, fmt.Errorf("find configuration directory: %w", err)
		}
		home = filepath.Join(configDir, "Factory")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return Options{}, fmt.Errorf("FACTORY_HOME: %w", err)
	}
	options := Options{
		Home:      home,
		Project:   DefaultProject,
		Version:   version,
		ImageTag:  getenv("FACTORY_IMAGE_TAG"),
		Registry:  DefaultRegistry,
		SkipPull:  getenv("FACTORY_SKIP_PULL") == "1",
		NoBrowser: getenv("FACTORY_NO_BROWSER") == "1",
		UID:       os.Getuid(),
		GID:       os.Getgid(),
		Out:       os.Stdout,
	}
	if project := getenv("FACTORY_PROJECT"); project != "" {
		options.Project = project
	}
	if registry := getenv("FACTORY_REGISTRY"); registry != "" {
		options.Registry = registry
	}
	if port := getenv("FACTORY_UI_PORT"); port != "" {
		if _, err := parsePort(port); err != nil {
			return Options{}, err
		}
		options.UIPort = port
	}
	projects := getenv("FACTORY_PROJECTS_DIR")
	if projects != "" {
		if !filepath.IsAbs(projects) {
			return Options{}, errors.New("FACTORY_PROJECTS_DIR must be an absolute path")
		}
		options.projectsDirFromProcess = true
		options.ProjectsDir = filepath.Clean(projects)
		return options, nil
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return Options{}, fmt.Errorf("find home directory: %w", err)
	}
	options.ProjectsDir = filepath.Join(userHome, ".factory", "projects")
	return options, nil
}

// resolveProjectsDir picks the projects folder for a start. The process environment
// wins, then the value already recorded in the state .env, then the default. A recorded
// value is never replaced by the default, so a folder the user chose survives restarts.
func resolveProjectsDir(options Options, recorded string) string {
	if options.projectsDirFromProcess || recorded == "" || !filepath.IsAbs(recorded) {
		return options.ProjectsDir
	}
	return filepath.Clean(recorded)
}

// projectsDisplayPath shortens the projects folder for the page: ~ or ~/... under
// the home folder, and only the folder's name anywhere else. A full host path
// never leaves the launcher.
func projectsDisplayPath(dir, home string) string {
	if home != "" {
		if dir == home {
			return "~"
		}
		if rest, ok := strings.CutPrefix(dir, home+string(filepath.Separator)); ok {
			return "~/" + filepath.ToSlash(rest)
		}
	}
	return filepath.Base(dir)
}

// userHomeDir returns the user's home folder, or empty when it is unknown.
func userHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// ensureProjectsRoot creates the projects folder when it is missing. Factory
// writes only under this root, so the launcher creates nothing else on the host.
func ensureProjectsRoot(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

func parsePort(text string) (int, error) {
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("FACTORY_UI_PORT must be a port number from 1 to 65535, not %q", text)
	}
	return port, nil
}

// resolveSettings checks the names and tag that reach Compose and applies the
// rule that a development build needs an explicit image tag.
func resolveSettings(options Options) (tag string, err error) {
	if !projectPattern.MatchString(options.Project) {
		return "", fmt.Errorf("FACTORY_PROJECT %q must be lowercase letters, digits, dashes or underscores", options.Project)
	}
	if !registryPattern.MatchString(options.Registry) {
		return "", fmt.Errorf("FACTORY_REGISTRY %q is not a valid image name prefix", options.Registry)
	}
	if strings.ContainsAny(options.Home, ",:") {
		return "", fmt.Errorf("FACTORY_HOME %q must not contain ',' or ':' because the setup container mounts it", options.Home)
	}
	tag = options.ImageTag
	if tag == "" {
		if !releaseVersion.MatchString(options.Version) || strings.Contains(options.Version, "dirty") {
			return "", errors.New("FACTORY_IMAGE_TAG is required for a development build; set it to the tag of the images you built, for example FACTORY_IMAGE_TAG=dev")
		}
		tag = options.Version
	}
	if !tagPattern.MatchString(tag) {
		return "", fmt.Errorf("FACTORY_IMAGE_TAG %q is not a valid image tag", tag)
	}
	return tag, nil
}

func (o Options) portStart() int {
	if o.PortStart == 0 {
		return DefaultPort
	}
	return o.PortStart
}

func (o Options) portAttempts() int {
	if o.PortAttempts == 0 {
		return DefaultPortAttempts
	}
	return o.PortAttempts
}

// Start prepares the state directory, starts the stack, and opens the browser.
// A healthy stack on the recorded port is not restarted; the browser just opens.
func Start(ctx context.Context, options Options) error {
	if err := localstack.CheckNoRestore(filepath.Join(options.Home, envFileName)); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(options.Home, "installation.json")); !os.IsNotExist(err) {
		return errors.New("this is an installed server; run factory install instead")
	}
	out := outputOf(options)
	options.progress.step(stepDocker)
	tag, err := resolveSettings(options)
	if err != nil {
		return &startError{kind: problemSettings, err: err}
	}
	if err := requireDocker(ctx); err != nil {
		return err
	}
	session, err := openSession(options.Home)
	if err != nil {
		return err
	}
	defer session.Close()
	paths := session.paths()
	session.logf("start: state directory %s, project %s, image tag %s", paths.home, options.Project, tag)

	// A healthy Factory on the explicit or recorded port is reopened before any
	// image pull or setup, so a second start changes nothing.
	known := options.UIPort
	if known == "" {
		known = readEnv(paths.env)["FACTORY_UI_PORT"]
	}
	if known != "" {
		reopen, err := parsePort(known)
		if err != nil {
			return &startError{kind: problemSettings, err: err}
		}
		if isFactory(ctx, reopen) {
			session.logf("start: stack already healthy on port %d; reopening the browser", reopen)
			fmt.Fprintf(out, "Factory is already running at %s\n", uiURL(reopen))
			finish(options, out, session, uiURL(reopen))
			return nil
		}
	}

	// The worker image holds the binary that prepares the runtime, so it is
	// downloaded first and the host needs nothing but Docker.
	worker := imageRef(options.Registry, "worker", tag)
	if !options.SkipPull && (tag != devTag || !imagesPresent(ctx, []string{worker})) {
		options.progress.step(stepDownload)
		fmt.Fprintln(out, "Downloading the Factory worker image. The first start can take several minutes.")
		if err := pullImage(ctx, worker, out, session); err != nil {
			return failStep(ctx, session, problemDownload, fmt.Errorf("download Factory images failed; see %s", paths.log))
		}
	}
	options.progress.step(stepSetup)
	fmt.Fprintln(out, "Preparing Factory's local files and checkout.")
	if err := initRuntime(ctx, paths, worker, options.UID, options.GID, out, session); err != nil {
		return failStep(ctx, session, problemFailed, fmt.Errorf("prepare runtime failed; see %s", paths.log))
	}
	session.secrets = readSecrets(paths.env)
	options.ProjectsDir = resolveProjectsDir(options, readEnv(paths.env)["FACTORY_PROJECTS_DIR"])
	if err := ensureProjectsRoot(options.ProjectsDir); err != nil {
		return failStep(ctx, session, problemFailed, fmt.Errorf("create projects folder %s: %w", options.ProjectsDir, err))
	}
	if err := localstack.SetEnvValue(paths.env, "FACTORY_PROJECTS_DIR", options.ProjectsDir); err != nil {
		return fmt.Errorf("record projects folder: %w", err)
	}
	if err := localstack.SetEnvValue(paths.env, "FACTORY_PROJECTS_DISPLAY", projectsDisplayPath(options.ProjectsDir, userHomeDir())); err != nil {
		return fmt.Errorf("record projects folder name: %w", err)
	}

	port, notice, err := choosePort(options, readEnv(paths.env)["FACTORY_UI_PORT"])
	if err != nil {
		return err
	}
	if notice != "" {
		fmt.Fprintln(out, notice)
		session.logf("port: %s", notice)
	}
	if err := localstack.SetEnvValue(paths.env, "FACTORY_UI_PORT", strconv.Itoa(port)); err != nil {
		return fmt.Errorf("record UI port: %w", err)
	}
	if err := writeComposeFile(paths); err != nil {
		return err
	}
	runner := compose{paths: paths, project: options.Project, registry: options.Registry, tag: tag, port: port, out: out, session: session}
	if !options.SkipPull && (tag != devTag || !imagesPresent(ctx, imageRefs(options.Registry, tag))) {
		options.progress.step(stepDownload)
		fmt.Fprintln(out, "Downloading Factory images. The first start can take several minutes.")
		if err := runner.run(ctx, pullTimeout, "pull"); err != nil {
			return failStep(ctx, session, problemDownload, fmt.Errorf("download Factory images failed; see %s", paths.log))
		}
	} else {
		session.logf("start: skipping image pull (FACTORY_SKIP_PULL or local dev images present)")
	}
	options.progress.step(stepStart)
	fmt.Fprintln(out, "Starting Factory. This can take a minute.")
	if err := runner.run(ctx, upTimeout, "up", "--detach", "--wait", "--no-build"); err != nil {
		return failStep(ctx, session, problemNotReady, fmt.Errorf("Factory did not start; see %s", paths.log))
	}
	session.logf("start: stack healthy on port %d", port)
	fmt.Fprintf(out, "Factory is running at %s\n", uiURL(port))
	finish(options, out, session, uiURL(port))
	return nil
}

// finish hands Factory's address to the person. On the status page the page
// itself redirects there; on the terminal route the browser opens here.
func finish(options Options, out io.Writer, session *session, address string) {
	if options.progress != nil {
		options.progress.ready(address)
		return
	}
	openBrowser(options, out, session, address)
}

// Stop stops the stack and keeps its volumes, so the next start keeps the data.
func Stop(ctx context.Context, options Options) error {
	out := outputOf(options)
	if _, err := os.Stat(filepath.Join(options.Home, envFileName)); err != nil {
		fmt.Fprintf(out, "Nothing to stop: Factory has not been started in %s.\n", options.Home)
		return nil
	}
	if err := requireDocker(ctx); err != nil {
		return err
	}
	session, err := openSession(options.Home)
	if err != nil {
		return err
	}
	defer session.Close()
	paths := session.paths()
	if err := writeComposeFile(paths); err != nil {
		return err
	}
	// down removes containers and networks, never images, so a placeholder tag is enough.
	tag := options.ImageTag
	if tag == "" {
		tag = devTag
	}
	port := DefaultPort
	if recorded := readEnv(paths.env)["FACTORY_UI_PORT"]; recorded != "" {
		if port, err = parsePort(recorded); err != nil {
			return err
		}
	}
	session.logf("stop: stopping project %s, keeping volumes", options.Project)
	runner := compose{paths: paths, project: options.Project, registry: options.Registry, tag: tag, port: port, out: out, session: session}
	if err := runner.run(ctx, downTimeout, "down"); err != nil {
		return fmt.Errorf("stop Factory failed; see %s", paths.log)
	}
	fmt.Fprintf(out, "Factory is stopped. Your data is kept in %s.\n", options.Home)
	return nil
}

// Status prints the browser address and whether it answers.
func Status(ctx context.Context, options Options) error {
	out := outputOf(options)
	envPath := filepath.Join(options.Home, envFileName)
	recorded := readEnv(envPath)["FACTORY_UI_PORT"]
	if recorded == "" {
		fmt.Fprintf(out, "Factory has not been set up in %s. Run factory start.\n", options.Home)
		return errors.New("Factory is not set up")
	}
	port, err := parsePort(recorded)
	if err != nil {
		return err
	}
	check := CheckDocker(ctx)
	fmt.Fprintf(out, "Docker: %s\n", check.Message)
	fmt.Fprintf(out, "Address: %s\n", uiURL(port))
	if check.State != DockerOK {
		return errors.New("Docker is not available, so Factory cannot be checked")
	}
	if !isFactory(ctx, port) {
		if !portFree(port) {
			fmt.Fprintf(out, "Health: port %d is used by something that is not Factory.\n", port)
			return errors.New("the recorded port belongs to another program")
		}
		fmt.Fprintln(out, "Health: not responding; run factory start to bring it up.")
		return errors.New("Factory is not running")
	}
	fmt.Fprintln(out, "Health: running")
	return nil
}

func requireDocker(ctx context.Context) error {
	check := CheckDocker(ctx)
	switch check.State {
	case DockerOK:
		return nil
	case DockerMissing:
		return &startError{kind: problemDockerMissing, err: errors.New(check.Message)}
	default:
		return &startError{kind: problemDockerNotRunning, err: errors.New(check.Message)}
	}
}

// initTimeout bounds the in-container runtime setup, including the first commit.
const initTimeout = 5 * time.Minute

// initRuntime prepares the runtime files and the checkout. It is a variable so
// tests can run the setup in process instead of in a container.
var initRuntime = runInitInWorker

// runInitInWorker runs `factory compose init` inside the worker image as the
// host user, the same way `make up` does. The host's git is never used, so a
// fresh computer needs only Docker. The state directory is mounted at the same
// path, so the paths the setup writes are the host's paths.
func runInitInWorker(ctx context.Context, paths statePaths, image string, uid, gid int, out io.Writer, session *session) error {
	return initWorker(ctx, paths, image, uid, gid, out, session, "--harness", "claude")
}

func initWorker(ctx context.Context, paths statePaths, image string, uid, gid int, out io.Writer, session *session, flags ...string) error {
	args := []string{
		"run", "--rm",
		"--user", fmt.Sprintf("%d:%d", uid, gid),
		"--env", "FACTORY_IMAGE_ROLE=",
		"--env", "HOME=/tmp",
		"--mount", "type=bind,source=" + paths.home + ",target=" + paths.home,
		"--workdir", paths.home,
		"--entrypoint", "/factory",
		image,
		"compose", "init",
		"--runtime-dir", paths.runtime,
		"--env-file", paths.env,
	}
	args = append(args, flags...)
	// Setup output goes to the log only; errors also reach the user.
	return runDockerStreaming(ctx, initTimeout, session, session, io.MultiWriter(session.terminal(out), session), args...)
}

// pullImage downloads one image with docker pull, showing its progress.
func pullImage(ctx context.Context, image string, out io.Writer, session *session) error {
	// Server preflight must not create a state directory or log yet.
	if session.log == nil {
		ctx, cancel := context.WithTimeout(ctx, pullTimeout)
		defer cancel()
		output, err := dockerCommand(ctx, session.dockerEnv, "pull", "--quiet", image).CombinedOutput()
		if err != nil {
			lines := strings.Split(strings.TrimSpace(string(output)), "\n")
			return fmt.Errorf("Docker said: %s", lines[len(lines)-1])
		}
		return nil
	}
	both := io.MultiWriter(session.terminal(out), session)
	return runDockerStreaming(ctx, pullTimeout, session, both, both, "pull", image)
}

// runDockerStreaming runs the docker CLI with no shell and records the command
// in the session log. Output goes to the given writers, which redact secrets.
func runDockerStreaming(ctx context.Context, timeout time.Duration, session *session, stdout, stderr io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := dockerCommand(ctx, session.dockerEnv, args...)
	command.WaitDelay = 5 * time.Second
	command.Stdout = stdout
	command.Stderr = stderr
	session.logf("running docker %v", args)
	err := command.Run()
	session.flush()
	if err != nil {
		session.logf("docker %v failed: %v", args, err)
	}
	return err
}

func outputOf(options Options) io.Writer {
	if options.Out == nil {
		return io.Discard
	}
	return options.Out
}

// choosePort returns the UI port to use. Start has already reopened a healthy
// Factory on the explicit or recorded port, so here a port only has to be free.
// An explicit FACTORY_UI_PORT must be free, because the user asked for that
// port. A recorded port is reused when it is free; when something else holds
// it, the first free port in the bounded search is taken and the returned
// notice says so.
func choosePort(options Options, recorded string) (port int, notice string, err error) {
	if options.UIPort != "" {
		chosen, err := parsePort(options.UIPort)
		if err != nil {
			return 0, "", &startError{kind: problemSettings, err: err}
		}
		if !portFree(chosen) {
			return 0, "", &startError{kind: problemPort, port: chosen, err: fmt.Errorf("port %d is in use by another program that is not Factory; set FACTORY_UI_PORT to a free port", chosen)}
		}
		return chosen, "", nil
	}
	if recorded != "" {
		previous, err := parsePort(recorded)
		if err != nil {
			return 0, "", &startError{kind: problemSettings, err: err}
		}
		if portFree(previous) {
			return previous, "", nil
		}
		chosen, err := firstFreePort(options)
		if err != nil {
			return 0, "", err
		}
		notice := fmt.Sprintf("Port %d is in use by something that is not a running Factory, so Factory will use port %d. Set FACTORY_UI_PORT to choose a port.", previous, chosen)
		return chosen, notice, nil
	}
	chosen, err := firstFreePort(options)
	return chosen, "", err
}

// firstFreePort returns the first free port in the bounded search.
func firstFreePort(options Options) (int, error) {
	start := options.portStart()
	for offset := 0; offset < options.portAttempts(); offset++ {
		candidate := start + offset
		if candidate > 65535 {
			break
		}
		if portFree(candidate) {
			return candidate, nil
		}
	}
	return 0, &startError{kind: problemPort, err: fmt.Errorf("no free port from %d to %d; set FACTORY_UI_PORT to a free port", start, start+options.portAttempts()-1)}
}

// portFree reports whether a loopback listener can bind the port, which is
// where Compose publishes the UI by default.
func portFree(port int) bool {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	return listener.Close() == nil
}

// Older dashboards used a distinctive title. The new title alone is too common.
const factoryMarker = `<meta name="factory-ui" content="dashboard"`
const legacyTitle = "<title>Factory Control Plane</title>"

// isFactory reports whether the UI on the loopback port is Factory's own page.
// It requests /ui, which needs no sign-in, and checks the HTML, so a
// different program that answers on the port is not mistaken for Factory.
// The request names localhost, because the UI's certificate is issued for that
// name and a bare IP address sends no name to the proxy. The UI uses a local
// development certificate, so the check does not verify it.
func isFactory(parent context.Context, port int) bool {
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, uiURL(port), nil)
	if err != nil {
		return false
	}
	dialer := &net.Dialer{Timeout: probeTimeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- local liveness check of the Factory UI's own certificate
	}
	client := &http.Client{Timeout: probeTimeout, Transport: transport}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return err == nil && (strings.Contains(string(body), factoryMarker) || strings.Contains(string(body), legacyTitle))
}

func uiURL(port int) string {
	return fmt.Sprintf("https://localhost:%d/ui", port)
}

// openBrowser opens the address in the default browser. A failure is reported
// but does not fail the start, because the address is already printed.
func openBrowser(options Options, out io.Writer, session *session, address string) {
	if options.NoBrowser {
		return
	}
	name := browserCommand()
	if name == "" {
		fmt.Fprintf(out, "Open %s in your browser.\n", address)
		return
	}
	path, err := exec.LookPath(name)
	if err != nil {
		fmt.Fprintf(out, "Open %s in your browser (%s is not available).\n", address, name)
		session.logf("browser: %s not found", name)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, path, address).Run(); err != nil {
		fmt.Fprintf(out, "Open %s in your browser (%s failed).\n", address, name)
		session.logf("browser: %s failed: %v", name, err)
	}
}

// browserCommand names the platform's open-a-URL command, or returns "" when
// the platform has none.
func browserCommand() string {
	switch runtime.GOOS {
	case "linux":
		return "xdg-open"
	case "darwin":
		return "open"
	}
	return ""
}
