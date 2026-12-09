package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// setPageTimers shortens the idle and ready timers for one test.
func setPageTimers(t *testing.T, idle, grace time.Duration) {
	t.Helper()
	savedIdle, savedGrace := statusIdleTimeout, statusReadyGrace
	statusIdleTimeout, statusReadyGrace = idle, grace
	t.Cleanup(func() { statusIdleTimeout, statusReadyGrace = savedIdle, savedGrace })
}

// startStatusPage runs RunStatusPage in the background. The test's cleanup stops it.
func startStatusPage(t *testing.T, options Options) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- RunStatusPage(ctx, options) }()
	return done
}

// statusAddressFromLog waits for RunStatusPage to write the status address to launcher.log.
func statusAddressFromLog(t *testing.T, home string) string {
	t.Helper()
	return waitForLine(t, filepath.Join(home, logFileName), "status page: ")
}

// statusAddressFromBrowser waits for the address the fake browser was asked to open.
func statusAddressFromBrowser(t *testing.T, browserLog string) string {
	t.Helper()
	return waitForLine(t, browserLog, "")
}

func waitForLine(t *testing.T, path, marker string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if i := strings.Index(line, marker); i >= 0 && strings.HasPrefix(line[i+len(marker):], "http://127.0.0.1:") {
					return strings.TrimSpace(line[i+len(marker):])
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no status address in %s", path)
	return ""
}

func fetchStatus(t *testing.T, address string) statusView {
	t.Helper()
	response := pageRequest(t, http.MethodGet, address+"status", "")
	if response.status != http.StatusOK {
		t.Fatalf("status endpoint returned %d", response.status)
	}
	var view statusView
	if err := json.Unmarshal(response.body, &view); err != nil {
		t.Fatalf("status JSON: %v: %s", err, response.body)
	}
	return view
}

// waitForPhase polls the status endpoint until it reports the phase.
func waitForPhase(t *testing.T, address, phase string) statusView {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last statusView
	for time.Now().Before(deadline) {
		last = fetchStatus(t, address)
		if last.Phase == phase {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("phase = %q, want %q", last.Phase, phase)
	return last
}

type pageResponse struct {
	status int
	header http.Header
	body   []byte
}

// pageRequest sends one request with an optional Host header, without following redirects.
func pageRequest(t *testing.T, method, target, host string) pageResponse {
	t.Helper()
	request, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		request.Host = host
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return pageResponse{status: response.StatusCode, header: response.Header, body: body}
}

// pageToken returns the random token from a status address such as http://127.0.0.1:1234/TOKEN/.
func pageToken(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Trim(parsed.Path, "/")
}

func TestStatusPageOpensBeforeDockerChecks(t *testing.T) {
	tools := installFakeTools(t)
	order := filepath.Join(t.TempDir(), "order")
	t.Setenv("FAKE_ORDER", order)
	browser, err := exec.LookPath(browserCommand())
	if err != nil {
		t.Fatal(err)
	}
	// The fake browser records whether the Docker CLI has been called yet.
	writeExecutable(t, browser, `#!/bin/sh
if [ -e "$FAKE_DOCKER_LOG" ]; then echo docker-first > "$FAKE_ORDER"; else echo page-first > "$FAKE_ORDER"; fi
echo "$*" >> "$FAKE_BROWSER_LOG"
`)
	options, _ := testOptions(t)
	options.NoBrowser = false
	startStatusPage(t, options)
	address := statusAddressFromBrowser(t, tools.browserLog)
	waitForPhase(t, address, phaseReady)
	data, err := os.ReadFile(order)
	if err != nil || strings.TrimSpace(string(data)) != "page-first" {
		t.Fatalf("browser opened after Docker ran: %q, %v", data, err)
	}
}

func TestStatusPageShowsDockerMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	setDockerFallback(t)
	options, _ := testOptions(t)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	view := waitForPhase(t, address, phaseProblem)
	if view.Problem == nil || view.Problem.Kind != "docker_missing" || view.Problem.Link != dockerDownloadURL {
		t.Fatalf("problem = %+v, want docker_missing with the Docker Desktop link", view.Problem)
	}
	if view.Problem.Title != "Docker Desktop is needed" || view.Steps[0].State != "failed" || view.Steps[0].Label != "Docker needs attention" {
		t.Fatalf("view = %+v", view)
	}
	if view.Log != "" {
		t.Fatalf("Docker screen shows the log path %q; only a failure shows it", view.Log)
	}
}

func TestStatusPageShowsDockerNotRunningAndTryAgainRecovers(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_DOWN", "1")
	options, _ := testOptions(t)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	view := waitForPhase(t, address, phaseProblem)
	if view.Problem.Kind != "docker_not_running" || view.Problem.Body != "Start Docker Desktop, then click Try again." {
		t.Fatalf("problem = %+v", view.Problem)
	}
	if response := pageRequest(t, http.MethodGet, address+"retry", ""); response.status != http.StatusMethodNotAllowed {
		t.Fatalf("GET retry = %d, want 405", response.status)
	}
	t.Setenv("FAKE_DOCKER_DOWN", "")
	if response := pageRequest(t, http.MethodPost, address+"retry", ""); response.status != http.StatusAccepted {
		t.Fatalf("POST retry = %d, want 202", response.status)
	}
	ready := waitForPhase(t, address, phaseReady)
	port := readEnv(filepath.Join(options.Home, envFileName))["FACTORY_UI_PORT"]
	if ready.URL != "https://localhost:"+port+"/ui" {
		t.Fatalf("ready URL = %q, want the Factory UI on port %s", ready.URL, port)
	}
	for _, step := range ready.Steps[:len(ready.Steps)-1] {
		if step.State != "done" {
			t.Fatalf("step %s = %s, want done", step.ID, step.State)
		}
	}
}

func TestStatusPageRejectsRequestsWithoutTheTokenOrTheLoopbackHost(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	setDockerFallback(t)
	options, _ := testOptions(t)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	waitForPhase(t, address, phaseProblem)
	port := strings.TrimPrefix(strings.Split(address, "/")[2], "127.0.0.1:")
	base := "http://127.0.0.1:" + port + "/"
	wrong := base + "not-the-token/"
	for _, target := range []string{base + "status", wrong + "status", wrong, base} {
		if response := pageRequest(t, http.MethodGet, target, ""); response.status != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", target, response.status)
		}
	}
	if response := pageRequest(t, http.MethodPost, base+"retry", ""); response.status != http.StatusNotFound {
		t.Fatalf("POST retry without token = %d, want 404", response.status)
	}
	if response := pageRequest(t, http.MethodGet, address+"status", "evil.example:"+port); response.status != http.StatusForbidden {
		t.Fatalf("wrong Host = %d, want 403", response.status)
	}
	if response := pageRequest(t, http.MethodPost, address+"retry", "localhost:"+port); response.status != http.StatusForbidden {
		t.Fatalf("POST with localhost Host = %d, want 403", response.status)
	}
	page := pageRequest(t, http.MethodGet, address, "")
	if page.status != http.StatusOK {
		t.Fatalf("page = %d", page.status)
	}
	if csp := page.header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'nonce-") {
		t.Fatalf("Content-Security-Policy = %q", csp)
	}
	for _, name := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials"} {
		if value := page.header.Get(name); value != "" {
			t.Fatalf("%s = %q, want no CORS header", name, value)
		}
	}
	if page.header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q", page.header.Get("Referrer-Policy"))
	}
}

func TestStatusPageRedirectsToFactoryOnSuccess(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	ready := waitForPhase(t, address, phaseReady)
	port := readEnv(filepath.Join(options.Home, envFileName))["FACTORY_UI_PORT"]
	if ready.URL != "https://localhost:"+port+"/ui" {
		t.Fatalf("ready URL = %q, want the Factory UI on port %s", ready.URL, port)
	}
	if ready.Problem != nil {
		t.Fatalf("ready state still reports a problem: %+v", ready.Problem)
	}
}

func TestStatusPageReopensARunningFactoryWithoutSetup(t *testing.T) {
	tools := installFakeTools(t)
	options, _ := testOptions(t)
	options.UIPort = strconv.Itoa(serveHealthyUI(t))
	initCalled := false
	setup := initRuntime
	initRuntime = func(ctx context.Context, paths statePaths, image string, uid, gid int, w io.Writer, session *session) error {
		initCalled = true
		return setup(ctx, paths, image, uid, gid, w, session)
	}
	defer func() { initRuntime = setup }()
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	ready := waitForPhase(t, address, phaseReady)
	if ready.URL != "https://localhost:"+options.UIPort+"/ui" {
		t.Fatalf("ready URL = %q", ready.URL)
	}
	if initCalled || containsCall(tools.dockerCalls(t), "compose", "pull") {
		t.Fatalf("reopen ran setup or pulled: %v", tools.dockerCalls(t))
	}
}

func TestStatusPageStopsAfterFactoryIsReady(t *testing.T) {
	installFakeTools(t)
	setPageTimers(t, 5*time.Minute, time.Second)
	options, _ := testOptions(t)
	done := startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	waitForPhase(t, address, phaseReady)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunStatusPage = %v, want nil after success", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("status page kept running after Factory was ready")
	}
	client := &http.Client{Timeout: time.Second}
	if response, err := client.Get(address + "status"); err == nil {
		response.Body.Close()
		t.Fatal("status page still answers after it stopped")
	}
}

func TestStatusPageExitsWhenAProblemIsLeftUnvisited(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	setDockerFallback(t)
	setPageTimers(t, 300*time.Millisecond, time.Minute)
	options, _ := testOptions(t)
	done := startStatusPage(t, options)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "Docker is not installed") {
			t.Fatalf("RunStatusPage = %v, want the Docker error after the page went idle", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("status page kept running after the problem went unvisited")
	}
}

func TestStatusPageReportsAPortAnotherProgramHolds(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	options.UIPort = strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	view := waitForPhase(t, address, phaseProblem)
	if view.Problem.Kind != "port" || !strings.Contains(view.Problem.Body, "Another program") {
		t.Fatalf("problem = %+v, want a plain port explanation", view.Problem)
	}
}

func TestStatusPageTakesTheDockerDesktopPathOnMacOS(t *testing.T) {
	savedOS, savedOpen := hostOS, openDockerDesktop
	t.Cleanup(func() { hostOS, openDockerDesktop = savedOS, savedOpen })
	hostOS = "darwin"
	for name, opened := range map[string]error{"opened": nil, "could not open": os.ErrPermission} {
		t.Run(name, func(t *testing.T) {
			installFakeTools(t)
			t.Setenv("FAKE_DOCKER_DOWN", "1")
			calls := 0
			openDockerDesktop = func(context.Context) error { calls++; return opened }
			options, _ := testOptions(t)
			startStatusPage(t, options)
			address := statusAddressFromLog(t, options.Home)
			view := waitForPhase(t, address, phaseProblem)
			if calls != 1 {
				t.Fatalf("open -a Docker ran %d times, want once", calls)
			}
			if opened == nil && !strings.HasPrefix(view.Problem.Body, "We tried to start Docker Desktop for you") {
				t.Fatalf("body = %q, want it to say Docker Desktop was started", view.Problem.Body)
			}
			if opened != nil && !strings.HasPrefix(view.Problem.Body, "We could not start Docker Desktop for you") {
				t.Fatalf("body = %q, want it to say the start failed", view.Problem.Body)
			}
		})
	}
}

func TestStatusPageDescribesFailuresWithoutSecrets(t *testing.T) {
	home := t.TempDir()
	const secret = "s3cret-password-value-0123456789"
	if err := os.WriteFile(filepath.Join(home, envFileName), []byte("POSTGRES_PASSWORD="+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := Options{Home: home}
	page := &statusPage{options: options}
	view := page.describe(&startError{kind: problemFailed, err: errors.New("could not write " + secret)}, dockerNotTried)
	if strings.Contains(view.Body, secret) || !strings.Contains(view.Body, "Something went wrong") {
		t.Fatalf("failure body shows the raw error or the password: %q", view.Body)
	}
	download := page.describe(&startError{kind: problemDownload, err: errors.New("pull failed " + secret)}, dockerNotTried)
	if strings.Contains(download.Body, secret) || !strings.Contains(download.Body, "Check your internet connection") {
		t.Fatalf("download body = %q", download.Body)
	}
}

func TestTerminalStartStillOpensTheBrowser(t *testing.T) {
	tools := installFakeTools(t)
	options, _ := testOptions(t)
	options.NoBrowser = false
	if err := Start(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	browser, err := os.ReadFile(tools.browserLog)
	if err != nil || !strings.Contains(string(browser), "https://localhost:") {
		t.Fatalf("browser log = %q, %v; the terminal route must open the browser itself", browser, err)
	}
}

// blockSetup makes the runtime setup wait until released or until the run's
// context ends. entered closes once a run reaches the setup.
func blockSetup(t *testing.T) (entered <-chan struct{}, release func()) {
	t.Helper()
	enteredCh := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	fake := initRuntime
	initRuntime = func(ctx context.Context, paths statePaths, image string, uid, gid int, w io.Writer, session *session) error {
		once.Do(func() { close(enteredCh) })
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return fake(ctx, paths, image, uid, gid, w, session)
	}
	t.Cleanup(func() { initRuntime = fake })
	var releaseOnce sync.Once
	return enteredCh, func() { releaseOnce.Do(func() { close(gate) }) }
}

func TestStatusPageRetryReturnsConflictWhileARunIsBlocked(t *testing.T) {
	installFakeTools(t)
	entered, release := blockSetup(t)
	defer release()
	options, _ := testOptions(t)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the run never reached the setup")
	}
	if response := pageRequest(t, http.MethodPost, address+"retry", ""); response.status != http.StatusConflict {
		t.Fatalf("POST retry during a run = %d, want 409", response.status)
	}
	release()
	waitForPhase(t, address, phaseReady)
}

func TestStatusPageExitsAndStopsListeningWhenCancelled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	setDockerFallback(t)
	options, _ := testOptions(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunStatusPage(ctx, options) }()
	address := statusAddressFromLog(t, options.Home)
	waitForPhase(t, address, phaseProblem)
	cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("status page did not exit after cancel")
	}
	client := &http.Client{Timeout: time.Second}
	if response, err := client.Get(address + "status"); err == nil {
		response.Body.Close()
		t.Fatal("listener still answers after cancel")
	}
}
