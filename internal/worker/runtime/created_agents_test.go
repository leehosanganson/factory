package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// The Worker learns of the agents an admin made from the Controller, checks each without a model, and forgets one that
// the Controller no longer names.
func TestWorkerTakesAndDropsTheAgentsAnAdminMade(t *testing.T) {
	dir := t.TempDir()
	exe, calls := filepath.Join(dir, "claude"), filepath.Join(dir, "calls")
	mustWrite(t, exe, "#!/bin/sh\necho \"$*\" >> '"+calls+"'\necho '{\"type\":\"result\",\"is_error\":false,\"result\":\"OK\"}'\n", 0o700)
	t.Setenv("ANTHROPIC_API_KEY", "made-up-key")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	made := restapi.WorkerAgentReply{Harness: "claude", HarnessSettings: restapi.HarnessSettings{Revision: 1, Validation: 1, Status: "pending"}}
	replies := map[string]restapi.WorkerAgentReply{"claude": {}, "agent-1": made, "agent-2": made, "agent-3": {Harness: "elsewhere", HarnessSettings: made.HarnessSettings}}
	var reports []harnessAgentsReport
	client := &remoteWorkerClient{secret: "test-secret", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude", executable: exe}, "gemini": {adapter: "gemini", executable: exe}})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report harnessAgentsReport
		_ = json.NewDecoder(r.Body).Decode(&report)
		reports = append(reports, report)
		if len(reports) == 3 { // Both were checked.
			delete(replies, "agent-1")
		}
		if len(reports) == 4 {
			cancel()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": replies})
	}))
	defer server.Close()
	client.baseURL, client.client = server.URL, server.Client()
	client.runHarnessControl(ctx)
	if len(reports) != 4 {
		t.Fatalf("%d reports, want 4", len(reports))
	}
	named := func(report harnessAgentsReport) []string {
		var names []string
		for _, agent := range report.Agents {
			names = append(names, strings.TrimSuffix(agent.Name+" "+agent.Harness+" "+agent.Result, " idle"))
		}
		slices.Sort(names)
		return names
	}
	if got := named(reports[0]); !reports[0].CreatedAgents || !slices.Equal(got, []string{"claude ", "gemini "}) {
		t.Fatalf("first report: %+v", reports[0])
	}
	for _, agent := range reports[0].Agents {
		if agent.NeedsModel != (agent.Name == "gemini") {
			t.Errorf("%s needs a model: %v", agent.Name, agent.NeedsModel)
		}
	}
	if got := named(reports[2]); !slices.Equal(got, []string{"agent-1 claude passed", "agent-2 claude passed", "claude ", "gemini "}) {
		t.Fatalf("after the checks: %q", got)
	}
	if got := named(reports[3]); !slices.Equal(got, []string{"agent-2 claude passed", "claude ", "gemini "}) {
		t.Fatalf("after a removal: %q", got)
	}
	if data, _ := os.ReadFile(calls); strings.Count(string(data), "\n") != 2 || strings.Contains(string(data), "--model") {
		t.Fatalf("model calls: %q, want one for each agent and none with a model", data)
	}
}

func TestAProgramThatNeedsAModelIsNotCheckedWithoutOne(t *testing.T) {
	client := &remoteWorkerClient{harnessRuns: newHarnessRuns(map[string]nativeHarness{"gemini": {adapter: "gemini", executable: "/bin/sh"}, "boxed": {adapter: "claude", sandbox: &sandboxExecutor{}}})}
	for _, name := range []string{"gemini", "boxed"} {
		client.harnessRuns[name].settings = restapi.HarnessSettings{Revision: 1, Validation: 1, Status: "pending"}
		client.validateRun(t.Context(), name)
		if run := client.harnessRuns[name]; run.result != "failed" || run.reason != harness.ReasonModelUnavailable {
			t.Errorf("%s: %s %s", name, run.result, run.reason)
		}
	}
}

// adminAndWorker runs the real Controller and the real Worker loop, whose Claude Code is the given script. It returns what
// an admin sends and a wait for something to become true.
func adminAndWorker(t *testing.T, script string) (h *restapi.Handler, client *remoteWorkerClient, admin func(method, body string) (int, string), until func(what string, ok func() bool)) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "claude")
	mustWrite(t, exe, script, 0o700)
	t.Setenv("ANTHROPIC_API_KEY", "made-up-key")
	keyFile := filepath.Join(resolvedTempDir(t), "api-key")
	mustWrite(t, keyFile, strings.Repeat("k", 48), 0o600)
	key, err := restserver.LoadAPIKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	h, err = restapi.New(struct{ restjobs.Manager }{}, key, restapi.Config{
		MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, DashboardOperatorID: "ops",
		HarnessSettingsFile: filepath.Join(dir, "harness.json"),
		Ready:               func() bool { return true }, ReadyError: func(context.Context) error { return nil },
		RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: struct{ restapi.RemoteWorkerStore }{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	client = folderTestClient(h)
	client.harnessRuns = newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude", executable: exe}})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); client.runHarnessControl(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	admin = func(method, body string) (int, string) {
		r := httptest.NewRequest(method, "/v1/harness", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		return w.Code, w.Body.String()
	}
	until = func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatalf("never: %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return h, client, admin, until
}

// The real Controller and the real Worker loop: an agent is made, passes its check, takes work, and is removed.
func TestAMadeAgentFromTheAdminToTheWorkerAndBack(t *testing.T) {
	h, client, admin, until := adminAndWorker(t, "#!/bin/sh\necho '{\"type\":\"result\",\"is_error\":false,\"result\":\"OK\"}'\n")
	var made struct{ Name string }
	until("the agent is made", func() bool {
		code, body := admin("POST", `{"action":"create","name":"Writer","worker":"folder-worker","harness":"claude"}`)
		return code == http.StatusOK && json.Unmarshal([]byte(body), &made) == nil
	})
	choice := func() (found restapi.AgentChoice) {
		for _, choice := range h.AgentChoices() {
			if choice.Name == made.Name {
				found = choice
			}
		}
		return found
	}
	until("the agent is ready", func() bool { return choice().Ready })
	if got := choice(); got.Label != "Writer" || got.Program != "Claude Code" || got.Model != "" || !slices.Contains(client.readyAgents(), made.Name) {
		t.Fatalf("agent %+v, the Worker is ready with %v", got, client.readyAgents())
	}
	client.harnessMu.Lock()
	exe := client.harnessRuns["claude"].native.executable
	client.harnessMu.Unlock()
	if err := os.Rename(exe, exe+".away"); err != nil {
		t.Fatal(err)
	}
	until("a missing program takes its agent out of work", func() bool { return !choice().Ready })
	if err := os.Rename(exe+".away", exe); err != nil {
		t.Fatal(err)
	}
	until("the saved agent comes back without another setup", func() bool { return choice().Ready })
	if code, body := admin("POST", `{"action":"remove","agent":"`+made.Name+`"}`); code != http.StatusOK {
		t.Fatalf("remove: %d %s", code, body)
	}
	until("the Worker forgets the agent", func() bool { return slices.Equal(client.readyAgents(), []string{"claude"}) })
}

// The Worker knows only the settings it is told, so the Controller alone keeps the old model at work.
func TestTheWorkerGoesBackToTheModelInUseAfterANewOneFailed(t *testing.T) {
	h, client, admin, until := adminAndWorker(t, "#!/bin/sh\ncase \"$*\" in *bad*) exit 1;; esac\necho '{\"type\":\"result\",\"is_error\":false,\"result\":\"OK\"}'\n")
	send := func(body string) bool { code, _ := admin("POST", body); return code == http.StatusOK }
	agent := func() restapi.AgentChoice {
		if choices := h.AgentChoices(); len(choices) == 1 {
			return choices[0]
		}
		return restapi.AgentChoice{}
	}
	told := func() string {
		client.harnessMu.Lock()
		defer client.harnessMu.Unlock()
		return client.harnessRuns["claude"].settings.Model
	}
	until("the first model is saved", func() bool {
		return send(`{"action":"save","agent":"claude","revision":0,"provider":"anthropic","model":"first"}`)
	})
	if !send(`{"action":"validate","agent":"claude","revision":1,"use":true}`) {
		t.Fatal("the first model is not tested")
	}
	until("the first model works", func() bool { return agent().Ready })
	if !send(`{"action":"save","agent":"claude","revision":1,"provider":"anthropic","model":"bad"}`) || !send(`{"action":"validate","agent":"claude","revision":2,"use":true}`) {
		t.Fatal("the new model is not tested")
	}
	until("the new model failed", func() bool {
		if got := agent(); !got.Ready || got.Model != "first" {
			t.Fatalf("the agent stopped: %+v", got)
		}
		_, body := admin("GET", "")
		return strings.Contains(body, `"status":"failed"`) && strings.Contains(body, `"in_use":{"provider":"anthropic","model":"first"}`)
	})
	until("the Worker is back at the first model", func() bool { return told() == "first" })
}
