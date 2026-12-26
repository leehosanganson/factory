package launcher

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/localstack"
)

// fakeDockerScript stands in for the docker CLI. It records every invocation
// and fails in the ways the tests select with environment variables:
// FAKE_DOCKER_DOWN (the daemon does not answer), FAKE_DOCKER_STOP_FILE (the
// daemon stops once `up` has run and this file exists), FAKE_DOCKER_PULL_FAILS
// (a download fails), FAKE_DOCKER_NOSPACE (a pull or setup run reports a full
// disk), and FAKE_DOCKER_UP_FAILS (`up --wait` fails).
const fakeDockerScript = `#!/bin/sh
if [ "$1" = compose ] && [ "$2" != version ]; then
  echo "docker $* $FACTORY_CONTROLLER_IMAGE $FACTORY_WORKER_IMAGE $FACTORY_UI_IMAGE" >> "$FAKE_DOCKER_LOG"
else
  echo "docker $*" >> "$FAKE_DOCKER_LOG"
fi
case "$1" in
  version)
    if [ -n "$FAKE_DOCKER_DOWN" ]; then echo "Cannot connect to the Docker daemon" >&2; exit 1; fi
    if [ -n "$FAKE_DOCKER_STOP_FILE" ] && [ -e "$FAKE_DOCKER_STOP_FILE" ]; then echo "Cannot connect to the Docker daemon" >&2; exit 1; fi
    echo "29.0.0"; exit 0 ;;
  image)
    if [ -n "$FAKE_DOCKER_IMAGES" ]; then exit 0; fi
    exit 1 ;;
  pull)
    if [ -n "$FAKE_DOCKER_NOSPACE" ]; then echo "failed to register layer: no space left on device" >&2; exit 1; fi
    if [ -n "$FAKE_DOCKER_PULL_FAILS" ]; then echo "lookup ghcr.io: no such host" >&2; exit 1; fi
    exit 0 ;;
  run)
    if [ -n "$FAKE_DOCKER_NOSPACE" ]; then echo "write /state/runtime: no space left on device" >&2; exit 1; fi
    exit 0 ;;
  compose)
    if [ "$2" = "version" ]; then
      if [ -n "$FAKE_DOCKER_NO_COMPOSE" ]; then exit 1; fi
      echo "v2.0.0"; exit 0
    fi
    case " $* " in
      *" pull "*)
        if [ -n "$FAKE_DOCKER_NOSPACE" ]; then echo "no space left on device" >&2; exit 1; fi
        if [ -n "$FAKE_DOCKER_PULL_FAILS" ]; then echo "lookup ghcr.io: no such host" >&2; exit 1; fi
        echo "pulling images"; exit 0 ;;
      *" up "*)
        if [ -n "$FAKE_DOCKER_LEAK" ]; then . ./.env; echo "debug: database password $POSTGRES_PASSWORD" >&2; fi
        if [ -n "$FAKE_DOCKER_UP_FAILS" ]; then
          echo "container factory-controller is unhealthy" >&2
          if [ -n "$FAKE_DOCKER_STOP_FILE" ]; then touch "$FAKE_DOCKER_STOP_FILE"; fi
          exit 1
        fi
        echo "stack up"; exit 0 ;;
      *" down "*) echo "stack down"; exit 0 ;;
    esac ;;
esac
exit 0
`

const fakeBrowserScript = `#!/bin/sh
echo "$*" >> "$FAKE_BROWSER_LOG"
`

// fakeTools puts a fake docker and a fake browser opener first on PATH.
// The real PATH stays behind them so git is still found.
type fakeTools struct {
	dockerLog  string
	browserLog string
}

func installFakeTools(t *testing.T) fakeTools {
	t.Helper()
	bin := t.TempDir()
	writeExecutable(t, filepath.Join(bin, "docker"), fakeDockerScript)
	writeExecutable(t, filepath.Join(bin, browserCommand()), fakeBrowserScript)
	tools := fakeTools{
		dockerLog:  filepath.Join(t.TempDir(), "docker.log"),
		browserLog: filepath.Join(t.TempDir(), "browser.log"),
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DOCKER_LOG", tools.dockerLog)
	t.Setenv("FAKE_BROWSER_LOG", tools.browserLog)
	t.Setenv("FAKE_DOCKER_DOWN", "")
	t.Setenv("FAKE_DOCKER_NO_COMPOSE", "")
	t.Setenv("FAKE_DOCKER_IMAGES", "")
	t.Setenv("FAKE_DOCKER_LEAK", "")
	t.Setenv("FAKE_DOCKER_STOP_FILE", "")
	t.Setenv("FAKE_DOCKER_PULL_FAILS", "")
	t.Setenv("FAKE_DOCKER_NOSPACE", "")
	t.Setenv("FAKE_DOCKER_UP_FAILS", "")
	// A fake docker cannot run the setup container, so the tests run the same
	// setup in process. runInitInWorker has its own test of the docker arguments.
	saved := initRuntime
	initRuntime = func(_ context.Context, paths statePaths, _ string, uid, gid int, _ io.Writer, _ *session) error {
		_, err := localstack.Init(localstack.Options{RuntimeDir: paths.runtime, EnvFile: paths.env, Harness: "claude", UID: uid, GID: gid})
		return err
	}
	t.Cleanup(func() { initRuntime = saved })
	return tools
}

func writeExecutable(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (f fakeTools) dockerCalls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.dockerLog)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func containsCall(calls []string, words ...string) bool {
	for _, call := range calls {
		padded := " " + call + " "
		matched := true
		for _, word := range words {
			if !strings.Contains(padded, " "+word+" ") {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// freePortRange returns a start port with at least count consecutive ports
// that were free a moment ago. Tests bind the ones they need.
func freePortRange(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func testOptions(t *testing.T) (Options, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	return Options{
		Home:         filepath.Join(t.TempDir(), "state"),
		ProjectsDir:  filepath.Join(t.TempDir(), "projects"),
		Project:      "factory-launcher-unit",
		Version:      "v1.2.3",
		Registry:     "ghcr.io/example",
		NoBrowser:    true,
		PortStart:    freePortRange(t),
		PortAttempts: 5,
		UID:          1000,
		GID:          1000,
		Out:          &out,
	}, &out
}

func TestCheckDockerReportsMissingNotRunningAndOK(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		setDockerFallback(t)
		t.Setenv("PATH", t.TempDir())
		if check := CheckDocker(context.Background()); check.State != DockerMissing {
			t.Fatalf("state = %s, want missing", check.State)
		}
	})
	t.Run("not running", func(t *testing.T) {
		installFakeTools(t)
		t.Setenv("FAKE_DOCKER_DOWN", "1")
		if check := CheckDocker(context.Background()); check.State != DockerNotRunning {
			t.Fatalf("state = %s, want not_running", check.State)
		}
	})
	t.Run("compose plugin missing", func(t *testing.T) {
		installFakeTools(t)
		t.Setenv("FAKE_DOCKER_NO_COMPOSE", "1")
		check := CheckDocker(context.Background())
		if check.State != DockerMissing || !strings.Contains(check.Message, "Compose") {
			t.Fatalf("check = %+v, want missing Compose plugin", check)
		}
	})
	t.Run("ok", func(t *testing.T) {
		installFakeTools(t)
		if check := CheckDocker(context.Background()); check.State != DockerOK {
			t.Fatalf("state = %s, want ok: %s", check.State, check.Message)
		}
	})
}

func TestStartStopsBeforeTouchingStateWhenDockerIsMissing(t *testing.T) {
	setDockerFallback(t)
	options, _ := testOptions(t)
	t.Setenv("PATH", t.TempDir())
	err := Start(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "Docker is not installed") {
		t.Fatalf("Start error = %v, want missing Docker", err)
	}
	if _, statErr := os.Stat(options.Home); !os.IsNotExist(statErr) {
		t.Fatal("Start created the state directory without Docker")
	}
}

func TestStartReportsDockerThatIsNotRunning(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_DOWN", "1")
	options, _ := testOptions(t)
	err := Start(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("Start error = %v, want not running", err)
	}
}

func TestDevBuildNeedsAnExplicitImageTag(t *testing.T) {
	options, _ := testOptions(t)
	options.Version = "dev"
	if _, err := resolveSettings(options); err == nil || !strings.Contains(err.Error(), "FACTORY_IMAGE_TAG is required") {
		t.Fatalf("resolveSettings(dev, no tag) error = %v", err)
	}
	options.ImageTag = "dev"
	if tag, err := resolveSettings(options); err != nil || tag != "dev" {
		t.Fatalf("resolveSettings(dev, FACTORY_IMAGE_TAG=dev) = %q, %v", tag, err)
	}
	options.Version = "v1.2.3"
	options.ImageTag = ""
	if tag, err := resolveSettings(options); err != nil || tag != "v1.2.3" {
		t.Fatalf("release version tag = %q, %v; want v1.2.3", tag, err)
	}
	options.ImageTag = "bad tag!"
	if _, err := resolveSettings(options); err == nil {
		t.Fatal("accepted an invalid image tag")
	}
}

func TestStartWritesPrivateStateAndTheEmbeddedComposeFile(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	options.NoBrowser = true
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{options.Home, filepath.Join(options.Home, "runtime"), filepath.Join(options.Home, "runtime", "controller")} {
		assertMode(t, dir, 0o700)
	}
	for _, file := range []string{".env", "launcher.log", "docker-compose.yaml"} {
		assertMode(t, filepath.Join(options.Home, file), 0o600)
	}
	written, err := os.ReadFile(filepath.Join(options.Home, "docker-compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.ReadFile("../../docker-compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written, root) {
		t.Fatal("written Compose file differs from docker-compose.yaml at the repository root")
	}
	env := readEnv(filepath.Join(options.Home, ".env"))
	if env["FACTORY_UI_PORT"] != strconv.Itoa(options.PortStart) {
		t.Fatalf("recorded FACTORY_UI_PORT = %q, want %d", env["FACTORY_UI_PORT"], options.PortStart)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Fatalf("%s mode = %v, want %v", path, info.Mode().Perm(), want)
	}
}

func TestStartPullsThenStartsWithWait(t *testing.T) {
	for _, name := range []string{"FACTORY_CONTROLLER_IMAGE", "FACTORY_WORKER_IMAGE", "FACTORY_UI_IMAGE"} {
		t.Setenv(name, "unwanted:latest")
	}
	tools := installFakeTools(t)
	options, out := testOptions(t)
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	calls := tools.dockerCalls(t)
	const images = "ghcr.io/example/factory-controller:v1.2.3 ghcr.io/example/factory-worker:v1.2.3 ghcr.io/example/factory-ui:v1.2.3"
	if !containsCall(calls, "compose", "pull", images) || !containsCall(calls, "compose", "up", "--detach", "--wait", "--no-build", images) {
		t.Fatalf("docker calls = %v, want pull then up --detach --wait --no-build with %s", calls, images)
	}
	if !strings.Contains(out.String(), "Factory is running at https://localhost:") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestStartSkipsPullForLocalDevImagesAndWhenAskedTo(t *testing.T) {
	t.Run("dev images present", func(t *testing.T) {
		tools := installFakeTools(t)
		t.Setenv("FAKE_DOCKER_IMAGES", "1")
		options, _ := testOptions(t)
		options.Version = "dev"
		options.ImageTag = "dev"
		if err := Start(context.Background(), options); err != nil {
			t.Fatal(err)
		}
		if calls := tools.dockerCalls(t); containsCall(calls, "compose", "pull") {
			t.Fatalf("pulled dev images that are present locally: %v", calls)
		}
	})
	t.Run("skip flag", func(t *testing.T) {
		tools := installFakeTools(t)
		options, _ := testOptions(t)
		options.SkipPull = true
		if err := Start(context.Background(), options); err != nil {
			t.Fatal(err)
		}
		if calls := tools.dockerCalls(t); containsCall(calls, "compose", "pull") {
			t.Fatalf("pulled despite FACTORY_SKIP_PULL: %v", calls)
		}
	})
}

func TestStartTakesTheNextFreePortWhenOneIsBusy(t *testing.T) {
	installFakeTools(t)
	options, out := testOptions(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	taken := busy.Addr().(*net.TCPAddr).Port
	options.PortStart = taken
	options.PortAttempts = 4
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	port := readEnv(filepath.Join(options.Home, ".env"))["FACTORY_UI_PORT"]
	if port == strconv.Itoa(taken) || port == "" {
		t.Fatalf("recorded port = %q with %d busy", port, taken)
	}
	if !strings.Contains(out.String(), "https://localhost:"+port+"/ui") {
		t.Fatalf("output %q does not print the chosen port %s", out.String(), port)
	}
}

func TestStartFailsWhenEveryCandidatePortIsBusy(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	options.PortStart = busy.Addr().(*net.TCPAddr).Port
	options.PortAttempts = 1
	if err := Start(context.Background(), options); err == nil || !strings.Contains(err.Error(), "FACTORY_UI_PORT") {
		t.Fatalf("Start error = %v, want a port error naming FACTORY_UI_PORT", err)
	}
}

func TestStartUsesAnExplicitBusyPortOnlyWhenItIsFactory(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	options.UIPort = strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)
	if err := Start(context.Background(), options); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("Start on a busy explicit port error = %v, want an in-use error", err)
	}
}

func TestFactoryPageIdentity(t *testing.T) {
	for page, want := range map[string]bool{
		`<meta name="factory-ui" content="dashboard" /><title>Factory</title>`: true,
		`<title>Factory Control Plane</title>`:                                 true,
		`<title>Factory</title>`:                                               false,
	} {
		if got := isFactory(context.Background(), serveUI(t, page)); got != want {
			t.Errorf("isFactory(%q) = %v, want %v", page, got, want)
		}
	}
}

// serveHealthyUI stands in for a running Factory UI on a loopback port.
func serveHealthyUI(t *testing.T) int {
	t.Helper()
	return serveUI(t, "<!doctype html><html><head><title>Factory Control Plane</title></head></html>")
}

// serveForeignUI stands in for some other web app that holds a loopback port.
func serveForeignUI(t *testing.T) int {
	t.Helper()
	return serveUI(t, "<!doctype html><html><head><title>Another App</title></head></html>")
}

func serveUI(t *testing.T, page string) int {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(page))
	}))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server.Listener.Close()
	server.Listener = listener
	// Like the real proxy, the certificate is only for localhost, so a client
	// that connects by IP address and sends no name is refused.
	server.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != "localhost" {
			return nil, errors.New("no certificate for this name")
		}
		return nil, nil
	}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return listener.Addr().(*net.TCPAddr).Port
}

func TestStartMovesOffARecordedPortThatAnotherAppHolds(t *testing.T) {
	installFakeTools(t)
	options, out := testOptions(t)
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(options.Home, ".env")
	foreign := serveForeignUI(t)
	if err := localstack.SetEnvValue(envPath, "FACTORY_UI_PORT", strconv.Itoa(foreign)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	port := readEnv(envPath)["FACTORY_UI_PORT"]
	if port == strconv.Itoa(foreign) {
		t.Fatalf("recorded port stayed on the other app's port %d", foreign)
	}
	if !strings.Contains(out.String(), "not a running Factory") || !strings.Contains(out.String(), "port "+port) {
		t.Fatalf("output %q does not explain the move to port %s", out.String(), port)
	}
}

func TestStartRefusesAnExplicitPortThatAnotherAppHolds(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	options.UIPort = strconv.Itoa(serveForeignUI(t))
	if err := Start(context.Background(), options); err == nil || !strings.Contains(err.Error(), "not Factory") {
		t.Fatalf("Start error = %v, want a not-Factory port error", err)
	}
}

func TestStatusReportsAnotherAppOnTheRecordedPort(t *testing.T) {
	installFakeTools(t)
	options, out := testOptions(t)
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	foreign := serveForeignUI(t)
	if err := localstack.SetEnvValue(filepath.Join(options.Home, ".env"), "FACTORY_UI_PORT", strconv.Itoa(foreign)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Status(context.Background(), options); err == nil {
		t.Fatal("Status succeeded although another app holds the port")
	}
	if !strings.Contains(out.String(), "not Factory") {
		t.Fatalf("status output %q does not say the port belongs to another program", out.String())
	}
}

func TestRuntimeSetupRunsInsideTheWorkerImage(t *testing.T) {
	tools := installFakeTools(t)
	options, _ := testOptions(t)
	session, err := openSession(options.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	paths := session.paths()
	var out bytes.Buffer
	image := "ghcr.io/example/factory-worker:v1.2.3"
	if err := runInitInWorker(context.Background(), paths, image, 1000, 1000, &out, session); err != nil {
		t.Fatal(err)
	}
	calls := tools.dockerCalls(t)
	want := []string{"run", "--rm", "--user", "1000:1000", "--env", "FACTORY_IMAGE_ROLE=", "--entrypoint", "/factory", image, "compose", "init", "--harness", "claude"}
	if !containsCall(calls, want...) {
		t.Fatalf("docker calls %v do not run the setup in the worker image; want words %v", calls, want)
	}
	if !containsCall(calls, "--mount", "type=bind,source="+paths.home+",target="+paths.home) {
		t.Fatalf("docker calls %v do not mount the state directory at its own path", calls)
	}
}

func TestSecondStartReopensAHealthyStack(t *testing.T) {
	tools := installFakeTools(t)
	options, out := testOptions(t)
	options.NoBrowser = false
	port := serveHealthyUI(t)
	options.UIPort = strconv.Itoa(port)
	initCalled := false
	setup := initRuntime
	initRuntime = func(ctx context.Context, paths statePaths, image string, uid, gid int, w io.Writer, session *session) error {
		initCalled = true
		return setup(ctx, paths, image, uid, gid, w, session)
	}
	defer func() { initRuntime = setup }()
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	calls := tools.dockerCalls(t)
	if containsCall(calls, "pull") || containsCall(calls, "run") || containsCall(calls, "compose", "up") || containsCall(calls, "compose", "pull") {
		t.Fatalf("reopen changed the image or stack: %v", calls)
	}
	if initCalled {
		t.Fatal("reopen ran the runtime setup")
	}
	if !strings.Contains(out.String(), "already running") {
		t.Fatalf("output = %q, want already running", out.String())
	}
	browser, err := os.ReadFile(tools.browserLog)
	if err != nil || !strings.Contains(string(browser), "https://localhost:"+strconv.Itoa(port)+"/ui") {
		t.Fatalf("browser log = %q, %v; want the setup address opened", browser, err)
	}
}

func TestStartKeepsSecretsOutOfTheLog(t *testing.T) {
	tools := installFakeTools(t)
	t.Setenv("FAKE_DOCKER_LEAK", "1")
	options, out := testOptions(t)
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	password := readEnv(filepath.Join(options.Home, ".env"))["POSTGRES_PASSWORD"]
	if len(password) < 32 {
		t.Fatalf("generated password too short: %d", len(password))
	}
	log, err := os.ReadFile(filepath.Join(options.Home, "launcher.log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(log, []byte(password)) || !bytes.Contains(log, []byte(redacted)) {
		t.Fatalf("log leaks the database password or lacks redaction:\n%s", log)
	}
	if bytes.Contains(out.Bytes(), []byte(password)) {
		t.Fatal("terminal output shows the database password")
	}
	if len(tools.dockerCalls(t)) == 0 {
		t.Fatal("no docker calls recorded")
	}
}

func TestStopKeepsVolumesAndIsSafeWhenNothingIsRunning(t *testing.T) {
	tools := installFakeTools(t)
	options, out := testOptions(t)
	if err := Stop(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Nothing to stop") {
		t.Fatalf("output = %q", out.String())
	}
	if len(tools.dockerCalls(t)) != 0 {
		t.Fatal("stop with no state called docker")
	}
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	if err := Stop(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	calls := tools.dockerCalls(t)
	if !containsCall(calls, "compose", "down") {
		t.Fatalf("calls = %v, want compose down", calls)
	}
	for _, call := range calls {
		if strings.Contains(call, "--volumes") || strings.Contains(call, " -v") {
			t.Fatalf("stop removed volumes: %s", call)
		}
	}
}

func TestStatusReportsAddressAndHealth(t *testing.T) {
	installFakeTools(t)
	options, out := testOptions(t)
	if err := Status(context.Background(), options); err == nil {
		t.Fatal("status before start reported success")
	}
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Status(context.Background(), options); err == nil || !strings.Contains(out.String(), "Health: not responding") {
		t.Fatalf("status with no listener = %v, %q", err, out.String())
	}
	port := serveHealthyUI(t)
	if err := localstack.SetEnvValue(filepath.Join(options.Home, ".env"), "FACTORY_UI_PORT", strconv.Itoa(port)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Status(context.Background(), options); err != nil {
		t.Fatalf("status with a healthy UI: %v", err)
	}
	if !strings.Contains(out.String(), "Health: running") || !strings.Contains(out.String(), "https://localhost:"+strconv.Itoa(port)+"/ui") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestOptionsFromEnvValidatesThePort(t *testing.T) {
	env := map[string]string{"FACTORY_HOME": "relative-home", "FACTORY_UI_PORT": "not-a-port"}
	getenv := func(key string) string { return env[key] }
	if _, err := OptionsFromEnv(getenv, "v1.0.0"); err == nil || !strings.Contains(err.Error(), "FACTORY_UI_PORT") {
		t.Fatalf("invalid port error = %v", err)
	}
	env["FACTORY_UI_PORT"] = "8443"
	options, err := OptionsFromEnv(getenv, "v1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(options.Home) || options.UIPort != "8443" || options.Project != DefaultProject {
		t.Fatalf("options = %+v", options)
	}
}

func TestDefaultTagNeedsAReleaseVersion(t *testing.T) {
	for version, wantTag := range map[string]string{
		"v1.2.3":         "v1.2.3",
		"v1.2.3-rc.1":    "v1.2.3-rc.1",
		"dev":            "",
		"abc1234":        "",
		"v1.2.3-dirty":   "",
		"v1.2.3-4-gabc1": "",
		"":               "",
	} {
		options, _ := testOptions(t)
		options.Version = version
		tag, err := resolveSettings(options)
		if wantTag == "" {
			if err == nil || !strings.Contains(err.Error(), "FACTORY_IMAGE_TAG is required") {
				t.Fatalf("version %q: error = %v, want the FACTORY_IMAGE_TAG message", version, err)
			}
			continue
		}
		if err != nil || tag != wantTag {
			t.Fatalf("version %q: tag = %q, %v; want %q", version, tag, err, wantTag)
		}
	}
}

func TestStartRejectsAHomePathThatCannotBeMounted(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	options.Home = filepath.Join(t.TempDir(), "a,b")
	if err := Start(context.Background(), options); err == nil || !strings.Contains(err.Error(), "FACTORY_HOME") {
		t.Fatalf("Start error = %v, want a FACTORY_HOME error", err)
	}
}

func TestReleasePublishesEveryInstalledImage(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/images.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range append(imageRefs("r", "t"), imageRef("r", "sandbox-agent", "t")) {
		name := strings.TrimSuffix(strings.TrimPrefix(ref, "r/"), ":t")
		if !strings.Contains(string(workflow), "- name: "+name+"\n") {
			t.Errorf("images.yml does not build %s", name)
		}
		if !strings.Contains(string(workflow), "- "+name+"\n") {
			t.Errorf("images.yml does not publish %s", name)
		}
	}
}
