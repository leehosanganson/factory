package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/gateway"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const sandboxTestKey = "sk-ant-saved-key-must-stay-on-the-worker"

// fakeSandboxBackend is sandbox.Fake with attempt networks it records.
type fakeSandboxBackend struct {
	*sandbox.Fake
	mu            sync.Mutex
	created, gone []string
	networkErr    error
	// cleanupErr, when set, is what removing a container reports.
	cleanupErr error
	// record, when set, is told of each network and container that starts and goes.
	record func(event string)
}

func (b *fakeSandboxBackend) note(event string) {
	if b.record != nil {
		b.record(event)
	}
}

func (b *fakeSandboxBackend) Start(ctx context.Context, job sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	b.note("container start")
	handle, err := b.Fake.Start(ctx, job, snapshot)
	if err != nil {
		return handle, err
	}
	return recordedHandle{Handle: handle, backend: b}, nil
}

// recordedHandle records when its container has gone.
type recordedHandle struct {
	sandbox.Handle
	backend *fakeSandboxBackend
}

func (h recordedHandle) Cleanup() error {
	err := h.Handle.Cleanup()
	if h.backend.cleanupErr != nil {
		return h.backend.cleanupErr
	}
	h.backend.note("container gone")
	return err
}

func (b *fakeSandboxBackend) attemptNetwork(_ context.Context, jobID string, generation int64) (string, func() error, error) {
	if b.networkErr != nil {
		return "", nil, b.networkErr
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name := fmt.Sprintf("factory-sbx-%d", len(b.created))
	b.created = append(b.created, name)
	b.note("network created")
	return name, func() error {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.gone = append(b.gone, name)
		b.note("network gone")
		return nil
	}, nil
}

// fakeGrants is a gateway admin API that records grants.
type fakeGrants struct {
	mu       sync.Mutex
	issued   []gateway.GrantRequest
	revoked  []string
	issueErr error
	// left is what each revoke answers was left, in order. A revoke past its
	// end answers nothing, as an older gateway does.
	left []gateway.Budget
	// record, when set, is told of each issue and revoke.
	record func(event string)
}

func (g *fakeGrants) Issue(_ context.Context, request gateway.GrantRequest) (gateway.IssuedGrant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.issueErr != nil {
		return gateway.IssuedGrant{}, g.issueErr
	}
	g.issued = append(g.issued, request)
	if g.record != nil {
		g.record("grant issued")
	}
	return gateway.IssuedGrant{Token: fmt.Sprintf("fgw_token_%d", len(g.issued)), ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (g *fakeGrants) Revoke(_ context.Context, token string) (*gateway.Budget, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revoked = append(g.revoked, token)
	if g.record != nil {
		g.record("grant revoked")
	}
	if n := len(g.revoked); n <= len(g.left) {
		return &g.left[n-1], nil
	}
	return nil, nil
}

func (g *fakeGrants) allRevoked(t *testing.T) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.issued) == 0 || len(g.revoked) != len(g.issued) {
		t.Fatalf("grants issued %d, revoked %v", len(g.issued), g.revoked)
	}
	for i := range g.issued {
		if g.revoked[i] != fmt.Sprintf("fgw_token_%d", i+1) {
			t.Fatalf("revoked %v", g.revoked)
		}
	}
}

func newTestSandboxExecutor(t *testing.T, harnessFunc sandbox.HarnessFunc) (*sandboxExecutor, *fakeSandboxBackend, *fakeGrants) {
	t.Helper()
	backend := &fakeSandboxBackend{Fake: &sandbox.Fake{Root: resolvedTempDir(t), Harness: harnessFunc}}
	grants := &fakeGrants{}
	return &sandboxExecutor{backend: backend, grants: grants, gatewayURL: "http://factory-model-gateway:8080", maxRequests: 50, maxBytes: 1 << 20, runTimeout: time.Minute, stopGrace: 5 * time.Second}, backend, grants
}

// sandboxResult is what a fake sandboxed agent returns.
type sandboxResult struct {
	status  sandbox.Status
	reply   string
	checks  []sandbox.CheckResult
	files   map[string]string
	deleted []string
	state   map[string]string
	logs    string
}

func (r sandboxResult) write(t *testing.T, resultDir string) error {
	write := func(name, content string) error {
		path := filepath.Join(resultDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(content), 0o600)
	}
	status := r.status
	status.Version = 1
	data, _ := json.Marshal(status)
	if err := write(sandbox.EvidenceStatus, string(data)); err != nil {
		return err
	}
	if r.reply != "" {
		if err := write(sandbox.EvidenceReply, r.reply); err != nil {
			return err
		}
	}
	if r.checks != nil {
		data, _ := json.Marshal(r.checks)
		if err := write(sandbox.EvidenceChecks, string(data)); err != nil {
			return err
		}
		outputs, older := make([]sandbox.CheckOutput, len(r.checks)), true
		for i, check := range r.checks {
			outputs[i], older = check.CheckOutput, older && check.CheckOutput == (sandbox.CheckOutput{})
		}
		// A helper from before check output writes no such file.
		if data, _ := json.Marshal(outputs); !older {
			if err := write(sandbox.EvidenceCheckOutput, string(data)); err != nil {
				return err
			}
		}
	}
	for name, content := range r.files {
		if err := write(sandbox.PatchFilesDir+"/"+name, content); err != nil {
			return err
		}
	}
	if len(r.deleted) > 0 {
		if err := write(sandbox.PatchDeleted, strings.Join(r.deleted, "\n")+"\n"); err != nil {
			return err
		}
	}
	for name, content := range r.state {
		if err := write("state/"+name, content); err != nil {
			return err
		}
	}
	if r.logs != "" {
		return write("logs/agent.txt", r.logs)
	}
	return nil
}

func succeeded(reply string) sandboxResult {
	return sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeSucceeded}, reply: reply}
}

// sandboxWorkspace is a job worktree with a committed file and a state directory.
func sandboxWorkspace(t *testing.T) (worktree, stateDir, outputDir string) {
	t.Helper()
	worktree = resolvedTempDir(t)
	initE2ERepository(t, worktree)
	stateDir, outputDir = resolvedTempDir(t), resolvedTempDir(t)
	return worktree, stateDir, outputDir
}

func testAgent(executor *sandboxExecutor) sandboxAgent {
	return sandboxAgent{executor: executor, adapter: "claude", provider: "anthropic", model: "sonnet", apiKey: sandboxTestKey}
}

const sandboxTestJob = "00000000-0000-4000-8000-0000000000aa"

func TestSandboxReplyOmitsProjectAndDiscardsPatch(t *testing.T) {
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	executor, _, _ := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, dir, out string) error {
		data, err := os.ReadFile(filepath.Join(dir, sandbox.JobFile))
		if err != nil {
			return err
		}
		spec, err := sandbox.DecodeJobSpec(data)
		if err != nil || !spec.TextOnly || len(spec.Checks) > 0 {
			return fmt.Errorf("unexpected job %+v: %v", spec, err)
		}
		files, err := sandbox.TreeFiles(dir)
		if err != nil || len(files) != 1 {
			return fmt.Errorf("snapshot includes other files %+v: %v", files, err)
		}
		result := succeeded("hello")
		result.files = map[string]string{"added.txt": "unexpected"}
		result.state = map[string]string{"session": "unexpected"}
		return result.write(t, out)
	})
	task := harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "thread", ReplyLimit: 1024, TextOnly: true}
	reply, _, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 1, task, nil, outputDir)
	if err != nil || reply.Text != "hello" {
		t.Fatalf("reply %+v: %v", reply, err)
	}
	for _, path := range []string{filepath.Join(worktree, "added.txt"), filepath.Join(stateDir, sandboxStateDir, "session")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("unexpected file %s: %v", path, err)
		}
	}
}

func TestSandboxChecksOnlyPreserveTicket(t *testing.T) {
	for _, mode := range []string{"pass", "fail", "interrupt"} {
		t.Run(mode, func(t *testing.T) {
			work, state, output := sandboxWorkspace(t)
			mustWrite(t, filepath.Join(state, sandboxStateDir, "session.json"), `{"turn":1}`, 0600)
			mustWrite(t, filepath.Join(work, "draft"), "local\x00work", 0600)
			beforeWork, beforeState := folderSnapshot(t, work), folderSnapshot(t, state)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			outcome := sandbox.CheckPassed
			if mode == "fail" {
				outcome = sandbox.CheckFailed
			}
			executor, _, _ := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, dir, out string) error {
				if _, err := os.Stat(filepath.Join(dir, sandbox.JobStateDir, "session.json")); !errors.Is(err, os.ErrNotExist) {
					t.Error("checks received the saved session")
				}
				if mode == "interrupt" {
					cancel()
				}
				r := succeeded("")
				r.files = map[string]string{"draft": "changed"}
				r.state = map[string]string{"session.json": "replaced"}
				r.checks = []sandbox.CheckResult{{Name: "check-01", Outcome: outcome}}
				return r.write(t, out)
			})
			checks := []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"make", "test"}, TimeoutSeconds: 120}}
			turns := sandboxTurns{checksOnly: true, agent: testAgent(executor), jobID: sandboxTestJob, generation: 1, checks: checks, outputDir: output, attempt: ctx}
			_, err := turns.Run(ctx, harness.Task{WorkDir: work, StateDir: state, ReplyLimit: 1024})
			if mode == "interrupt" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, got %v", err)
				}
			} else if err != nil || len(turns.checkResults) != 1 || turns.checkResults[0].Outcome != outcome {
				t.Fatalf("checks: %+v, %v", turns.checkResults, err)
			}
			if folderSnapshot(t, work) != beforeWork || folderSnapshot(t, state) != beforeState {
				t.Fatal("checks changed the ticket folder or agent state")
			}
		})
	}
}

func TestSandboxAttemptSendsJobAndAppliesResult(t *testing.T) {
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	if err := os.MkdirAll(filepath.Join(stateDir, sandboxStateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, sandboxStateDir, "session.json"), []byte(`{"turn":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen sandbox.JobSpec
	var sentState string
	var sentFiles []string
	var job sandbox.Job
	executor, backend, grants := newTestSandboxExecutor(t, func(_ context.Context, j sandbox.Job, workDir, resultDir string) error {
		job = j
		data, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobFile)))
		if err != nil {
			return err
		}
		if seen, err = sandbox.DecodeJobSpec(data); err != nil {
			return err
		}
		state, _ := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobStateDir), "session.json"))
		sentState = string(state)
		_ = filepath.WalkDir(workDir, func(path string, entry os.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				rel, _ := filepath.Rel(workDir, path)
				sentFiles = append(sentFiles, filepath.ToSlash(rel))
				if content, _ := os.ReadFile(path); strings.Contains(string(content), sandboxTestKey) {
					return fmt.Errorf("the provider key reached the sandbox in %s", rel)
				}
			}
			return err
		})
		result := succeeded("all done")
		result.checks = []sandbox.CheckResult{{Name: "check-01", Outcome: sandbox.CheckPassed}}
		result.files = map[string]string{"added.txt": "new file\n", "README.md": "changed\n"}
		result.state = map[string]string{"session.json": `{"turn":2}`}
		result.logs = "agent log\n"
		return result.write(t, resultDir)
	})
	task := harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "make the change", ReplyLimit: 1024, Resume: true}
	checks := []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"make", "test"}, TimeoutSeconds: 120}}
	reply, results, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 2, task, checks, outputDir)
	if err != nil {
		t.Fatalf("runAttempt: %v", err)
	}
	if reply.Text != "all done" || len(results) != 1 || results[0].Outcome != sandbox.CheckPassed {
		t.Fatalf("reply %+v, checks %+v", reply, results)
	}
	want := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "sonnet", Prompt: "make the change", Resume: true, ReplyLimit: 1024, Checks: checks}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Fatalf("job spec in the sandbox = %+v, want %+v", seen, want)
	}
	if sentState != `{"turn":1}` {
		t.Fatalf("carried state = %q", sentState)
	}
	if !slices.Contains(sentFiles, "README.md") || slices.ContainsFunc(sentFiles, func(name string) bool { return strings.HasPrefix(name, ".git/") }) {
		t.Fatalf("snapshot files = %v", sentFiles)
	}
	if job.ID != sandboxTestJob || job.Generation != 2 || job.Gateway.Network != "factory-sbx-0" || job.Gateway.URL != "http://factory-model-gateway:8080" || job.Gateway.Token != "fgw_token_1" {
		t.Fatalf("sandbox job = %+v", job)
	}
	for name, content := range map[string]string{"added.txt": "new file\n", "README.md": "changed\n"} {
		if got, _ := os.ReadFile(filepath.Join(worktree, name)); string(got) != content {
			t.Fatalf("%s = %q after apply", name, got)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(stateDir, sandboxStateDir, "session.json")); string(got) != `{"turn":2}` {
		t.Fatalf("state after the run = %q", got)
	}
	logs, _ := filepath.Glob(filepath.Join(outputDir, "sandbox-logs-*", "agent.txt"))
	if len(logs) != 1 {
		t.Fatalf("kept logs = %v", logs)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(outputDir, ".sandbox-*")); len(leftovers) != 0 {
		t.Fatalf("scratch left behind: %v", leftovers)
	}
	request := grants.issued[0]
	if request.JobID != sandboxTestJob || request.Generation != 2 || !slices.Equal(request.Providers, []gateway.Provider{gateway.Anthropic}) || request.Keys[gateway.Anthropic] != sandboxTestKey || len(request.Keys) != 1 || request.MaxRequests != 50 || request.MaxRequestBytes != 1<<20 || request.TTLSeconds != 120 {
		t.Fatalf("grant request = %v", request)
	}
	grants.allRevoked(t)
	if !slices.Equal(backend.gone, backend.created) || len(backend.created) != 1 {
		t.Fatalf("networks created %v, removed %v", backend.created, backend.gone)
	}
}

func TestSandboxAttemptRevokesGrantAndRemovesNetworkOnEveryExit(t *testing.T) {
	for name, run := range map[string]func(t *testing.T, executor *sandboxExecutor) error{
		"agent failed": func(t *testing.T, executor *sandboxExecutor) error {
			executor.backend.(*fakeSandboxBackend).Harness = func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
				return sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonAgentFailed}, logs: "boom"}.write(t, resultDir)
			}
			return nil
		},
		"sandbox error": func(t *testing.T, executor *sandboxExecutor) error {
			executor.backend.(*fakeSandboxBackend).Harness = func(context.Context, sandbox.Job, string, string) error { return errors.New("container exited 137") }
			return nil
		},
		"malformed result": func(t *testing.T, executor *sandboxExecutor) error {
			executor.backend.(*fakeSandboxBackend).Harness = func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
				return os.WriteFile(filepath.Join(resultDir, "unexpected.txt"), []byte("x"), 0o600)
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			worktree, stateDir, outputDir := sandboxWorkspace(t)
			executor, backend, grants := newTestSandboxExecutor(t, nil)
			_ = run(t, executor)
			_, _, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 10}, nil, outputDir)
			if err == nil {
				t.Fatal("a failed run succeeded")
			}
			grants.allRevoked(t)
			if len(backend.gone) != 1 {
				t.Fatalf("network not removed: %v", backend.gone)
			}
			if got, _ := os.ReadFile(filepath.Join(worktree, "README.md")); string(got) != "baseline\n" {
				t.Fatalf("a failed run changed the worktree: %q", got)
			}
		})
	}
}

func TestSandboxAttemptCancelEndsAsContextCanceledAndRevokes(t *testing.T) {
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	started := make(chan struct{})
	executor, backend, grants := newTestSandboxExecutor(t, func(ctx context.Context, _ sandbox.Job, _, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	_, _, err := testAgent(executor).runAttempt(ctx, sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 10}, nil, outputDir)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled run error = %v, want context.Canceled", err)
	}
	grants.allRevoked(t)
	if len(backend.gone) != 1 {
		t.Fatalf("network not removed: %v", backend.gone)
	}
}

// panickingBackend panics when a run starts.
type panickingBackend struct{ *fakeSandboxBackend }

func (panickingBackend) Start(context.Context, sandbox.Job, io.Reader) (sandbox.Handle, error) {
	panic("sandbox start panicked")
}

func TestSandboxRunRevokesGrantWhenItPanics(t *testing.T) {
	executor, backend, grants := newTestSandboxExecutor(t, nil)
	executor.backend = panickingBackend{backend}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("no panic")
			}
		}()
		_, _, _ = executor.run(context.Background(), sandboxTestJob, 1, sandbox.JobSpec{Provider: "anthropic"}, "", nil, t.TempDir(), nil)
	}()
	grants.allRevoked(t)
	if len(backend.gone) != 1 {
		t.Fatalf("network not removed after a panic: %v", backend.gone)
	}
}

func TestSandboxAttemptRefusesResultsThatDoNotMatchThePlan(t *testing.T) {
	for name, result := range map[string]sandboxResult{
		"missing check":  succeeded("ok"),
		"renamed check":  {status: sandbox.Status{Outcome: sandbox.OutcomeSucceeded}, checks: []sandbox.CheckResult{{Name: "check-02", Outcome: sandbox.CheckPassed}}},
		"reply too long": {status: sandbox.Status{Outcome: sandbox.OutcomeSucceeded}, reply: "longer than ten bytes", checks: []sandbox.CheckResult{{Name: "check-01", Outcome: sandbox.CheckPassed}}},
	} {
		t.Run(name, func(t *testing.T) {
			worktree, stateDir, outputDir := sandboxWorkspace(t)
			result.files = map[string]string{"README.md": "changed\n"}
			executor, _, grants := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, _, resultDir string) error { return result.write(t, resultDir) })
			checks := []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"true"}, TimeoutSeconds: 1}}
			_, _, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 10}, checks, outputDir)
			if !errors.Is(err, sandbox.ErrMalformed) {
				t.Fatalf("error = %v, want ErrMalformed", err)
			}
			if got, _ := os.ReadFile(filepath.Join(worktree, "README.md")); string(got) != "baseline\n" {
				t.Fatalf("a refused result changed the worktree: %q", got)
			}
			grants.allRevoked(t)
		})
	}
}

func TestSandboxAttemptWithoutKeySendsNoKeys(t *testing.T) {
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	executor, _, grants := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		return succeeded("ok").write(t, resultDir)
	})
	agent := testAgent(executor)
	agent.apiKey = ""
	if _, _, err := agent.runAttempt(context.Background(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 10}, nil, outputDir); err != nil {
		t.Fatal(err)
	}
	if grants.issued[0].Keys != nil {
		t.Fatalf("grant keys = %v", grants.issued[0].Keys)
	}
}

func TestSandboxAgentNeverRunsOnTheHost(t *testing.T) {
	if _, err := (sandboxAgent{}).Run(context.Background(), harness.Task{}); err == nil {
		t.Fatal("a sandboxed agent ran outside its sandbox")
	}
}

func TestSandboxValidateSendsOnlyTheJobAndMapsTheReason(t *testing.T) {
	for _, tc := range []struct {
		result sandboxResult
		want   error
	}{
		{succeeded(""), nil},
		{sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: harness.ReasonAuthenticationRejected}}, harness.ValidationError{Reason: harness.ReasonAuthenticationRejected}},
		{sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: harness.ReasonQuotaExhausted}}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonAgentFailed}}, harness.ValidationError{Reason: harness.ReasonUnknown}},
	} {
		var sent []string
		var spec sandbox.JobSpec
		executor, _, grants := newTestSandboxExecutor(t, func(_ context.Context, job sandbox.Job, workDir, resultDir string) error {
			_ = filepath.WalkDir(workDir, func(path string, entry os.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					rel, _ := filepath.Rel(workDir, path)
					sent = append(sent, filepath.ToSlash(rel))
				}
				return err
			})
			data, _ := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobFile)))
			spec, _ = sandbox.DecodeJobSpec(data)
			return tc.result.write(t, resultDir)
		})
		err := executor.validate(context.Background(), "pi", restapi.HarnessSettings{Provider: "openai", Model: "gpt-5.6-sol"}, "sk-openai")
		if err != tc.want {
			t.Fatalf("validate = %v, want %v", err, tc.want)
		}
		if !slices.Equal(sent, []string{sandbox.JobFile}) || spec.Mode != sandbox.ModeValidate || spec.Adapter != "pi" || spec.Provider != "openai" {
			t.Fatalf("validation sent %v with %+v", sent, spec)
		}
		if grants.issued[0].Keys[gateway.OpenAI] != "sk-openai" || grants.issued[0].JobID != "validate-pi" {
			t.Fatalf("grant = %v", grants.issued[0])
		}
		grants.allRevoked(t)
	}
	executor, _, grants := newTestSandboxExecutor(t, nil)
	if err := executor.validate(context.Background(), "claude", restapi.HarnessSettings{Provider: "openai", Model: "gpt-5.6-sol"}, ""); err != (harness.ValidationError{Reason: harness.ReasonUnknownProvider}) {
		t.Fatalf("claude with openai = %v", err)
	}
	if len(grants.issued) != 0 {
		t.Fatal("a provider the agent cannot use got a grant")
	}
}

// runSandboxedHarness runs one sandboxed attempt through runRemoteHarnessAttempt
// in a repository whose Makefile defines a test target. A fake make on PATH
// records whether any check ran on the host.
func runSandboxedHarness(t *testing.T, config restserver.RemoteWorkerConfig, heartbeat remoteHeartbeatResult, jobCtx context.Context, harnessFunc sandbox.HarnessFunc) (remoteWorkerFinish, *remotePublisherFake, *fakeGrants, error, bool) {
	t.Helper()
	executor, _, grants := newTestSandboxExecutor(t, harnessFunc)
	run := runSandboxedHarnessWith(t, config, heartbeat, jobCtx, executor)
	return run.finished, run.publisher, grants, run.err, run.ranOnHost
}

// sandboxedHarnessRun is what one attempt through runRemoteHarnessAttempt did.
type sandboxedHarnessRun struct {
	finished  remoteWorkerFinish
	publisher *remotePublisherFake
	err       error
	ranOnHost bool
	// blamed counts the reports that the agent failed to run.
	blamed int
}

func runSandboxedHarnessWith(t *testing.T, config restserver.RemoteWorkerConfig, heartbeat remoteHeartbeatResult, jobCtx context.Context, executor *sandboxExecutor, notes ...remoteWorkerNotebook) sandboxedHarnessRun {
	t.Helper()
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "Makefile"}, {"commit", "-q", "-m", "makefile"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "ran-on-host")
	if err := os.WriteFile(filepath.Join(bin, "make"), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var finished remoteWorkerFinish
	var mu sync.Mutex
	blamed := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if filepath.Base(r.URL.Path) == "provider-intent" {
			_, _ = w.Write([]byte(`{"status":"recorded"}`))
			return
		}
		if filepath.Base(r.URL.Path) == "harness" {
			var report struct{ Result string }
			if json.NewDecoder(r.Body).Decode(&report) == nil && report.Result == "execution_failed" {
				mu.Lock()
				blamed++
				mu.Unlock()
			}
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	t.Cleanup(server.Close)
	publisher := &remotePublisherFake{}
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: publisher, sandbox: executor}
	claim := remoteWorkerClaim{DatabaseNotes: notes, Publication: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}, Job: remoteWorkerJob{ID: sandboxTestJob}, Attempt: remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
	claim.Job.Request.Repository = "widget"
	claim.Job.Request.Task = "add a verified result file"
	claim.Job.ThreadID, claim.Job.ThreadPosition = sandboxTestJob, 1
	claim.Harness = &restapi.WorkerHarnessReply{HarnessSettings: restapi.HarnessSettings{Provider: "anthropic", Model: "sonnet"}}
	serveNotes(t, config.ProjectsFolder, &claim)
	heartbeats := make(chan remoteHeartbeatResult, 1)
	heartbeats <- heartbeat
	config.CommitName, config.CommitEmail = "Human Operator", "human@example.test"
	native := nativeHarness{adapter: "claude", executable: "/nonexistent/claude", sandbox: executor}
	runner := native.runner(restapi.HarnessSettings{Provider: "anthropic", Model: "sonnet"}, sandboxTestKey)
	err := runRemoteHarnessAttempt(context.Background(), jobCtx, func() {}, heartbeats, config, client, claim, runner, root, resolvedTempDir(t), client.publisher, "")
	_, statErr := os.Stat(marker)
	server.Close()
	return sandboxedHarnessRun{finished: finished, publisher: publisher, err: err, ranOnHost: statErr == nil, blamed: blamed}
}

// checkingAgent changes one file and reports the plan's checks with outcome.
func checkingAgent(t *testing.T, outcome sandbox.CheckOutcome, sent *[]sandbox.CheckSpec) sandbox.HarnessFunc {
	return func(_ context.Context, _ sandbox.Job, workDir, resultDir string) error {
		data, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobFile)))
		if err != nil {
			return err
		}
		spec, err := sandbox.DecodeJobSpec(data)
		if err != nil {
			return err
		}
		*sent = spec.Checks
		result := succeeded("changed")
		result.files = map[string]string{"verified-result": "actual change"}
		for _, check := range spec.Checks {
			result.checks = append(result.checks, sandbox.CheckResult{Name: check.Name, Outcome: outcome})
		}
		return result.write(t, resultDir)
	}
}

func TestUsageDropsAttemptSecrets(t *testing.T) {
	report := harness.Usage{Model: "model-test-secret", Output: new(int64(2))}
	check := func(t *testing.T, finished remoteWorkerFinish) {
		t.Helper()
		u := finished.Evidence.Usage
		if u == nil || u.Model != "" || u.Output == nil || *u.Output != 2 {
			t.Fatal("expected only the output count")
		}
	}
	t.Run("process", func(t *testing.T) {
		root, _, site := notebookTestFolder(t)
		check(t, runNotesClaim(t, root, resolvedTempDir(t), notesClaim(site, 1), runnerFunc(func(task harness.Task) error { task.Usage.Add(report); return nil })))
	})
	t.Run("sandbox", func(t *testing.T) {
		finished, _, _, err, _ := runSandboxedHarness(t, configRemoteWithChecks(nil, new(false)), remoteHeartbeatResult{}, t.Context(), func(_ context.Context, _ sandbox.Job, _, dir string) error {
			r := succeeded("done")
			r.status.Usage = &report
			return r.write(t, dir)
		})
		if err != nil {
			t.Fatal(err)
		}
		check(t, finished)
	})
}

func TestSandboxedAttemptRunsChecksInTheSandboxAndPublishes(t *testing.T) {
	var sent []sandbox.CheckSpec
	finished, publisher, grants, err, ranOnHost := runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, context.Background(), checkingAgent(t, sandbox.CheckPassed, &sent))
	if err != nil || finished.Status != restjobs.StatusSucceeded || publisher.calls != 1 {
		t.Fatalf("status=%s err=%v publications=%d", finished.Status, err, publisher.calls)
	}
	if ranOnHost {
		t.Fatal("a check ran on the Worker's host")
	}
	if len(sent) != 1 || sent[0].Name != restjobs.VerificationCheckTests || !sent[0].Advisory || sent[0].TimeoutSeconds != 15*60 {
		t.Fatalf("checks sent to the sandbox = %+v", sent)
	}
	if finished.Evidence.Isolation != "sandbox" {
		t.Fatalf("sandbox isolation = %q", finished.Evidence.Isolation)
	}
	if len(finished.Evidence.Checks) != 1 || finished.Evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("check evidence = %+v", finished.Evidence.Checks)
	}
	if len(finished.Evidence.Changes) != 1 || finished.Evidence.Changes[0].Path != "verified-result" {
		t.Fatalf("changes = %+v", finished.Evidence.Changes)
	}
	grants.allRevoked(t)
}

func TestSandboxedAnswerNeedsConfirmationToSkipChecks(t *testing.T) {
	agent := func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		return succeeded("Answered.").write(t, resultDir)
	}
	finish, _, _, err, host := runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, t.Context(), agent)
	checks := finish.Evidence.Checks
	if err != nil || host || finish.Status != restjobs.StatusSucceeded || len(checks) != 1 || checks[0].Outcome != restjobs.VerificationNotCompleted || containsLimitation(finish.Evidence.Limitations, skippedUnchanged) {
		t.Fatalf("sandbox answer: %+v error=%v", finish, err)
	}
}

func TestSandboxedAnswerSkipsAutomaticChecks(t *testing.T) {
	agent := func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		result := succeeded("The links work.")
		result.status.ProjectUnchanged = true
		return result.write(t, resultDir)
	}
	finished, _, _, err, ranOnHost := runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, t.Context(), agent)
	if err != nil || finished.Status != restjobs.StatusSucceeded || ranOnHost || finished.Evidence.Reply != "The links work." || len(finished.Evidence.Checks) != 0 || !containsLimitation(finished.Evidence.Limitations, skippedUnchanged) {
		t.Fatalf("sandbox answer: %+v error=%v", finished, err)
	}
}

func TestSandboxedAnswerRequiresCleanGitStatus(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		late         bool
		want         string
	}{
		{"error before agent", "exit 1", false, restjobs.VerificationPassed},
		{"warning before agent", "echo warning >&2; exit 0", false, restjobs.VerificationPassed},
		{"warning after agent", "echo warning >&2; exit 0", true, restjobs.VerificationNotCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			flag := filepath.Join(bin, "uncertain")
			mustWrite(t, filepath.Join(bin, "git"), `#!/bin/sh
case " $* " in *" status --porcelain --untracked-files=all "*)
  if test -f "`+flag+`"; then `+tc.status+`; fi ;;
esac
exec "`+git+`" "$@"
`, 0755)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if !tc.late {
				mustWrite(t, flag, "", 0600)
			}
			agent := func(_ context.Context, _ sandbox.Job, workDir, resultDir string) error {
				data, err := os.ReadFile(filepath.Join(workDir, sandbox.JobFile))
				if err != nil {
					return err
				}
				spec, err := sandbox.DecodeJobSpec(data)
				if err != nil {
					return err
				}
				if spec.SkipUnchanged != tc.late || len(spec.Checks) != 1 {
					return fmt.Errorf("skip = %t, checks = %d", spec.SkipUnchanged, len(spec.Checks))
				}
				result := succeeded("Answered.")
				if tc.late {
					result.status.ProjectUnchanged = true
					mustWrite(t, flag, "", 0600)
				} else {
					if err := os.Remove(flag); err != nil {
						return err
					}
					result.checks = []sandbox.CheckResult{{Name: spec.Checks[0].Name, Outcome: sandbox.CheckPassed}}
				}
				return result.write(t, resultDir)
			}
			finish, _, _, err, host := runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, t.Context(), agent)
			checks := finish.Evidence.Checks
			if err != nil || host || finish.Status != restjobs.StatusSucceeded || len(checks) != 1 || checks[0].Outcome != tc.want || containsLimitation(finish.Evidence.Limitations, skippedUnchanged) {
				t.Fatalf("checks: %+v, status: %s, host: %t, err: %v", checks, finish.Status, host, err)
			}
		})
	}
}

func TestSandboxedAnswerWithoutChanges(t *testing.T) {
	agent := func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		result := succeeded("The links work.")
		result.checks = []sandbox.CheckResult{{Name: "check-01", Outcome: sandbox.CheckPassed}}
		return result.write(t, resultDir)
	}
	config := configRemoteWithChecks([][]string{{"make", "test"}}, nil)
	finished, publisher, _, err, ranOnHost := runSandboxedHarness(t, config, remoteHeartbeatResult{}, t.Context(), agent)
	if err != nil || finished.Status != restjobs.StatusSucceeded || publisher.calls != 0 || ranOnHost || finished.Evidence.Reply != "The links work." || finished.Publication != nil {
		t.Fatalf("sandbox answer: %+v error=%v", finished, err)
	}
}

func TestSandboxedSkippedCheck(t *testing.T) {
	agent := func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		result := succeeded("Nothing to test.")
		result.checks = []sandbox.CheckResult{{Name: "check-01", Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckNotRun, CheckOutput: sandbox.CheckOutput{DurationMS: 1, Output: "No tests were run."}}}
		return result.write(t, resultDir)
	}
	config := configRemoteWithChecks([][]string{{"make", "test-changed"}}, nil)
	finished, _, _, err, _ := runSandboxedHarness(t, config, remoteHeartbeatResult{}, t.Context(), agent)
	checks := finished.Evidence.Checks
	if err != nil || finished.Status != restjobs.StatusSucceeded || len(checks) != 1 || checks[0].Detail != restjobs.VerificationSkippedDetail || checks[0].Output != "No tests were run." {
		t.Fatalf("status=%s checks=%+v err=%v", finished.Status, checks, err)
	}
}

func TestSandboxedConfiguredCheckFailureFailsTheJob(t *testing.T) {
	var sent []sandbox.CheckSpec
	finished, publisher, _, err, ranOnHost := runSandboxedHarness(t, configRemoteWithChecks([][]string{{"make", "test"}}, nil), remoteHeartbeatResult{}, context.Background(), checkingAgent(t, sandbox.CheckFailed, &sent))
	if err != nil || finished.Status != restjobs.StatusFailed || publisher.calls != 0 || ranOnHost {
		t.Fatalf("status=%s err=%v publications=%d host=%t", finished.Status, err, publisher.calls, ranOnHost)
	}
	if len(sent) != 1 || sent[0].Name != "check-01" || sent[0].Advisory || finished.Evidence.Checks[0].Outcome != restjobs.VerificationFailed || finished.Evidence.Checks[0].Description != "make test" {
		t.Fatalf("sent %+v, evidence %+v", sent, finished.Evidence.Checks)
	}
}

func TestSandboxedAttemptCancelFinishesCanceled(t *testing.T) {
	jobCtx, cancel := context.WithCancel(context.Background())
	finished, publisher, grants, err, _ := runSandboxedHarness(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{cancellationRequested: true}, jobCtx, func(ctx context.Context, _ sandbox.Job, _, _ string) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil || finished.Status != restjobs.StatusCanceled || publisher.calls != 0 || containsLimitation(finished.Evidence.Limitations, restjobs.LimitationSandboxUnavailable) || containsLimitation(finished.Evidence.Limitations, skippedUnchanged) {
		t.Fatalf("status=%s err=%v publications=%d limitations=%v", finished.Status, err, publisher.calls, finished.Evidence.Limitations)
	}
	grants.allRevoked(t)
}

func TestSandboxedWorkerStartFailsClosedBeforeAnyClaim(t *testing.T) {
	var requests int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	workerSecret := write("worker-secret", strings.Repeat("w", 40), 0o600)
	adminSecret := write("admin-secret", strings.Repeat("g", 40), 0o600)
	brokenDocker := write("docker", "#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2\nexit 1\n", 0o755)
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	for name, edit := range map[string]func(*restserver.RemoteSandboxConfig){
		"docker unreachable":   func(*restserver.RemoteSandboxConfig) {},
		"admin secret missing": func(s *restserver.RemoteSandboxConfig) { s.Gateway.AdminSecretFile = filepath.Join(dir, "missing") },
	} {
		t.Run(name, func(t *testing.T) {
			sandboxConfig := &restserver.RemoteSandboxConfig{Enabled: true, Image: "registry.example/factory/agent@sha256:" + strings.Repeat("0", 64), DockerBinary: brokenDocker, Gateway: restserver.RemoteSandboxGateway{AdminURL: "http://127.0.0.1:1", AdminSecretFile: adminSecret, URL: "http://factory-model-gateway:8080", Container: "factory-model-gateway"}}
			edit(sandboxConfig)
			config := restserver.RemoteWorkerConfig{
				ControllerBaseURL: server.URL,
				SharedSecretFile:  workerSecret,
				WorkerID:          "worker-a",
				Repositories:      map[string]string{"widget": root},
				// The agent CLI is not on this host; a sandboxed Worker never looks for it.
				HarnessProfiles:    map[string]restserver.RemoteHarnessConfig{"claude": {Adapter: "claude", Executable: "/nonexistent/claude", Repositories: []string{"widget"}}},
				RequireCredentials: true,
				Limits:             restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096},
				Sandbox:            sandboxConfig,
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := RunRemoteWorker(ctx, config)
			if err == nil || !strings.Contains(err.Error(), "sandbox is not ready") {
				t.Fatalf("RunRemoteWorker = %v, want a sandbox readiness failure", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if requests != 0 {
				t.Fatalf("the Controller got %d requests from a Worker whose sandbox was not ready", requests)
			}
		})
	}
}

func TestSandboxedAgentsAreReadyOnlyWithAControllerKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "sk-the-workers-own-key")
	client := &remoteWorkerClient{requireCredentials: true, harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {executable: "/bin/sh", adapter: "claude"}, "pi": {executable: "/bin/sh", adapter: "pi"}})}
	if ready := client.readyAgents(); !slices.Contains(ready, "claude") {
		t.Fatalf("without the sandbox, the Worker's own key should make Claude Code ready: %v", ready)
	}
	executor, _, _ := newTestSandboxExecutor(t, nil)
	client.useSandbox(executor)
	if ready := client.readyAgents(); len(ready) != 0 {
		t.Fatalf("sandboxed agents ready without a saved key: %v", ready)
	}
	client.harnessMu.Lock()
	client.applyAgentReplyLocked(restapi.WorkerHarnessReply{Agents: map[string]restapi.WorkerAgentReply{"pi": {HarnessSettings: restapi.HarnessSettings{Provider: "openai", Model: "gpt-5.6-sol"}, APIKey: "sk-saved"}}})
	report := client.agentReportLocked()
	client.harnessMu.Unlock()
	if ready := client.readyAgents(); !slices.Equal(ready, []string{"pi"}) {
		t.Fatalf("ready with a saved key = %v", ready)
	}
	for _, agent := range report.Agents {
		if want := sandbox.GatewayProviders(agent.Adapter); !slices.Equal(agent.KeyUsers, want) {
			t.Fatalf("%s reports key providers %v, want %v", agent.Name, agent.KeyUsers, want)
		}
	}
}

// A model check that fails because the sandbox could not run, such as when
// its pinned image was removed, logs why instead of only reason=unknown.
func TestSandboxedModelCheckLogsWhyTheSandboxFailed(t *testing.T) {
	var output strings.Builder
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	client := &remoteWorkerClient{harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi"}})}
	executor, _, _ := newTestSandboxExecutor(t, func(context.Context, sandbox.Job, string, string) error {
		return errors.New("docker: Error response from daemon: No such image: sha256:" + strings.Repeat("e", 64))
	})
	client.useSandbox(executor)
	client.harnessMu.Lock()
	client.applyAgentReplyLocked(restapi.WorkerHarnessReply{Agents: map[string]restapi.WorkerAgentReply{"pi": {HarnessSettings: restapi.HarnessSettings{Provider: "openai", Model: "gpt-5.6-sol"}, APIKey: sandboxTestKey}}})
	client.harnessMu.Unlock()

	client.validateRun(context.Background(), "pi")

	logged := output.String()
	if !strings.Contains(logged, "reason=unknown") || !strings.Contains(logged, "No such image: sha256:"+strings.Repeat("e", 64)) {
		t.Fatalf("log = %q, want the reason and the sandbox's error", logged)
	}
	if strings.Contains(logged, sandboxTestKey) {
		t.Fatal("the log holds the API key")
	}
}

// A sandboxed model check names an AI service the gateway does not serve the
// agent before it reports a missing key or login, as a native check does, so
// a misspelled service is not reported as a missing key.
func TestSandboxedModelCheckReportsAnUnknownServiceBeforeAMissingKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	for _, tc := range []struct {
		name, agent, provider, key, want string
	}{
		{"misspelled service with a saved key", "pi", "opeani", "sk-saved", harness.ReasonUnknownProvider},
		{"misspelled service without a key", "pi", "opeani", "", harness.ReasonUnknownProvider},
		{"known service without a key", "pi", "openai", "", harness.ReasonCredentialsUnavailable},
		{"misspelled service without its operator login", "claude", "anthropci", "", harness.ReasonUnknownProvider},
		{"known service without its operator login", "claude", "anthropic", "", harness.ReasonCredentialsUnavailable},
		{"misspelled Gemini service without a key", "gemini", "gogle", "", harness.ReasonUnknownProvider},
		{"Gemini service without a key", "gemini", "google", "", harness.ReasonCredentialsUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &remoteWorkerClient{requireCredentials: true, harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude"}, "gemini": {adapter: "gemini"}, "pi": {adapter: "pi"}})}
			executor, _, grants := newTestSandboxExecutor(t, func(context.Context, sandbox.Job, string, string) error {
				t.Error("the check ran a sandbox")
				return nil
			})
			executor.logins = map[string][]string{"claude": {"CLAUDE_CODE_OAUTH_TOKEN"}}
			client.useSandbox(executor)
			client.harnessMu.Lock()
			client.applyAgentReplyLocked(restapi.WorkerHarnessReply{Agents: map[string]restapi.WorkerAgentReply{tc.agent: {HarnessSettings: restapi.HarnessSettings{Revision: 1, Validation: 1, Provider: tc.provider, Model: "some-model"}, APIKey: tc.key}}})
			client.harnessMu.Unlock()

			client.validateRun(context.Background(), tc.agent)

			client.harnessMu.Lock()
			result, reason := client.harnessRuns[tc.agent].result, client.harnessRuns[tc.agent].reason
			client.harnessMu.Unlock()
			if result != "failed" || reason != tc.want {
				t.Fatalf("check = %s, %s; want failed, %s", result, reason, tc.want)
			}
			if len(grants.issued) != 0 {
				t.Fatal("a check that cannot pass got a gateway grant")
			}
		})
	}
}

func TestSandboxAttemptRefusesToReplaceFilesTheSnapshotLeftOut(t *testing.T) {
	// A thread's later job reuses its worktree, which can hold an ignored
	// file that never went into the sandbox.
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	for name, content := range map[string]string{".gitignore": ".env\n", ".env": "SECRET=kept\n"} {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var sawEnv bool
	executor, _, grants := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, workDir, resultDir string) error {
		_, err := os.Stat(filepath.Join(workDir, ".env"))
		sawEnv = err == nil
		result := succeeded("done")
		result.files = map[string]string{"README.md": "changed\n", ".env": "SECRET=replaced\n"}
		return result.write(t, resultDir)
	})
	_, _, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 2, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 100, Resume: true}, nil, outputDir)
	if !errors.Is(err, sandbox.ErrUnsafe) {
		t.Fatalf("error = %v, want ErrUnsafe", err)
	}
	if sawEnv {
		t.Fatal("the ignored file was sent into the sandbox")
	}
	for name, want := range map[string]string{".env": "SECRET=kept\n", "README.md": "baseline\n"} {
		if got, _ := os.ReadFile(filepath.Join(worktree, name)); string(got) != want {
			t.Fatalf("%s = %q after a refused result", name, got)
		}
	}
	grants.allRevoked(t)
}

// opaqueStopBackend starts runs whose Wait, once its context ends, returns an
// error that does not wrap the context's, as a docker CLI killed mid-run might.
type opaqueStopBackend struct {
	*fakeSandboxBackend
	started chan struct{}
}

func (b opaqueStopBackend) Start(_ context.Context, _ sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	_, err := io.Copy(io.Discard, snapshot)
	close(b.started)
	return opaqueStopHandle{}, err
}

type opaqueStopHandle struct{}

func (opaqueStopHandle) Wait(ctx context.Context) (io.ReadCloser, error) {
	<-ctx.Done()
	return nil, errors.New("docker run exited with status 137")
}
func (opaqueStopHandle) Stop()          {}
func (opaqueStopHandle) Cancel()        {}
func (opaqueStopHandle) Cleanup() error { return nil }

func TestSandboxedCancelFinishesCanceledEvenWhenTheBackendHidesIt(t *testing.T) {
	executor, backend, grants := newTestSandboxExecutor(t, nil)
	started := make(chan struct{})
	executor.backend = opaqueStopBackend{backend, started}
	jobCtx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	run := runSandboxedHarnessWith(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{cancellationRequested: true}, jobCtx, executor)
	if run.err != nil || run.finished.Status != restjobs.StatusCanceled || run.publisher.calls != 0 || run.blamed != 0 || containsLimitation(run.finished.Evidence.Limitations, restjobs.LimitationSandboxUnavailable) {
		t.Fatalf("status=%s err=%v publications=%d blamed=%d limitations=%v", run.finished.Status, run.err, run.publisher.calls, run.blamed, run.finished.Evidence.Limitations)
	}
	grants.allRevoked(t)
}

func TestSandboxedFailuresBlameTheAgentOnlyWhenItFailed(t *testing.T) {
	agentFailed := func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
		return sandboxResult{status: sandbox.Status{Outcome: sandbox.OutcomeFailed, Reason: sandbox.ReasonAgentFailed}}.write(t, resultDir)
	}
	waitForEnd := func(ctx context.Context, _ sandbox.Job, _, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, tc := range []struct {
		name    string
		harness sandbox.HarnessFunc
		setup   func(*fakeSandboxBackend, *fakeGrants)
		timeout time.Duration
		blamed  int
	}{
		{name: "agent failed", harness: agentFailed, blamed: 1},
		// The deadline must outlast preparing the worktree, so it ends the run.
		{name: "job timed out", harness: waitForEnd, timeout: 2 * time.Second, blamed: 1},
		{name: "sandbox run timed out", harness: func(context.Context, sandbox.Job, string, string) error {
			return fmt.Errorf("%w after 30m", sandbox.ErrTimeout)
		}, blamed: 1},
		{name: "sandbox failed", harness: func(context.Context, sandbox.Job, string, string) error { return errors.New("docker daemon went away") }},
		{name: "network not created", harness: agentFailed, setup: func(b *fakeSandboxBackend, _ *fakeGrants) { b.networkErr = errors.New("address pools exhausted") }},
		{name: "grant not issued", harness: agentFailed, setup: func(_ *fakeSandboxBackend, g *fakeGrants) { g.issueErr = errors.New("gateway unreachable") }},
		{name: "malformed result", harness: func(_ context.Context, _ sandbox.Job, _, resultDir string) error {
			return os.WriteFile(filepath.Join(resultDir, "unexpected.txt"), []byte("x"), 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, backend, grants := newTestSandboxExecutor(t, tc.harness)
			if tc.setup != nil {
				tc.setup(backend, grants)
			}
			jobCtx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				jobCtx, cancel = context.WithTimeout(jobCtx, tc.timeout)
				defer cancel()
			}
			run := runSandboxedHarnessWith(t, configRemoteWithChecks(nil, nil), remoteHeartbeatResult{}, jobCtx, executor)
			if run.err != nil || run.finished.Status != restjobs.StatusFailed || run.publisher.calls != 0 {
				t.Fatalf("status=%s err=%v publications=%d", run.finished.Status, run.err, run.publisher.calls)
			}
			if run.blamed != tc.blamed {
				t.Fatalf("agent failure reports = %d, want %d", run.blamed, tc.blamed)
			}
			// Only a failure the agent did not cause tells the Controller the sandbox was to blame.
			if got, want := containsLimitation(run.finished.Evidence.Limitations, restjobs.LimitationSandboxUnavailable), tc.blamed == 0; got != want {
				t.Fatalf("sandbox limitation sent = %t, want %t: %v", got, want, run.finished.Evidence.Limitations)
			}
		})
	}
}

func TestSandboxedMissingToolSaysTheImageLacksIt(t *testing.T) {
	executor, _, _ := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, workDir, resultDir string) error {
		data, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobFile)))
		if err != nil {
			return err
		}
		spec, err := sandbox.DecodeJobSpec(data)
		if err != nil {
			return err
		}
		result := succeeded("changed")
		result.files = map[string]string{"verified-result": "actual change"}
		for _, check := range spec.Checks {
			result.checks = append(result.checks, sandbox.CheckResult{Name: check.Name, Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckMissingTool})
		}
		return result.write(t, resultDir)
	})
	run := runSandboxedHarnessWith(t, configRemoteWithChecks([][]string{{"make", "test"}}, nil), remoteHeartbeatResult{}, context.Background(), executor)
	if run.finished.Status != restjobs.StatusFailed || run.blamed != 0 {
		t.Fatalf("status=%s blamed=%d", run.finished.Status, run.blamed)
	}
	check := run.finished.Evidence.Checks[0]
	if check.Outcome != restjobs.VerificationNotCompleted || check.Detail != sandboxMissingToolDetail {
		t.Fatalf("check evidence = %+v", check)
	}
	if !restjobs.ValidVerificationChecks(run.finished.Evidence.Checks) {
		t.Fatal("the Controller would refuse the check evidence")
	}
}

func TestSandboxHostCheckPlanListsPagesAfterTheChange(t *testing.T) {
	worktree := t.TempDir()
	for name, content := range map[string]string{"index.html": "<p>hi</p>", "Makefile": "test:\n\t@true\n"} {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stale := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckWebsite, Website: true, Pages: []string{"removed.html"}}}}
	commands := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"make", "test"}, Advisory: true}}}
	website := websiteCheckPlan(worktree)
	if got := sandboxHostCheckPlan(stale, commands, worktree); len(got.checks) != 1 || !slices.Equal(got.checks[0].Pages, []string{"index.html"}) {
		t.Fatalf("a website project that gained a Makefile checks %+v", got)
	}
	if got := sandboxHostCheckPlan(stale, website, worktree); !slices.Equal(got.checks[0].Pages, []string{"index.html"}) {
		t.Fatalf("a website project checks %+v", got)
	}
	none := remoteCheckPlan{limitation: restjobs.LimitationNoProjectChecksFound}
	if got := sandboxHostCheckPlan(none, commands, worktree); len(got.checks) != 0 || got.limitation != restjobs.LimitationNoProjectChecksFound {
		t.Fatalf("a project that gained a Makefile runs %+v on the host", got)
	}
}

// Older Controllers reject new evidence fields and limitations with a 400.
func TestSandboxFailureFinishesOnAnOlderController(t *testing.T) {
	attempt := remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}
	outcome := remoteWorkerFinish{remoteWorkerAttemptRequest: remoteWorkerAttemptRequest{attempt.Generation, attempt.OwnerToken, attempt.WorkerID, attempt.BootID}, Status: restjobs.StatusFailed, Evidence: remoteWorkerEvidence{Isolation: "sandbox", Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationAgentNotVerdict, restjobs.LimitationNoChecksConfigured, restjobs.LimitationSandboxUnavailable, restjobs.LimitationStoppedWorkNotKept}}}
	for _, older := range []bool{false, true} {
		var finishes []remoteWorkerFinish
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var sent remoteWorkerFinish
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			finishes = append(finishes, sent)
			w.Header().Set("Content-Type", "application/json")
			if older && (sent.Evidence.Isolation != "" || len(sent.Evidence.Limitations) > 2) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"Request is invalid."}}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"finished"}`))
		}))
		client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
		err := retryRemoteFinish(context.Background(), client, attempt, outcome)
		server.Close()
		if err != nil {
			t.Fatalf("older=%v: finish: %v", older, err)
		}
		last := finishes[len(finishes)-1]
		if wantCalls := map[bool]int{false: 1, true: 3}[older]; len(finishes) != wantCalls || last.Status != restjobs.StatusFailed {
			t.Fatalf("older=%v: finishes = %+v, want %d ending failed", older, finishes, wantCalls)
		}
		want := outcome.Evidence.Limitations
		if older {
			want = want[:2]
		}
		if !slices.Equal(last.Evidence.Limitations, want) {
			t.Fatalf("older=%v: limitations = %v, want %v", older, last.Evidence.Limitations, want)
		}
	}
	if len(outcome.Evidence.Limitations) != 4 {
		t.Fatalf("the caller's evidence changed: %v", outcome.Evidence.Limitations)
	}
}

// While the sandbox's Docker host or gateway is down, a sandboxed Worker tells
// the Controller it is not ready, so it is given no job, and it is ready again
// once both answer. A check stands for a while, so claims do not run one each.
func TestSandboxedWorkerIsNotReadyWhileItsSandboxIsDown(t *testing.T) {
	var mu sync.Mutex
	var sent []any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		sent = append(sent, payload["execution_ready"])
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	now := time.Unix(1_000_000, 0)
	var down error
	checks := 0
	executor, _, _ := newTestSandboxExecutor(t, nil)
	executor.health = newSandboxHealth(func(context.Context) error {
		checks++
		return down
	}, func() time.Time { return now })
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker-a", bootID: "boot-a", sandbox: executor}
	claimSends := func(step string, want any, wantChecks int) {
		t.Helper()
		if claim, err := client.claim(context.Background(), "claim-health"); err != nil || claim != nil {
			t.Fatalf("%s: claim = %+v, %v", step, claim, err)
		}
		mu.Lock()
		got := sent[len(sent)-1]
		mu.Unlock()
		if got != want || checks != wantChecks {
			t.Fatalf("%s: execution_ready = %v after %d checks, want %v after %d", step, got, checks, want, wantChecks)
		}
	}
	claimSends("ready after the start-up check", nil, 0)
	down = errors.New("gateway unreachable")
	now = now.Add(time.Second)
	claimSends("within the cached check", nil, 0)
	now = now.Add(sandboxHealthTTL)
	claimSends("sandbox down", false, 1)
	// A running job's heartbeats say so too; this fake Controller answers none.
	_, _ = client.heartbeat(context.Background(), remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"})
	mu.Lock()
	heartbeat := sent[len(sent)-1]
	mu.Unlock()
	if heartbeat != false {
		t.Fatalf("heartbeat execution_ready = %v while the sandbox is down", heartbeat)
	}
	down = nil
	now = now.Add(sandboxHealthTTL)
	claimSends("sandbox back", nil, 2)
}

const sandboxTestLogin = "sk-ant-oat01-operator-login-stays-in-the-environment"

// With an operator login, the grant opens only the gateway's tunnel and
// carries no key, not even a saved one, and the job and the sandbox carry
// only the login's variable names.
func TestSandboxAttemptWithAnOperatorLoginGetsATunnelGrantAndPassesNamesOnly(t *testing.T) {
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", sandboxTestLogin)
	var job sandbox.Job
	var jobFile []byte
	executor, _, grants := newTestSandboxExecutor(t, func(_ context.Context, j sandbox.Job, workDir, resultDir string) error {
		job = j
		jobFile, _ = os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobFile)))
		return succeeded("ok").write(t, resultDir)
	})
	executor.logins = map[string][]string{"claude": {"CLAUDE_CODE_OAUTH_TOKEN"}}
	if _, _, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 10}, nil, outputDir); err != nil {
		t.Fatal(err)
	}
	if grant := grants.issued[0]; !grant.Tunnel || grant.Keys != nil || !slices.Equal(grant.Providers, []gateway.Provider{gateway.Anthropic}) {
		t.Fatalf("grant = %v, want a tunnel grant for Anthropic with no keys", grant)
	}
	if !slices.Equal(job.LoginEnv, []string{"CLAUDE_CODE_OAUTH_TOKEN"}) || job.Gateway.Token != "fgw_token_1" {
		t.Fatalf("job = %+v", job)
	}
	spec, err := sandbox.DecodeJobSpec(jobFile)
	if err != nil || !slices.Equal(spec.LoginEnv, []string{"CLAUDE_CODE_OAUTH_TOKEN"}) {
		t.Fatalf("job file = %s, %v", jobFile, err)
	}
	if strings.Contains(string(jobFile), sandboxTestLogin) || strings.Contains(string(jobFile), sandboxTestKey) {
		t.Fatal("the job file carries a credential")
	}
	grants.allRevoked(t)
}

// A login value too short to redact safely counts as missing.
func TestSandboxWithAnOperatorLoginRunsNothingWhileItsValueIsMissingOrShort(t *testing.T) {
	for _, value := range []string{"", "short77"} {
		t.Run(fmt.Sprintf("%d characters", len(value)), func(t *testing.T) {
			worktree, stateDir, outputDir := sandboxWorkspace(t)
			t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", value)
			executor, _, grants := newTestSandboxExecutor(t, func(context.Context, sandbox.Job, string, string) error {
				t.Error("a sandbox ran without a usable operator login")
				return nil
			})
			executor.logins = map[string][]string{"claude": {"CLAUDE_CODE_OAUTH_TOKEN"}}
			_, _, err := testAgent(executor).runAttempt(context.Background(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "p", ReplyLimit: 10}, nil, outputDir)
			if err == nil || !strings.Contains(err.Error(), "CLAUDE_CODE_OAUTH_TOKEN") || value != "" && strings.Contains(err.Error(), value) {
				t.Fatalf("runAttempt = %v, want an error naming the variable and not its value", err)
			}
			if err := executor.validate(context.Background(), "claude", restapi.HarnessSettings{Provider: "anthropic", Model: "sonnet"}, ""); err != (harness.ValidationError{Reason: harness.ReasonCredentialsUnavailable}) {
				t.Fatalf("validate = %v", err)
			}
			if len(grants.issued) != 0 {
				t.Fatal("a grant was issued without a usable operator login")
			}
		})
	}
}

// Without require_harness_credentials every agent is offered as before,
// except one with an operator login, which is offered only while its login
// is usable.
func TestSandboxedAgentWithAnOperatorLoginIsReadyOnlyWithItEvenWithoutRequiredCredentials(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	client := &remoteWorkerClient{harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude"}, "pi": {adapter: "pi"}})}
	executor, _, _ := newTestSandboxExecutor(t, nil)
	executor.logins = map[string][]string{"claude": {"CLAUDE_CODE_OAUTH_TOKEN"}}
	client.useSandbox(executor)
	for value, want := range map[string][]string{"": {"pi"}, "short77": {"pi"}, sandboxTestLogin: {"claude", "pi"}} {
		t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", value)
		if ready := client.readyAgents(); !slices.Equal(ready, want) {
			t.Errorf("with a %d-character login, ready = %v, want %v", len(value), ready, want)
		}
	}
}

func TestSandboxValidateWithAnOperatorLoginUsesTheTunnel(t *testing.T) {
	t.Setenv("CODEX_API_KEY", sandboxTestLogin)
	var spec sandbox.JobSpec
	executor, _, grants := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, workDir, resultDir string) error {
		data, _ := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(sandbox.JobFile)))
		spec, _ = sandbox.DecodeJobSpec(data)
		return succeeded("").write(t, resultDir)
	})
	executor.logins = map[string][]string{"codex": {"CODEX_API_KEY"}}
	if err := executor.validate(context.Background(), "codex", restapi.HarnessSettings{Provider: "openai", Model: "gpt-5"}, "sk-saved"); err != nil {
		t.Fatal(err)
	}
	if grant := grants.issued[0]; !grant.Tunnel || grant.Keys != nil {
		t.Fatalf("grant = %v", grant)
	}
	if !slices.Equal(spec.LoginEnv, []string{"CODEX_API_KEY"}) {
		t.Fatalf("spec = %+v", spec)
	}
	grants.allRevoked(t)
}

// An agent with an operator login is ready only while every login variable
// has a value, never takes a key saved in Settings, and reports no key
// providers, so the Controller offers no key for it.
func TestSandboxedAgentsWithAnOperatorLoginAreReadyOnlyWithTheirLogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	client := &remoteWorkerClient{requireCredentials: true, harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude"}, "pi": {adapter: "pi"}})}
	executor, _, _ := newTestSandboxExecutor(t, nil)
	executor.logins = map[string][]string{"claude": {"CLAUDE_CODE_OAUTH_TOKEN"}}
	client.useSandbox(executor)
	client.harnessMu.Lock()
	client.applyAgentReplyLocked(restapi.WorkerHarnessReply{Agents: map[string]restapi.WorkerAgentReply{"claude": {HarnessSettings: restapi.HarnessSettings{Provider: "anthropic", Model: "sonnet"}, APIKey: "sk-saved"}}})
	report := client.agentReportLocked()
	key := client.harnessRuns["claude"].key
	client.harnessMu.Unlock()
	if ready := client.readyAgents(); len(ready) != 0 {
		t.Fatalf("ready without the login's value: %v", ready)
	}
	if key != "" {
		t.Fatal("an agent with an operator login kept a saved key")
	}
	for _, agent := range report.Agents {
		want := sandbox.GatewayProviders(agent.Adapter)
		if agent.Adapter == "claude" {
			want = nil
		}
		if !slices.Equal(agent.KeyUsers, want) {
			t.Fatalf("%s reports key providers %v, want %v", agent.Name, agent.KeyUsers, want)
		}
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", sandboxTestLogin)
	if ready := client.readyAgents(); !slices.Equal(ready, []string{"claude"}) {
		t.Fatalf("ready with the login = %v", ready)
	}
}

func TestSandboxWarnsThatAnOperatorLoginIsReadableInTheSandbox(t *testing.T) {
	var output strings.Builder
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "sk-the-workers-own-key")
	config := restserver.RemoteWorkerConfig{
		HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"claude": {Adapter: "claude"}, "pi": {Adapter: "pi"}},
		Sandbox:         &restserver.RemoteSandboxConfig{Logins: map[string]restserver.RemoteSandboxLogin{"claude": {Env: []string{"ANTHROPIC_API_KEY"}}}},
	}
	warnSandboxSettings(config)
	logged := output.String()
	if !strings.Contains(logged, "sandbox: Claude Code uses an operator login; job code in the sandbox can read it") {
		t.Fatalf("log = %q, want the operator-login warning", logged)
	}
	if strings.Contains(logged, "sign-in is ignored") || strings.Contains(logged, "sk-the-workers-own-key") {
		t.Fatalf("log = %q", logged)
	}
	if !strings.Contains(logged, "require_harness_credentials is off") {
		t.Fatalf("log = %q, want the warning for Pi, which has no login", logged)
	}

	output.Reset()
	config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{"claude": {Adapter: "claude"}}
	warnSandboxSettings(config)
	if logged := output.String(); strings.Contains(logged, "require_harness_credentials is off") {
		t.Fatalf("log = %q, but every agent uses its own login", logged)
	}
}
