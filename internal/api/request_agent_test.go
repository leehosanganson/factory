package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/worker"
)

func TestRequestAgentIsValidatedAndStored(t *testing.T) {
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)
	testChoosableAgents(handler, "claude", "codex")

	bad := postJob(handler, `{"repository":"widget","task":"Fix it.","agent":"has space"}`, "agent-bad")
	assertError(t, bad, http.StatusBadRequest, "invalid_request")

	good := postJob(handler, `{"repository":"widget","task":"Fix it.","agent":"codex"}`, "agent-good")
	if good.Code != http.StatusAccepted {
		t.Fatalf("job with agent status=%d body=%s", good.Code, good.Body.String())
	}
	var created struct {
		Job restjobs.Snapshot `json:"job"`
	}
	if err := json.Unmarshal(good.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Job.Request.Agent != "codex" {
		t.Fatalf("created job agent = %q, want codex", created.Job.Request.Agent)
	}
}

func TestRequestAgentNameRules(t *testing.T) {
	for _, name := range []string{"", "claude", "pi-2", "a_b"} {
		if !restjobs.ValidAgentName(name) {
			t.Errorf("ValidAgentName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"-x", "has space", "../escape", "a/b", strings.Repeat("a", 65)} {
		if restjobs.ValidAgentName(name) {
			t.Errorf("ValidAgentName(%q) = true, want false", name)
		}
	}
}

func TestQueuedRequestSaysWhichAgentItWaitsFor(t *testing.T) {
	queued := restjobs.Snapshot{Status: restjobs.StatusQueued, Request: restjobs.Request{Repository: "widget", Task: "x", Agent: "codex"}}
	notReady := map[string]agentStatus{"codex": {Label: "Codex", Ready: false}}
	if got := projectSubmitterDashboardJob(queued, notReady).Waiting; got != "Codex is not available right now. This starts when it is back." {
		t.Fatalf("waiting reason = %q", got)
	}
	if got := projectSubmitterDashboardJob(queued, nil).Waiting; got != "The agent is not available right now. This starts when it is back." {
		t.Fatalf("unknown agent reason = %q", got)
	}
	ready := map[string]agentStatus{"codex": {Label: "Codex", Ready: true}}
	if got := projectSubmitterDashboardJob(queued, ready).Waiting; got != "" {
		t.Fatalf("ready agent still reports waiting: %q", got)
	}
	running := queued
	running.Status = restjobs.StatusRunning
	running.ClaimedAgent = "codex"
	if got := projectSubmitterDashboardJob(running, notReady); got.Waiting != "" || got.Agent != "Codex" || got.AgentName != "codex" {
		t.Fatalf("running Job projection = %+v", got)
	}
}

func TestOwnerSeesLocalRunFromClaim(t *testing.T) {
	for _, backend := range []string{restserver.PersistenceBackendMemory, restserver.PersistenceBackendSQLite} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			config := restserver.DefaultConfig()
			config.Repositories = map[string]string{"widget": dir}
			config.APIKeyFile = filepath.Join(dir, "api-key")
			config.Harness = restserver.HarnessConfig{Executable: "/usr/bin/pi", Args: []string{"--provider", "openai", "--model", "gpt-5.6-sol", "{system_prompt}", "{task}"}}
			config.Persistence.Backend = backend
			if backend == restserver.PersistenceBackendSQLite {
				config.Persistence.Path = filepath.Join(dir, "jobs.db")
			}
			store, err := restworker.NewLocalServerJobManager(config)
			if err != nil {
				t.Fatal(err)
			}
			if db, ok := store.(*restjobs.SQLiteStore); ok {
				defer db.CloseStore()
			}
			defer store.Close()
			job, _, err := store.AdmitAs("run", "owner", restjobs.Request{Repository: "widget", Task: "Check it."})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := store.ClaimNextAttempt()
			if err != nil || claim.Harness.Provider != "openai" || claim.Harness.Model != "gpt-5.6-sol" {
				t.Fatalf("claimed %+v, err = %v", claim.Harness, err)
			}
			config.Harness.Args[1], config.Harness.Args[3] = "anthropic", "claude-opus-5-5"
			evidence := restjobs.VerificationEvidence{Run: claim.ProcessAttempt().ProcessRun()}
			if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			saved, err := store.GetForPrincipal(job.ID, "owner")
			if err != nil || saved.Verification == nil || saved.Verification.Run == nil || *saved.Verification.Run != (restjobs.RunSummary{Service: "openai", Model: "gpt-5.6-sol", Isolation: "process"}) {
				t.Fatalf("stored evidence = %+v, err = %v", saved.Verification, err)
			}
			if run := projectSubmitterThreadJob(saved, nil).Run; run == nil || run.ServiceLabel != "OpenAI" || run.Model != "gpt-5.6-sol" || run.Isolation != "process" {
				t.Fatalf("owner run = %+v", run)
			}
		})
	}
}

func TestOwnerSeesWhichAgentRanTheJob(t *testing.T) {
	ran := restjobs.Snapshot{Status: restjobs.StatusSucceeded, ClaimedAgent: "claude", Request: restjobs.Request{Repository: "widget", Task: "x"}}
	statuses := map[string]agentStatus{"claude": {Label: "Claude Code", Ready: true}}
	ran.Verification = &restjobs.VerificationEvidence{Run: &restjobs.RunSummary{Service: "anthropic", Isolation: restjobs.IsolationSandbox}}
	got := projectSubmitterThreadJob(ran, statuses)
	if got.Run == nil || got.Run.ServiceLabel != "Anthropic" || got.Run.Isolation != "sandbox" || got.Verification.Run != nil {
		t.Fatalf("owner run = %+v, evidence = %+v", got.Run, got.Verification)
	}
	if got.Agent != "Claude Code" || got.AgentName != "claude" {
		t.Fatalf("done-by projection = agent %q name %q", got.Agent, got.AgentName)
	}
	ran.Verification.Run.Service = "private-provider"
	if run := projectSubmitterDashboardJob(ran, statuses).Run; run == nil || run.ServiceLabel != "Other AI service" {
		t.Fatalf("unknown service: %+v", run)
	}
	redacted := (&Handler{}).projectThreadJobs(context.Background(), restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{ran}}, restserver.Principal{ID: "someone-else", Role: "operator"})
	encoded, err := json.Marshal(redacted)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "claude") || strings.Contains(string(encoded), "Claude Code") || strings.Contains(string(encoded), `"run"`) {
		t.Fatalf("another operator saw the agent: %s", encoded)
	}
}

func TestAgentChoicesCarryNoKeysReasonsOrWorkers(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	ready := HarnessSettings{Revision: 1, Validation: 1, Provider: "private-provider", Model: "local-model", Status: "passed", Confirmed: true}
	h.harness.agents = map[string]*agentHarness{
		"codex":  {present: true, adapter: "codex", settings: ready, models: []HarnessModel{{Provider: "p", Model: "other-model"}}, keyProviders: []string{"openai"}},
		"claude": {present: true, adapter: "claude", settings: HarnessSettings{Revision: 1, Validation: 1, Provider: "openrouter", Status: "failed", FailureReason: "auth"}},
	}
	passOnTestWorker(h, "worker-secret")
	h.recordWorkerLocked(harnessReport{WorkerID: "worker-secret"}, []harnessAgentReport{{Name: "codex", Isolation: restjobs.IsolationSandbox}, {Name: "claude"}}, h.now())
	encoded, err := json.Marshal(h.AgentChoices())
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `[{"service_label":"OpenRouter","name":"claude","label":"Claude Code","program":"Claude Code","default_label":"Claude Code","ready":false},{"name":"codex","label":"Codex","program":"Codex","default_label":"Codex","ready":true,"model":"local-model","isolation":"sandbox"}]` {
		t.Fatalf("choices JSON = %s", encoded)
	}
}

func TestReportedIsolation(t *testing.T) {
	report := func(worker, isolation string) string {
		field := ""
		if isolation != "" {
			field = `,"isolation":"` + isolation + `"`
		}
		return `{"worker_id":"` + worker + `","boot_id":"boot-` + worker + `","agents":[{"name":"pi","adapter":"pi","revision":0,"validation":0,"result":"idle"` + field + `}]}`
	}
	setup := func(t *testing.T) (*Handler, *time.Time, func(worker, isolation string), func(want string)) {
		h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
		now := time.Now()
		h.now = func() time.Time { return now }
		send := func(worker, isolation string) {
			t.Helper()
			if response := remoteRequest(h, "/v1/worker/harness", report(worker, isolation), remoteTestSecret); response.Code != http.StatusOK {
				t.Fatalf("report: %d %s", response.Code, response.Body)
			}
		}
		want := func(isolation string) {
			t.Helper()
			if choices := h.AgentChoices(); len(choices) != 1 || choices[0].Isolation != isolation {
				t.Fatalf("choices = %+v, want isolation %q", choices, isolation)
			}
		}
		return h, &now, send, want
	}
	t.Run("an unknown value is refused", func(t *testing.T) {
		h, _, send, want := setup(t)
		send("one", "process")
		if response := remoteRequest(h, "/v1/worker/harness", report("one", "/srv/private"), remoteTestSecret); response.Code != http.StatusBadRequest {
			t.Fatalf("bad isolation: %d %s", response.Code, response.Body)
		}
		want("process")
	})
	t.Run("an older Worker leaves it unknown", func(t *testing.T) {
		_, _, send, want := setup(t)
		send("one", "")
		want("")
	})
	t.Run("a Worker that changes mode replaces its own report", func(t *testing.T) {
		_, _, send, want := setup(t)
		send("one", "process")
		send("one", "sandbox")
		want("sandbox")
	})
	t.Run("Workers that disagree leave it unknown until one is gone", func(t *testing.T) {
		_, now, send, want := setup(t)
		send("one", "sandbox")
		send("two", "sandbox")
		want("sandbox")
		send("two", "process")
		want("")
		send("two", "")
		want("")
		*now = now.Add(workerIsolationLifetime)
		send("one", "sandbox")
		want("sandbox")
	})
}
