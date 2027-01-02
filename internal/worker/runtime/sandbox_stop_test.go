package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

const stopTestThread = "00000000-0000-4000-8000-0000000000bb"

// stopTicket is one ticket on a Worker. The Controller answers heartbeats, so
// a stop reaches the Worker the way a person's does.
type stopTicket struct {
	t         *testing.T
	executor  *sandboxExecutor
	runner    harness.Runner
	client    *remoteWorkerClient
	publisher *remotePublisherFake
	root      string
	results   string
	position  int
	timeout   string // the job's time limit, if not the config's
	checks    [][]string
	// asked makes the Controller ask for the stop; gone makes it refuse the
	// lease; goneAfterStop refuses it from the first heartbeat after the stop.
	asked, gone, goneAfterStop atomic.Bool
	finishes                   []remoteWorkerFinish
	// live, when set, hands steer notes to the running agent.
	live *liveFake
}

func newStopTicket(t *testing.T) *stopTicket {
	t.Helper()
	ticket := &stopTicket{t: t, root: resolvedTempDir(t), results: resolvedTempDir(t), publisher: &remotePublisherFake{}}
	initE2ERepository(t, ticket.root)
	var told atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch filepath.Base(r.URL.Path) {
		case "heartbeat":
			if ticket.gone.Load() || told.Load() && ticket.goneAfterStop.Load() {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"lease_lost","message":"Lease lost."}}`))
				return
			}
			asked := ticket.asked.Load()
			told.Store(asked)
			_ = json.NewEncoder(w).Encode(map[string]bool{"cancellation_requested": asked})
		case "provider-intent":
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
		case "finish":
			var finished remoteWorkerFinish
			if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
				t.Error(err)
			}
			ticket.finishes = append(ticket.finishes, finished)
			_, _ = w.Write([]byte(`{"status":"finished"}`))
		case "take", "ack", "close":
			ticket.live.ServeHTTP(w, r)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(server.Close)
	ticket.executor, _, _ = newTestSandboxExecutor(t, nil)
	ticket.client = &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: ticket.publisher, sandbox: ticket.executor}
	native := nativeHarness{adapter: "claude", executable: "/nonexistent/claude", sandbox: ticket.executor}
	ticket.runner = native.runner(restapi.HarnessSettings{Provider: "anthropic", Model: "sonnet"}, sandboxTestKey)
	return ticket
}

// run runs the ticket's next job and returns what the Worker reported, or nil
// when it reported nothing.
func (s *stopTicket) run(parent context.Context, agent sandbox.HarnessFunc) (*remoteWorkerFinish, error) {
	s.t.Helper()
	s.position++
	s.executor.backend.(*fakeSandboxBackend).Harness = agent
	id := strings.Replace(stopTestThread, "bb", "b"+string(rune('0'+s.position)), 1)
	claim := remoteWorkerClaim{Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: id, ThreadID: stopTestThread, ThreadPosition: s.position}, Attempt: remoteWorkerAttempt{JobID: id, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository, claim.Job.Request.Task = "widget", "add a result file"
	if s.live != nil {
		claim.liveNotesOffered, claim.liveNotesAdapter = true, true
		s.client.harnessRuns = map[string]*harnessAgentRun{"claude": {native: nativeHarness{adapter: "claude", sandbox: s.executor}, key: sandboxTestKey}}
	}
	config := configRemoteWithChecks(s.checks, nil)
	config.CommitName, config.CommitEmail = "Human Operator", "human@example.test"
	if s.timeout != "" {
		config.Limits.JobTimeout = s.timeout
	}
	jobCtx, cancelCause := context.WithCancelCause(parent)
	cancel := func() { cancelCause(nil) }
	defer cancel()
	heartbeat := monitorRemoteAttempt(jobCtx, cancelCause, s.client, claim.Attempt, 10*time.Millisecond, 30*time.Second) // no test here loses its lease, so a busy computer must not end one
	before := len(s.finishes)
	err := runRemoteHarnessAttempt(parent, jobCtx, cancel, heartbeat, config, s.client, claim, s.runner, s.root, s.results, s.publisher, "")
	if len(s.finishes) == before {
		return nil, err
	}
	return &s.finishes[len(s.finishes)-1], err
}

func stopped(files, state map[string]string) sandboxResult {
	return sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonStopped}, files: files, state: state}
}

// A person's stop keeps the edits and the session of a sandboxed run, and the
// next run on the ticket starts from both, as it does on the host.
func TestStoppedSandboxedRunIsWhereTheNextRunStarts(t *testing.T) {
	ticket := newStopTicket(t)
	finished, err := ticket.run(context.Background(), func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
		ticket.asked.Store(true)
		<-ctx.Done()
		return stopped(map[string]string{"README.md": "half done\n", "draft.txt": "draft\n"}, map[string]string{"session.json": `{"turn":1}`}).write(t, resultDir)
	})
	if err != nil || finished == nil || finished.Status != restjobs.StatusCanceled {
		t.Fatalf("stopped run finished %+v, %v", finished, err)
	}
	if ticket.publisher.calls != 0 || len(finished.Evidence.Changes) != 0 || finished.Evidence.Reply != "" || finished.Publication != nil {
		t.Fatalf("a stopped run was offered as finished work: %+v", finished)
	}
	for _, check := range finished.Evidence.Checks {
		if check.Outcome == restjobs.VerificationPassed {
			t.Fatalf("a stopped run shows a passed check: %+v", check)
		}
	}
	ticket.asked.Store(false)
	seen := map[string]string{}
	finished, err = ticket.run(context.Background(), func(_ context.Context, _ sandbox.Job, workDir, resultDir string) error {
		for _, name := range []string{"README.md", "draft.txt", sandbox.JobStateDir + "/session.json"} {
			data, _ := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(name)))
			seen[name] = string(data)
		}
		return succeeded("done").write(t, resultDir)
	})
	if err != nil || finished == nil || finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("next run finished %+v, %v", finished, err)
	}
	for name, want := range map[string]string{"README.md": "half done\n", "draft.txt": "draft\n", sandbox.JobStateDir + "/session.json": `{"turn":1}`} {
		if seen[name] != want {
			t.Errorf("the next run saw %s = %q, want %q", name, seen[name], want)
		}
	}
}

// resultAfterStop asks for the stop and then hands back result.
func resultAfterStop(t *testing.T, ticket *stopTicket, result sandboxResult) sandbox.HarnessFunc {
	return func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
		ticket.asked.Store(true)
		<-ctx.Done()
		return result.write(t, resultDir)
	}
}

// ticketFiles lists every file in the ticket's worktree and state with its
// content, apart from Git's own.
func (s *stopTicket) ticketFiles() map[string]string {
	s.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(s.results, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || strings.HasPrefix(entry.Name(), "sandbox-logs-")) {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(s.results, path)
		if !entry.IsDir() && entry.Name() != ".git" {
			data, err := os.ReadFile(path)
			files[rel] = string(data)
			return err
		}
		return nil
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return files
}

// startedTicket is a ticket whose first run finished with a session and an
// ignored file in its worktree, so a later run has something to lose.
func startedTicket(t *testing.T) *stopTicket {
	t.Helper()
	ticket := newStopTicket(t)
	first := succeeded("done")
	first.files = map[string]string{"first.txt": "first\n", ".gitignore": ".env\n"}
	first.state = map[string]string{"session.json": `{"turn":1}`}
	finished, err := ticket.run(context.Background(), func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		return first.write(t, resultDir)
	})
	if err != nil || finished == nil || finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("first run finished %+v, %v", finished, err)
	}
	for path := range ticket.ticketFiles() {
		if filepath.Base(path) == "first.txt" {
			if err := os.WriteFile(filepath.Join(ticket.results, filepath.Dir(path), ".env"), []byte("kept\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return ticket
		}
	}
	t.Fatal("the first run's file is not in the worktree")
	return nil
}

// A stopped run whose work does not come back whole, in time, and valid leaves
// the ticket's files and session as they were, and the ticket says so.
func TestStoppedSandboxedRunThatHandsBackNothingUsableChangesNothing(t *testing.T) {
	work := func(edit func(*sandboxResult)) sandboxResult {
		result := stopped(map[string]string{"README.md": "half done\n", "first.txt": "changed\n"}, map[string]string{"session.json": `{"turn":2}`})
		if edit != nil {
			edit(&result)
		}
		return result
	}
	for name, agent := range map[string]func(*testing.T, *stopTicket) sandbox.HarnessFunc{
		"nothing": func(_ *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return func(ctx context.Context, _ sandbox.Job, _, _ string) error {
				ticket.asked.Store(true)
				<-ctx.Done()
				return nil
			}
		},
		// An older helper dies on the signal, so its container just exits.
		"older helper": func(_ *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return func(ctx context.Context, _ sandbox.Job, _, _ string) error {
				ticket.asked.Store(true)
				<-ctx.Done()
				return errors.New("container exited with status 143")
			}
		},
		"too late": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			ticket.executor.stopGrace = 50 * time.Millisecond
			return func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
				ticket.asked.Store(true)
				<-ctx.Done()
				time.Sleep(500 * time.Millisecond)
				return work(nil).write(t, resultDir)
			}
		},
		"unknown status": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return resultAfterStop(t, ticket, work(func(r *sandboxResult) { r.status.Reason = "invented" }))
		},
		"too large": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return resultAfterStop(t, ticket, work(func(r *sandboxResult) { r.status.Reason = sandbox.ReasonResultTooLarge }))
		},
		"reserved path": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return resultAfterStop(t, ticket, work(func(r *sandboxResult) { r.files[".git/hooks/pre-commit"] = "#!/bin/sh\n" }))
		},
		"file that was not sent": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return resultAfterStop(t, ticket, work(func(r *sandboxResult) { r.files[".env"] = "replaced\n" }))
		},
		"finished without its checks": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			return resultAfterStop(t, ticket, work(func(r *sandboxResult) {
				r.status = sandbox.Status{Outcome: sandbox.OutcomeSucceeded}
				r.checks = []sandbox.CheckResult{{Name: "check-09", Outcome: sandbox.CheckPassed}}
			}))
		},
		"lease lost after the stop": func(t *testing.T, ticket *stopTicket) sandbox.HarnessFunc {
			ticket.goneAfterStop.Store(true)
			return resultAfterStop(t, ticket, work(nil))
		},
	} {
		t.Run(name, func(t *testing.T) {
			ticket := startedTicket(t)
			before, published := ticket.ticketFiles(), ticket.publisher.calls
			finished, err := ticket.run(context.Background(), agent(t, ticket))
			if err != nil || finished == nil || finished.Status != restjobs.StatusCanceled {
				t.Fatalf("stopped run finished %+v, %v", finished, err)
			}
			if after := ticket.ticketFiles(); !maps.Equal(after, before) {
				t.Errorf("the ticket's files changed from %v to %v", before, after)
			}
			if !containsLimitation(finished.Evidence.Limitations, restjobs.LimitationStoppedWorkNotKept) {
				t.Errorf("the ticket does not say the work was not kept: %v", finished.Evidence.Limitations)
			}
			if ticket.publisher.calls != published || len(finished.Evidence.Changes) != 0 {
				t.Errorf("a stopped run was offered: %+v", finished.Evidence)
			}
		})
	}
}

// An agent that finished just as it was stopped keeps its work for the next
// run, but the run stays stopped: its reply and changes are not shown.
func TestStoppedSandboxedRunThatHadJustFinishedStaysStopped(t *testing.T) {
	ticket := startedTicket(t)
	published := ticket.publisher.calls
	result := succeeded("all done")
	result.files = map[string]string{"first.txt": "changed\n"}
	finished, err := ticket.run(context.Background(), resultAfterStop(t, ticket, result))
	if err != nil || finished == nil || finished.Status != restjobs.StatusCanceled {
		t.Fatalf("stopped run finished %+v, %v", finished, err)
	}
	if ticket.publisher.calls != published || finished.Evidence.Reply != "" || len(finished.Evidence.Changes) != 0 || containsLimitation(finished.Evidence.Limitations, restjobs.LimitationStoppedWorkNotKept) {
		t.Fatalf("evidence = %+v", finished.Evidence)
	}
	for path, content := range ticket.ticketFiles() {
		if filepath.Base(path) == "first.txt" && content != "changed\n" {
			t.Fatalf("first.txt = %q", content)
		}
	}
}

func TestSandboxContainerLimitKeepsDraft(t *testing.T) {
	ticket := newStopTicket(t)
	ticket.executor.runTimeout = time.Second
	ticket.timeout = "3s"
	finished, err := ticket.run(context.Background(), func(ctx context.Context, _ sandbox.Job, _, dir string) error {
		<-ctx.Done()
		return stopped(map[string]string{"draft.txt": "draft"}, nil).write(t, dir)
	})
	if err != nil || finished == nil || finished.Evidence.Failure != restjobs.FailureTimeout {
		t.Fatalf("timeout not reported: %v", err)
	}
	if draft, _ := ticket.keptFile("draft.txt"); draft != "draft" {
		t.Error("draft not kept")
	}
}

func TestFailedSandboxKeepsDraftOrReportsLoss(t *testing.T) {
	for _, reason := range []sandbox.Reason{sandbox.ReasonAgentFailed, harness.ReasonQuotaExhausted, ""} {
		lost := reason == ""
		ticket := newStopTicket(t)
		finished, err := ticket.run(context.Background(), func(_ context.Context, _ sandbox.Job, _, dir string) error {
			if lost {
				return errors.New("container killed")
			}
			result := stopped(map[string]string{"draft.txt": "draft"}, nil)
			result.status.Reason = reason
			return result.write(t, dir)
		})
		if err != nil || finished == nil || finished.Status != restjobs.StatusFailed || ticket.publisher.calls != 0 {
			t.Fatalf("unexpected finish or publication: %v", err)
		}
		if (finished.Evidence.Failure == restjobs.FailureQuota) != (reason == harness.ReasonQuotaExhausted) {
			t.Errorf("%q reported as %q", reason, finished.Evidence.Failure)
		}
		if draft, _ := ticket.keptFile("draft.txt"); (!lost && draft != "draft") || containsLimitation(finished.Evidence.Limitations, restjobs.LimitationWorkNotKept) != lost {
			t.Errorf("lost=%v draft=%q limitations=%v", lost, draft, finished.Evidence.Limitations)
		}
	}
}

func TestOtherEndsOfASandboxedRunKeepNothing(t *testing.T) {
	late := stopped(map[string]string{"first.txt": "changed\n"}, map[string]string{"session.json": `{"turn":2}`})
	for name, tc := range map[string]struct {
		end      func(ticket *stopTicket, stopWorker func())
		reported restjobs.Status
	}{
		"lease lost":      {end: func(ticket *stopTicket, _ func()) { ticket.gone.Store(true) }},
		"worker shutdown": {end: func(_ *stopTicket, stopWorker func()) { stopWorker() }},
		"worker shutdown while stopping": {end: func(ticket *stopTicket, stopWorker func()) {
			ticket.asked.Store(true)
			time.AfterFunc(100*time.Millisecond, stopWorker)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ticket := startedTicket(t)

			before := ticket.ticketFiles()
			parent, stopWorker := context.WithCancel(context.Background())
			defer stopWorker()
			finished, _ := ticket.run(parent, func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
				tc.end(ticket, stopWorker)
				<-ctx.Done()
				time.Sleep(200 * time.Millisecond)
				return late.write(t, resultDir)
			})
			var status restjobs.Status
			if finished != nil {
				status = finished.Status
				if containsLimitation(finished.Evidence.Limitations, restjobs.LimitationStoppedWorkNotKept) {
					t.Errorf("a run nobody stopped says so: %v", finished.Evidence.Limitations)
				}
			}
			if status != tc.reported {
				t.Errorf("reported status = %q, want %q", status, tc.reported)
			}
			if after := ticket.ticketFiles(); !maps.Equal(after, before) {
				t.Errorf("the ticket's files changed from %v to %v", before, after)
			}
		})
	}
}

// A container stopped by something other than a person, such as a Docker
// restart, fails as the sandbox's failure and changes nothing.
func TestSandboxStoppedFromOutsideIsASandboxFailure(t *testing.T) {
	ticket := startedTicket(t)
	before := ticket.ticketFiles()
	finished, err := ticket.run(context.Background(), func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		return stopped(map[string]string{"first.txt": "changed\n"}, nil).write(t, resultDir)
	})
	if err != nil || finished == nil || finished.Status != restjobs.StatusFailed || !containsLimitation(finished.Evidence.Limitations, restjobs.LimitationSandboxUnavailable) {
		t.Fatalf("run finished %+v, %v", finished, err)
	}
	if after := ticket.ticketFiles(); !maps.Equal(after, before) {
		t.Fatalf("the ticket's files changed from %v to %v", before, after)
	}
}

// stoppedRunner stands in for an agent on the Worker's host: it edits the
// project and its session in place and is then stopped.
type stoppedRunner struct{ ticket *stopTicket }

func (r stoppedRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if err := os.WriteFile(filepath.Join(task.WorkDir, "draft.txt"), []byte("draft\n"), 0o600); err != nil {
		return harness.Reply{}, err
	}
	if err := os.WriteFile(filepath.Join(task.StateDir, "session.json"), []byte(`{"turn":1}`), 0o600); err != nil {
		return harness.Reply{}, err
	}
	r.ticket.asked.Store(true)
	<-ctx.Done()
	return harness.Reply{}, ctx.Err()
}

func TestStoppedHostRunStillKeepsItsWork(t *testing.T) {
	ticket := newStopTicket(t)
	ticket.runner = stoppedRunner{ticket}
	finished, err := ticket.run(context.Background(), nil)
	if err != nil || finished == nil || finished.Status != restjobs.StatusCanceled || containsLimitation(finished.Evidence.Limitations, restjobs.LimitationStoppedWorkNotKept) {
		t.Fatalf("stopped run finished %+v, %v", finished, err)
	}
	found := map[string]string{}
	for path, content := range ticket.ticketFiles() {
		found[filepath.Base(path)] = content
	}
	if found["draft.txt"] != "draft\n" || found["session.json"] != `{"turn":1}` {
		t.Fatalf("kept files = %v", found)
	}
}

// A notebook's next run starts in a new workspace, so a stop ends the sandbox
// at once and keeps nothing. The stop form says so, so the ticket need not.
func TestStoppedSandboxedNotebookRunKeepsNothing(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	executor, backend, _ := newTestSandboxExecutor(t, nil)
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true, sandbox: executor}
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	backend.Harness = func(runCtx context.Context, _ sandbox.Job, _, resultDir string) error {
		stop(errStopRequested)
		<-runCtx.Done()
		return stopped(map[string]string{"pages/welcome.md": "# Half done\n"}, nil).write(t, resultDir)
	}
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: notebook}, Job: remoteWorkerJob{ID: notebookTestJobID, ThreadID: notebookTestJobID, ThreadPosition: 1}, Attempt: remoteWorkerAttempt{JobID: notebookTestJobID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository, claim.Job.Request.Task = notebook, "Draft the kitchen section"
	config := configRemoteWithChecks(nil, nil)
	config.ProjectsFolder, config.CommitName, config.CommitEmail = root, folderCommitName, folderCommitEmail
	prepared, err := prepareFolderProject(context.Background(), root, notebook)
	if err != nil {
		t.Fatal(err)
	}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{cancellationRequested: true}
	native := nativeHarness{adapter: "claude", executable: "/nonexistent/claude", sandbox: executor}
	results := resolvedTempDir(t)
	if err := runRemoteHarnessAttempt(context.Background(), ctx, func() {}, heartbeat, config, client, claim, native.runner(restapi.HarnessSettings{Provider: "anthropic", Model: "sonnet"}, sandboxTestKey), prepared, results, nil, ""); err != nil {
		t.Fatal(err)
	}
	if controller.finished.Status != restjobs.StatusCanceled || len(controller.finished.Evidence.Changes) != 0 || containsLimitation(controller.finished.Evidence.Limitations, restjobs.LimitationStoppedWorkNotKept) {
		t.Fatalf("finished = %+v", controller.finished)
	}
	for path, content := range (&stopTicket{t: t, results: results}).ticketFiles() {
		if content == "# Half done\n" {
			t.Errorf("%s holds the stopped run's text", path)
		}
	}
}

// A run that a person stops, or that reaches its time limit, while its checks
// run says what they printed. Nothing of it reads as a pass.
func TestAnEndedSandboxedRunSaysWhatItsChecksPrinted(t *testing.T) {
	logged := captureLog(t)
	for name, tc := range map[string]struct {
		timeout string
		status  restjobs.Status
		outcome string
	}{
		"stopped":         {status: restjobs.StatusCanceled, outcome: restjobs.VerificationCanceled},
		"time limit":      {timeout: "1s", status: restjobs.StatusFailed, outcome: restjobs.VerificationNotCompleted},
		"container limit": {timeout: "3s", status: restjobs.StatusFailed, outcome: restjobs.VerificationNotCompleted},
	} {
		t.Run(name, func(t *testing.T) {
			ticket := newStopTicket(t)
			ticket.timeout = tc.timeout
			if name == "container limit" {
				ticket.executor.runTimeout = time.Second
			}
			ticket.checks = [][]string{{"make", "lint"}, {"make", "test"}, {"make", "build"}}
			result := stopped(map[string]string{"draft.txt": "draft\n"}, nil)
			result.checks = []sandbox.CheckResult{
				{Name: "check-01", Outcome: sandbox.CheckPassed, CheckOutput: sandbox.CheckOutput{Output: "clean test-secret", DurationMS: 5}},
				{Name: "check-02", Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckTimeout},
				{Name: "check-03", Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckInterrupted, CheckOutput: sandbox.CheckOutput{Output: "halfway", DurationMS: 7}},
			}
			finished, err := ticket.run(context.Background(), func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
				if tc.timeout == "" {
					ticket.asked.Store(true)
				}
				<-ctx.Done()
				return result.write(t, resultDir)
			})
			if err != nil || finished == nil || finished.Status != tc.status || len(finished.Evidence.Checks) != 3 {
				t.Fatalf("finished %+v, %v", finished, err)
			}
			want := []restjobs.VerificationCheck{
				{Name: "check-01", Outcome: restjobs.VerificationPassed, Description: "make lint", Output: "clean [redacted]", DurationMS: 5, Confirmed: &[]restjobs.CheckSetup{{Program: "make", Environment: "sandbox"}}},
				{Name: "check-02", Outcome: restjobs.VerificationNotCompleted, Description: "make test", Detail: "Time ran out (15 minutes per check)."},
				{Name: "check-03", Outcome: tc.outcome, Description: "make build", Output: "halfway", DurationMS: 7},
			}
			want[2].Detail = "Run stopped by request."
			if tc.timeout != "" {
				want[2].Detail = "Job time limit reached."
			}
			if name == "container limit" {
				want[2].Detail = "Sandbox run time limit reached."
			}
			if !reflect.DeepEqual(finished.Evidence.Checks, want) {
				t.Errorf("checks = %+v, want %+v", finished.Evidence.Checks, want)
			}
			if ticket.publisher.calls != 0 || len(finished.Evidence.Changes) != 0 {
				t.Errorf("an ended run was offered as finished work: %+v", finished)
			}
			_, kept := ticket.keptFile("draft.txt")
			if !kept {
				t.Error("draft not kept")
			}
		})
	}
	if strings.Contains(logged.String(), "halfway") {
		t.Errorf("Factory's log carries check output: %s", logged)
	}
}

// keptFile returns the content of the ticket's file of that name, if it has one.
func (s *stopTicket) keptFile(name string) (string, bool) {
	for path, content := range s.ticketFiles() {
		if filepath.Base(path) == name {
			return content, true
		}
	}
	return "", false
}
