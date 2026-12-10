package launcher

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed status.html
var statusHTML string

// Timings of the status page. Tests shorten them.
var (
	// statusIdleTimeout ends the helper once nobody has looked at a problem page for this long.
	statusIdleTimeout = 5 * time.Minute
	// statusReadyGrace keeps the helper up after success long enough for the page to redirect.
	statusReadyGrace = 15 * time.Second
)

// dockerDownloadURL is the page the Docker missing screen links to.
const dockerDownloadURL = "https://www.docker.com/products/docker-desktop/"

// hostOS and openDockerDesktop are variables so tests can take the macOS path on any platform.
var (
	hostOS            = runtime.GOOS
	openDockerDesktop = func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return exec.CommandContext(ctx, "open", "-a", "Docker").Run()
	}
)

const (
	phaseWorking = "working"
	phaseProblem = "problem"
	phaseReady   = "ready"
)

// stepID names one plain-language step on the status page. Start reports each
// step as it begins, so the page always shows what is happening.
type stepID string

const (
	stepDocker   stepID = "docker"
	stepDownload stepID = "download"
	stepSetup    stepID = "setup"
	stepStart    stepID = "start"
	stepOpen     stepID = "open"
)

var statusSteps = []struct {
	id    stepID
	label string
}{
	{stepDocker, "Checking Docker"},
	{stepDownload, "Downloading Factory"},
	{stepSetup, "Setting up"},
	{stepStart, "Starting"},
	{stepOpen, "Opening Factory"},
}

func stepIndex(id stepID) int {
	for i, step := range statusSteps {
		if step.id == id {
			return i
		}
	}
	return 0
}

// dockerAttempt records whether the launcher tried to start Docker Desktop.
type dockerAttempt int

const (
	dockerNotTried dockerAttempt = iota
	dockerOpened
	dockerNotOpened
)

// statusView is the JSON the page polls.
type statusView struct {
	Phase   string           `json:"phase"`
	Steps   []statusStepView `json:"steps"`
	Problem *problemView     `json:"problem,omitempty"`
	URL     string           `json:"url,omitempty"`
	Log     string           `json:"log"`
}

type statusStepView struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	State string `json:"state"`
	Hint  string `json:"hint,omitempty"`
}

// problemView is a plain-language problem with one action, Try again.
type problemView struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Link  string `json:"link,omitempty"`
}

// statusPage is the local helper behind the double-click route. It serves one
// page on 127.0.0.1 and runs Start in the background. It implements the
// progress reporter that Start calls, so the page follows the real steps.
type statusPage struct {
	options Options
	ctx     context.Context
	token   string
	port    int
	runs    sync.WaitGroup

	mu       sync.Mutex
	phase    string
	current  int
	problem  *problemView
	url      string
	readyAt  time.Time
	lastSeen time.Time
	running  bool
	lastErr  error
}

// step records that Start has begun a step. A nil page is the terminal route, which reports nothing.
func (p *statusPage) step(id stepID) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = stepIndex(id)
}

// ready records that Factory is up at address. The page then redirects there.
func (p *statusPage) ready(address string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phase = phaseReady
	p.url = address
	p.problem = nil
	p.readyAt = time.Now()
}

// begin starts one run of Start unless a run is already in progress.
func (p *statusPage) begin() bool {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return false
	}
	p.running = true
	p.phase = phaseWorking
	p.problem = nil
	p.current = 0
	p.runs.Add(1)
	p.mu.Unlock()
	go p.run()
	return true
}

func (p *statusPage) run() {
	defer p.runs.Done()
	err := Start(p.ctx, p.options)
	attempt := dockerNotTried
	if kind := problemOf(err); err != nil && (kind == problemDockerNotRunning || kind == problemDockerStopped) && hostOS == "darwin" {
		attempt = dockerNotOpened
		if openDockerDesktop(p.ctx) == nil {
			attempt = dockerOpened
		}
	}
	var problem *problemView
	if err != nil {
		problem = p.describe(err, attempt)
	}
	p.finish(err, problem)
}

func (p *statusPage) finish(err error, problem *problemView) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.running = false
	p.lastErr = err
	if err == nil && p.phase == phaseReady {
		return
	}
	p.phase = phaseProblem
	if err == nil {
		// Start succeeds only after it reports ready, so this is a defensive fallback.
		problem = &problemView{Kind: string(problemFailed), Title: "Factory could not finish starting", Body: "Factory did not report that it is running. Try again."}
	}
	p.problem = problem
}

// describe turns a Start error into the screen the person sees. Every screen
// is a fixed sentence; the raw error stays in launcher.log, so no command
// output, path or secret reaches the page.
func (p *statusPage) describe(err error, attempt dockerAttempt) *problemView {
	kind := problemOf(err)
	switch kind {
	case problemDockerMissing:
		return &problemView{Kind: string(kind), Title: "Docker Desktop is needed", Body: "Factory needs Docker Desktop. Install it, open it, then click Try again.", Link: dockerDownloadURL}
	case problemDockerNotRunning:
		return &problemView{Kind: string(kind), Title: "Docker is not running", Body: dockerNotRunningBody(attempt)}
	case problemDockerStopped:
		return &problemView{Kind: string(kind), Title: "Docker stopped while Factory was starting", Body: "Docker stopped before Factory finished starting. " + dockerNotRunningBody(attempt)}
	case problemPort:
		return portProblem(startFailure(err).port)
	case problemDownload:
		return &problemView{Kind: string(kind), Title: "Download did not finish", Body: "Factory could not download what it needs. Check your internet connection, then click Try again."}
	case problemDiskFull:
		return &problemView{Kind: string(kind), Title: "Docker is out of disk space", Body: "Docker ran out of disk space while Factory was starting. Free some disk space on this computer, then click Try again."}
	case problemNotReady:
		return &problemView{Kind: string(kind), Title: "Factory did not become ready in time", Body: "Factory's services did not start in time. This can happen on a slow computer. Click Try again. If it keeps happening, the details are in the log below."}
	case problemSettings:
		return &problemView{Kind: string(kind), Title: "Factory's settings cannot be used", Body: "Factory's settings are not valid on this computer, so Factory cannot start. Reinstall Factory or ask whoever set it up to check the settings, then click Try again. The details are in the log below."}
	}
	return &problemView{Kind: string(problemFailed), Title: "Factory did not start", Body: "Something went wrong while starting Factory. Click Try again. If it keeps happening, the details are in the log below."}
}

// portProblem names the port another program holds. Port zero means no port
// was free in the search range.
func portProblem(port int) *problemView {
	if port == 0 {
		return &problemView{Kind: string(problemPort), Title: "No port is free for Factory", Body: "Every port Factory tries is in use by other programs. Close a program that uses one of them, or restart the computer, then click Try again."}
	}
	return &problemView{Kind: string(problemPort), Title: fmt.Sprintf("Another program is using port %d", port), Body: fmt.Sprintf("Another program on this computer is using port %d, so Factory cannot start. Close that program or restart the computer, then click Try again.", port)}
}

// displayPath shortens a path under the person's home folder to ~, so the page
// does not show the user name. Other paths are returned as they are.
func displayPath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.Join("~", rel)
}

// problemHasLog reports whether a screen points at launcher.log. The Docker
// and port screens say what to do without it.
func problemHasLog(kind string) bool {
	switch problemKind(kind) {
	case problemDownload, problemDiskFull, problemNotReady, problemSettings, problemFailed:
		return true
	}
	return false
}

func dockerNotRunningBody(attempt dockerAttempt) string {
	switch attempt {
	case dockerOpened:
		return "We tried to start Docker Desktop for you. When Docker says it is running, click Try again."
	case dockerNotOpened:
		return "We could not start Docker Desktop for you. Start Docker Desktop yourself, then click Try again."
	}
	return "Start Docker Desktop, then click Try again."
}

// view snapshots the page state for the JSON endpoint.
func (p *statusPage) view() statusView {
	p.mu.Lock()
	defer p.mu.Unlock()
	view := statusView{Phase: p.phase, Problem: p.problem}
	if p.problem != nil && problemHasLog(p.problem.Kind) {
		view.Log = displayPath(filepath.Join(p.options.Home, logFileName))
	}
	if p.phase == phaseReady {
		view.URL = p.url
	}
	last := len(statusSteps) - 1
	for i, step := range statusSteps {
		state := "pending"
		switch {
		case p.phase == phaseReady && i < last:
			state = "done"
		case p.phase == phaseReady:
			state = "active"
		case i < p.current:
			state = "done"
		case i == p.current && p.phase == phaseProblem:
			state = "failed"
			if p.problem != nil && p.problem.Kind == string(problemSettings) {
				// A setting is checked before any step runs, so no step has failed.
				state = "pending"
			}
		case i == p.current:
			state = "active"
		}
		viewStep := statusStepView{ID: string(step.id), Label: step.label, State: state}
		if step.id == stepDocker && state == "failed" {
			viewStep.Label = "Docker needs attention"
		}
		if step.id == stepDownload && state == "active" {
			viewStep.Hint = "The first time can take a few minutes."
		}
		view.Steps = append(view.Steps, viewStep)
	}
	return view
}

// shouldExit reports whether the helper has finished its job. It never exits
// while a run is in progress, so a slow pull continues after the page closes.
func (p *statusPage) shouldExit(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return false
	}
	switch p.phase {
	case phaseReady:
		return now.Sub(p.readyAt) >= statusReadyGrace
	case phaseProblem:
		return now.Sub(p.lastSeen) >= statusIdleTimeout
	}
	return false
}

func (p *statusPage) touch() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastSeen = time.Now()
}

func (p *statusPage) result() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastErr
}

func (p *statusPage) host() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(p.port))
}

// route checks the token segment in constant time and returns the path below it.
// A request without the token gets no answer, so the page cannot be found by guessing.
func (p *statusPage) route(path string) (string, bool) {
	token, rest, found := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if !found || subtle.ConstantTimeCompare([]byte(token), []byte(p.token)) != 1 {
		return "", false
	}
	return "/" + rest, true
}

// ServeHTTP serves the page, its status JSON and the Try again action. Every
// request needs the token and the exact loopback Host, and no response allows
// cross-origin reads.
func (p *statusPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route, ok := p.route(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Host != p.host() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	// Only an authenticated visit keeps the helper alive; a stray request does not.
	p.touch()
	header := w.Header()
	header.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	switch route {
	case "/":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		nonce, err := randomToken(16)
		if err != nil {
			http.Error(w, "Internal error", http.StatusInternalServerError)
			return
		}
		header.Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; script-src 'nonce-%s'; style-src 'nonce-%s'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'", nonce, nonce))
		header.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, strings.ReplaceAll(statusHTML, "{{nonce}}", nonce))
	case "/status":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, p.view())
	case "/retry":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		if !p.begin() {
			writeJSON(w, http.StatusConflict, p.view())
			return
		}
		writeJSON(w, http.StatusAccepted, p.view())
	default:
		http.NotFound(w, r)
	}
}

func methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func randomToken(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// RunStatusPage is the double-click route. It serves a status page on
// 127.0.0.1 with a random token, opens it in the browser before any Docker
// check, and runs Start in the background. It returns when Factory is ready and
// the page has had time to redirect, or when a problem has been left unvisited
// for a while, or when ctx ends. The status address is written to launcher.log
// so it can be found when the browser is disabled.
func RunStatusPage(ctx context.Context, options Options) error {
	out := outputOf(options)
	session, err := openSession(options.Home)
	if err != nil {
		return err
	}
	defer session.Close()
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", "0"))
	if err != nil {
		return fmt.Errorf("start the status page: %w", err)
	}
	token, err := randomToken(32)
	if err != nil {
		listener.Close()
		return fmt.Errorf("create the status page token: %w", err)
	}
	page := &statusPage{ctx: ctx, token: token, port: listener.Addr().(*net.TCPAddr).Port, phase: phaseWorking, lastSeen: time.Now()}
	page.options = options
	page.options.progress = page
	server := &http.Server{Handler: page, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()

	address := fmt.Sprintf("http://127.0.0.1:%d/%s/", page.port, token)
	session.logf("status page: %s", address)
	fmt.Fprintf(out, "Factory status page: %s\n", address)
	openBrowser(options, out, session, address)
	page.begin()

	page.wait(ctx)
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		session.logf("status page: shutdown: %v", err)
	}
	page.runs.Wait()
	return page.result()
}

// wait returns once the page has finished its job, or when ctx ends.
func (p *statusPage) wait(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if p.shouldExit(now) {
				return
			}
		}
	}
}
