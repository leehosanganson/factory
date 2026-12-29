package launcher

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStepProblemClassifiesAFailedStep(t *testing.T) {
	tests := []struct {
		name       string
		docker     DockerState
		outOfSpace bool
		fallback   problemKind
		want       problemKind
	}{
		{"docker still running keeps the step's kind", DockerOK, false, problemDownload, problemDownload},
		{"docker still running, unknown output keeps the generic kind", DockerOK, false, problemFailed, problemFailed},
		{"docker stopped mid-start", DockerNotRunning, false, problemDownload, problemDockerStopped},
		{"docker stopped outranks a full disk", DockerNotRunning, true, problemNotReady, problemDockerStopped},
		{"docker removed mid-start", DockerMissing, false, problemNotReady, problemDockerMissing},
		{"full disk while Docker runs", DockerOK, true, problemNotReady, problemDiskFull},
		{"full disk during setup", DockerOK, true, problemFailed, problemDiskFull},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := stepProblem(test.docker, test.outOfSpace, test.fallback); got != test.want {
				t.Fatalf("stepProblem(%s, %t, %s) = %s, want %s", test.docker, test.outOfSpace, test.fallback, got, test.want)
			}
		})
	}
}

func TestSessionReportsOutOfSpaceFromDockerOutput(t *testing.T) {
	session, err := openSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if session.reportedOutOfSpace() {
		t.Fatal("a new session reports a full disk")
	}
	session.Write([]byte("pulling layer\nunpacking\n"))
	if session.reportedOutOfSpace() {
		t.Fatal("ordinary output reports a full disk")
	}
	session.Write([]byte("write /var/lib/docker: No space left on device\n"))
	if !session.reportedOutOfSpace() {
		t.Fatal("a terminated line with the Docker message did not report a full disk")
	}

	// A last line without a newline is seen when the command ends.
	other, err := openSession(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.Write([]byte("failed: no space left on device"))
	if other.reportedOutOfSpace() {
		t.Fatal("an unterminated line is reported before the command ends")
	}
	other.flush()
	if !other.reportedOutOfSpace() {
		t.Fatal("the unterminated last line was not reported at flush")
	}
}

func TestStartReportsAFailedDownload(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_PULL_FAILS", "1")
	options, _ := testOptions(t)
	err := Start(context.Background(), options)
	if problemOf(err) != problemDownload {
		t.Fatalf("Start error kind = %s (%v), want download", problemOf(err), err)
	}
}

func TestStartReportsADiskThatIsFull(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_NOSPACE", "1")
	options, _ := testOptions(t)
	err := Start(context.Background(), options)
	if problemOf(err) != problemDiskFull {
		t.Fatalf("Start error kind = %s (%v), want disk_full", problemOf(err), err)
	}
}

func TestStartReportsDockerStoppedDuringStartUp(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_UP_FAILS", "1")
	t.Setenv("FAKE_DOCKER_STOP_FILE", filepath.Join(t.TempDir(), "docker-stopped"))
	options, _ := testOptions(t)
	err := Start(context.Background(), options)
	if problemOf(err) != problemDockerStopped {
		t.Fatalf("Start error kind = %s (%v), want docker_stopped", problemOf(err), err)
	}
}

func TestStartReportsAStackThatIsNotReady(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_UP_FAILS", "1")
	options, _ := testOptions(t)
	err := Start(context.Background(), options)
	if problemOf(err) != problemNotReady {
		t.Fatalf("Start error kind = %s (%v), want not_ready", problemOf(err), err)
	}
}

func TestStartNamesTheExplicitPortAnotherProgramHolds(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	port := serveForeignUI(t)
	options.UIPort = strconv.Itoa(port)
	err := Start(context.Background(), options)
	start := startFailure(err)
	if start == nil || start.kind != problemPort || start.port != port {
		t.Fatalf("Start error = %v, want a port problem naming port %d", err, port)
	}
}

func TestStartReportsNoFreePortInTheSearch(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	options.PortStart = busy.Addr().(*net.TCPAddr).Port
	options.PortAttempts = 1
	err = Start(context.Background(), options)
	if start := startFailure(err); start == nil || start.kind != problemPort || start.port != 0 {
		t.Fatalf("Start error = %v, want a port problem with no single port", err)
	}
}

func TestStartReportsSettingsThatCannotBeUsed(t *testing.T) {
	installFakeTools(t)
	options, _ := testOptions(t)
	options.Version = "dev"
	options.ImageTag = ""
	err := Start(context.Background(), options)
	if problemOf(err) != problemSettings {
		t.Fatalf("Start error kind = %s (%v), want settings", problemOf(err), err)
	}
}

// screenFor returns the status view the person sees for one Start failure.
func screenFor(t *testing.T, err error) statusView {
	t.Helper()
	page := &statusPage{options: Options{Home: filepath.Join(t.TempDir(), "Factory")}, phase: phaseProblem}
	page.problem = page.describe(err, dockerNotTried)
	return page.view()
}

func TestProblemScreensShowAPlainMessageAndTheLogOnlyWhereItHelps(t *testing.T) {
	const secret = "s3cret-password-value-0123456789"
	raw := "raw command output " + secret + " in /home/someone/.config"
	tests := []struct {
		kind       problemKind
		port       int
		title      string
		body       string
		wantLog    bool
		wantLink   bool
		wantInBody string
	}{
		{kind: problemDockerMissing, title: "Docker Desktop is needed", body: "Install it", wantLink: true},
		{kind: problemDockerNotRunning, title: "Docker is not running", body: "Start Docker Desktop, then click Try again."},
		{kind: problemDockerStopped, title: "Docker stopped while Factory was starting", body: "Docker stopped before Factory finished starting. Start Docker Desktop, then click Try again."},
		{kind: problemPort, port: 8443, title: "Another program is using port 8443", body: "port 8443", wantInBody: "restart the computer"},
		{kind: problemPort, port: 0, title: "No port is free for Factory", body: "Every port Factory tries is in use", wantInBody: "restart the computer"},
		{kind: problemDownload, title: "Download did not finish", body: "Check your internet connection, then click Try again.", wantLog: true},
		{kind: problemDiskFull, title: "Docker is out of disk space", body: "Free some disk space on this computer, then click Try again.", wantLog: true},
		{kind: problemNotReady, title: "Factory did not become ready in time", body: "did not start in time", wantLog: true},
		{kind: problemSettings, title: "Factory's settings cannot be used", body: "not valid on this computer", wantLog: true},
		{kind: problemFailed, title: "Factory did not start", body: "Something went wrong", wantLog: true},
	}
	for _, test := range tests {
		t.Run(string(test.kind), func(t *testing.T) {
			start := &startError{kind: test.kind, port: test.port, err: errors.New(raw)}
			view := screenFor(t, start)
			if view.Problem == nil || view.Problem.Kind != string(test.kind) {
				t.Fatalf("problem = %+v, want kind %s", view.Problem, test.kind)
			}
			if view.Problem.Title != test.title || !strings.Contains(view.Problem.Body, test.body) {
				t.Fatalf("problem = %+v, want title %q and body containing %q", view.Problem, test.title, test.body)
			}
			if test.wantInBody != "" && !strings.Contains(view.Problem.Body, test.wantInBody) {
				t.Fatalf("body = %q, want it to contain %q", view.Problem.Body, test.wantInBody)
			}
			if (view.Problem.Link != "") != test.wantLink {
				t.Fatalf("link = %q, want a link: %t", view.Problem.Link, test.wantLink)
			}
			if (view.Log != "") != test.wantLog {
				t.Fatalf("log = %q, want the log path: %t", view.Log, test.wantLog)
			}
			for _, text := range []string{view.Problem.Title, view.Problem.Body, view.Log} {
				if strings.Contains(text, secret) || strings.Contains(text, "raw command output") || strings.Contains(text, "someone") {
					t.Fatalf("screen shows raw output, a secret or a user path: %q", text)
				}
			}
		})
	}
}

func TestStatusPageShowsADiskThatIsFullAndPointsAtTheLog(t *testing.T) {
	installFakeTools(t)
	t.Setenv("FAKE_DOCKER_NOSPACE", "1")
	options, _ := testOptions(t)
	startStatusPage(t, options)
	address := statusAddressFromLog(t, options.Home)
	view := waitForPhase(t, address, phaseProblem)
	if view.Problem == nil || view.Problem.Kind != string(problemDiskFull) || view.Problem.Title != "Docker is out of disk space" {
		t.Fatalf("problem = %+v, want the disk-full screen", view.Problem)
	}
	if want := displayPath(filepath.Join(options.Home, logFileName)); view.Log != want {
		t.Fatalf("log = %q, want %q", view.Log, want)
	}
	if response := pageRequest(t, http.MethodGet, address+"status", ""); response.status != http.StatusOK || strings.Contains(string(response.body), "no space left") {
		t.Fatalf("status response shows raw Docker output: %d %s", response.status, response.body)
	}
}
