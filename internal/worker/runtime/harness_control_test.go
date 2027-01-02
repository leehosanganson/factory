package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestHarnessControlValidatesOnceAndReportsNoDiagnostics(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	marker := filepath.Join(dir, "calls")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n[ \"$1\" = --list-models ] && { echo 'provider  model'; echo 'local  safe'; exit 0; }\necho call >> '"+marker+"'\necho PRIVATE-PROVIDER-DIAGNOSTIC >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reports := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/worker/harness" {
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		var report struct {
			Agents []struct {
				Name   string `json:"name"`
				Result string `json:"result"`
			} `json:"agents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&report)
		if len(report.Agents) != 1 || report.Agents[0].Name != "pi" {
			t.Errorf("report does not name the pi agent: %+v", report.Agents)
		}
		if len(report.Agents) == 1 && report.Agents[0].Result == "passed" {
			reports++
			if reports == 2 {
				cancel()
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": map[string]any{"pi": map[string]any{"revision": 1, "validation": 1, "provider": "local", "model": "safe", "status": "pending", "confirmed": false}}})
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "a2a-pi", executable: exe}})}
	bounded, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	socket := filepath.Join(dir, "notify")
	listener, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("NOTIFY_SOCKET", socket)
	client.runHarnessControl(bounded)
	_ = listener.SetReadDeadline(time.Now().Add(time.Second))
	var notice [128]byte
	n, _, err := listener.ReadFromUnix(notice[:])
	if err != nil || !strings.HasPrefix(string(notice[:n]), "READY=1\nSTATUS=Connected ") {
		t.Fatalf("missing notification: %v", err)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "call\n" || reports != 2 {
		t.Fatalf("probe repeated or missing: %q reports=%d %v", data, reports, err)
	}
}

// Each agent of one program has its own model and its own real check. The checks take turns, and each result is reported
// before the next check starts, so an agent is ready without waiting for the others.
func TestAgentsOfOneProgramAreCheckedOneAtATime(t *testing.T) {
	dir := t.TempDir()
	exe, calls, busy := filepath.Join(dir, "claude"), filepath.Join(dir, "calls"), filepath.Join(dir, "busy")
	// mkdir fails when another check still runs. The model is a flag.
	mustWrite(t, exe, "#!/bin/sh\ncase \"$*\" in *model-*) ;; *) exit 0;; esac\nmkdir '"+busy+"' || { echo overlap >> '"+calls+"'; exit 1; }\necho \"$*\" | grep -o 'model-[0-9]' >> '"+calls+"'\nsleep 0.1\nrmdir '"+busy+"'\necho '{\"type\":\"result\",\"is_error\":false,\"result\":\"OK\"}'\n", 0o700)
	t.Setenv("ANTHROPIC_API_KEY", "made-up-key")
	natives, replies := map[string]nativeHarness{}, map[string]any{}
	for i := range 6 {
		name := fmt.Sprintf("agent-%d", i)
		natives[name] = nativeHarness{adapter: "claude", executable: exe}
		replies[name] = map[string]any{"revision": 1, "validation": 1, "provider": "anthropic", "model": fmt.Sprintf("model-%d", i), "status": "pending"}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var passed []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report harnessAgentsReport
		_ = json.NewDecoder(r.Body).Decode(&report)
		count := 0
		for _, agent := range report.Agents {
			if agent.Result == "passed" {
				count++
			}
		}
		if passed = append(passed, count); count == len(natives) {
			cancel()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": replies})
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(natives)}
	client.runHarnessControl(ctx)
	if !slices.Equal(passed, []int{0, 1, 2, 3, 4, 5, 6}) {
		t.Errorf("agents passed in each report: %v, want one more each time", passed)
	}
	if data, _ := os.ReadFile(calls); string(data) != "model-0\nmodel-1\nmodel-2\nmodel-3\nmodel-4\nmodel-5\n" {
		t.Errorf("model calls: %q, want one for each agent and never two at once", data)
	}
}

// A Worker with a named agent reports it even without credential checks, so
// the Controller can offer the agent for @mentions, and it asks for no saved key.
// A run that started before a new check may fail while or after that check runs.
func TestLateRunFailureKeepsTheNewCheckResult(t *testing.T) {
	var reported string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report harnessAgentsReport
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
		} else {
			reported = report.Agents[0].Result
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi", executable: "/bin/sh"}})}
	run := client.harnessRuns["pi"]
	run.revision, run.validation, run.result = 1, 8, "passed"
	client.reportHarnessExecutionFailure(context.Background(), "pi", restapi.HarnessSettings{Revision: 1, Validation: 7})
	if reported != "execution_failed" || run.result != "passed" {
		t.Fatalf("reported %q and kept %q, want the failure reported and the newer check kept", reported, run.result)
	}
	client.reportHarnessExecutionFailure(context.Background(), "pi", restapi.HarnessSettings{Revision: 1, Validation: 8})
	if run.result != "execution_failed" {
		t.Fatalf("a failure of the current check's run was not kept: %q", run.result)
	}
}

func TestWorkerReportsNamedAgentsWithoutCredentialChecks(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n[ \"$1\" = --list-models ] && { echo 'provider  model'; echo 'openai  safe'; }\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reported := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/worker/harness" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var report map[string]any
		_ = json.NewDecoder(r.Body).Decode(&report)
		select {
		case reported <- report:
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": map[string]any{}})
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker", harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi", executable: exe}})}
	config := restserver.RemoteWorkerConfig{WorkerID: "worker", Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096}}
	done := make(chan error, 1)
	go func() { done <- runRemoteWorkerLoop(ctx, config, client) }()
	select {
	case report := <-reported:
		agents, _ := report["agents"].([]any)
		if len(agents) != 1 {
			t.Fatalf("report agents = %v, want pi", report["agents"])
		}
		agent, _ := agents[0].(map[string]any)
		if agent["name"] != "pi" {
			t.Fatalf("reported agent = %v, want pi", agent)
		}
		if keys, ok := agent["api_key_providers"]; ok {
			t.Fatalf("a Worker without credential checks asked for saved keys: %v", keys)
		}
	case err := <-done:
		t.Fatalf("Worker stopped before reporting its agents: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("Worker without credential checks never reported its named agent")
	}
	cancel()
	<-done
}

func TestAgentReportSaysWhereAgentsRun(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		sandbox    *sandboxExecutor
	}{{"process", "process", nil}, {"sandbox", "sandbox", &sandboxExecutor{}}} {
		t.Run(tc.name, func(t *testing.T) {
			client := &remoteWorkerClient{harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi"}})}
			if tc.sandbox != nil {
				client.useSandbox(tc.sandbox)
			}
			if got := client.agentReportLocked().Agents[0].Isolation; got != tc.want {
				t.Fatalf("isolation = %q, want %q", got, tc.want)
			}
		})
	}
}

// An older Controller refuses unknown report fields. The Worker must stay
// online there, and must not repeat the refused request on every report.
func TestAgentReportReachesAnOlderController(t *testing.T) {
	var statuses []int
	refuseAll := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		status := http.StatusOK
		if refuseAll || strings.Contains(string(body), "isolation") || strings.Contains(string(body), "created_agents") {
			status = http.StatusBadRequest
		}
		statuses = append(statuses, status)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"agents":{"pi":{"revision":3}}}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {executable: "/bin/sh", adapter: "pi"}})}
	send := func() (restapi.WorkerHarnessReply, error) {
		statuses = nil
		var reply restapi.WorkerHarnessReply
		err := client.sendAgentReport(context.Background(), client.agentReportLocked(), &reply)
		return reply, err
	}
	// A report refused for another reason does not turn the field off.
	if _, err := send(); err == nil || len(statuses) != 3 || client.isolationRejected.Load() || client.createdAgentsRejected.Load() != 0 {
		t.Fatalf("refused report: err=%v statuses=%v", err, statuses)
	}
	refuseAll = false
	if reply, err := send(); err != nil || !slices.Equal(statuses, []int{400, 400, 200}) || reply.Agents["pi"].Revision != 3 {
		t.Fatalf("first report: reply=%+v err=%v statuses=%v", reply, err, statuses)
	}
	if _, err := send(); err != nil || !slices.Equal(statuses, []int{200}) {
		t.Fatalf("later report: err=%v statuses=%v", err, statuses)
	}
	// The Controller can be updated meanwhile, so the Worker offers to take agents again after a while.
	client.createdAgentsRejected.Store(time.Now().Add(-createdAgentsPause).Unix())
	if _, err := send(); err != nil || !slices.Equal(statuses, []int{400, 200}) {
		t.Fatalf("report after the pause: err=%v statuses=%v", err, statuses)
	}
}
