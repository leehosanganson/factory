package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func agentProgramLog(t *testing.T) *bytes.Buffer {
	old := log.Writer()
	t.Cleanup(func() { log.SetOutput(old) })
	var buf bytes.Buffer
	log.SetOutput(&buf)
	return &buf
}

func TestAgentProgramStartup(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(map[bool]string{false: "one", true: "both"}[both], func(t *testing.T) {
			f := newFactsFixture(t)
			f.config.ControllerBaseURL, f.config.HostSandbox, f.config.RequireCredentials = "http://127.0.0.1:9999", nil, false
			f.config.Repositories = map[string]string{"widget": t.TempDir()}
			f.config.Limits = restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096}
			for name, p := range f.config.HarnessProfiles {
				p.Repositories, p.Executable = []string{"widget"}, filepath.Join(f.bin, name)
				f.config.HarnessProfiles[name] = p
			}
			f.remove(t, "claude")
			if both {
				f.remove(t, "codex")
			}
			buf := agentProgramLog(t)
			err := CheckRemoteWorker(t.Context(), f.config)
			if both {
				if err == nil || !strings.Contains(err.Error(), "claude") || !strings.Contains(err.Error(), "codex") || !strings.Contains(err.Error(), "Install") {
					t.Fatalf("startup: %v", err)
				}
			} else if err != nil || strings.Count(buf.String(), "Install") != 1 || !strings.Contains(buf.String(), "claude") {
				t.Fatalf("startup: %v, log %q", err, buf)
			}
		})
	}
}

func TestAgentProgramChanges(t *testing.T) {
	f := newFactsFixture(t)
	c := factsClient(t, f)
	c.requireCredentials = true
	for _, r := range c.harnessRuns {
		r.key = "fixture"
		r.result = "passed"
	}
	check := func(want ...string) {
		t.Helper()
		if got := c.claimReadyAgents(); got == nil || *got == nil || !slices.Equal(*got, want) || *c.executionReadiness() != (len(want) > 0) {
			t.Fatalf("ready %v, want %v", got, want)
		}
		for _, r := range c.agentReportLocked().Agents {
			if slices.Contains(want, r.Name) {
				if r.Result != "passed" || r.Reason != "" {
					t.Errorf("lost check for %s", r.Name)
				}
			} else if r.Result != "idle" || r.Reason != "program_missing" {
				t.Errorf("missing %s: %s %s", r.Name, r.Result, r.Reason)
			}
		}
	}
	check("claude", "codex")
	f.remove(t, "claude")
	check("codex")
	if err := os.Chmod(f.agentFile("codex"), 0600); err != nil {
		t.Fatal(err)
	}
	check()
	f.agent(t, "claude", "exit 0")
	check("claude")
}

func TestAgentProgramReply(t *testing.T) {
	f := newFactsFixture(t)
	c := factsClient(t, f)
	f.remove(t, "claude")
	if c.offersReplies() || !c.offersProjectReplies() || slices.Contains(*c.claimReadyAgents(), "claude") {
		t.Fatal("offered the missing text agent or lost the project agent")
	}
}

func TestAgentProgramWarnings(t *testing.T) {
	for _, tc := range []struct{ name, script, want string }{
		{"old", "echo '0.1.0 (Claude Code)'", "0.1.0 is older than"},
		{"unreadable", "echo " + strings.Repeat("private", 300), "version cannot be read"},
		{"Docker", "", "0.1.0 is older than"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFactsFixture(t)
			buf := agentProgramLog(t)
			if tc.script == "" {
				f.remove(t, "claude")
				f.remove(t, "codex")
			} else {
				f.agent(t, "claude", tc.script)
			}
			c := factsClient(t, f)
			if tc.script == "" {
				c.useSandbox(&sandboxExecutor{agentVersions: map[string]string{"claude": "0.1.0"}})
			} else {
				for _, p := range c.versions.programs {
					c.versions.read(t.Context(), p, true)
				}
			}
			if !slices.Equal(c.readyAgents(), []string{"claude", "codex"}) || strings.Count(buf.String(), tc.want) != 1 || strings.Contains(buf.String(), "private") {
				t.Fatalf("ready %v, warning %q", c.readyAgents(), buf)
			}
		})
	}
}

// A wrapper can download things, so nothing starts it only to read a version.
func TestAgentProgramWrapperIsNotStarted(t *testing.T) {
	f := newFactsFixture(t)
	buf := agentProgramLog(t)
	started := filepath.Join(f.home, "started")
	if err := os.Remove(filepath.Join(f.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	f.program(t, "claude", ": > '"+started+"'; echo '0.1.0 (Claude Code)'")
	c := factsClient(t, f)
	if _, err := os.Stat(started); !os.IsNotExist(err) || strings.Contains(buf.String(), "warning") || !slices.Contains(c.readyAgents(), "claude") {
		t.Fatalf("wrapper started: %v, log %q, ready %v", err == nil, buf, c.readyAgents())
	}
}

func TestAgentProgramInstalledLaterListsItsModels(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "pi")
	install := func(model string) {
		mustWrite(t, exe+".new", "#!/bin/sh\necho 'provider  model'\necho 'local  "+model+"'\n", 0o700)
		if err := os.Rename(exe+".new", exe); err != nil {
			t.Error(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report harnessAgentsReport
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil || len(report.Agents) != 1 {
			t.Error("invalid report")
			return
		}
		state := report.Agents[0].Reason
		for _, model := range report.Agents[0].Models {
			state += " " + model.Model
		}
		// A list ends in its own time, so a state can come more than once.
		if state == []string{"program_missing", " first", "program_missing first", " second"}[done] {
			switch done++; done {
			case 1:
				install("first")
			case 2:
				if err := os.Remove(exe); err != nil {
					t.Error(err)
				}
			case 3:
				install("second")
			case 4:
				done = 3
				cancel()
			}
		}
		// No check is due, so only the program's return can list the models.
		_, _ = w.Write([]byte(`{"agents":{"pi":{}}}`))
	}))
	defer server.Close()
	c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "fixture", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi", executable: exe}})}
	c.runHarnessControl(ctx)
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("stopped after %d of 4 states", done)
	}
}

// The Controller gives no work to a Worker that is silent for 15 seconds, so a slow model list must not delay a report.
func TestAgentProgramSlowModelListDelaysNoReport(t *testing.T) {
	dir := t.TempDir()
	exe, calls := filepath.Join(dir, "pi"), filepath.Join(dir, "calls")
	install := func(script string) {
		mustWrite(t, exe+".new", "#!/bin/sh\n"+script, 0o700)
		if err := os.Rename(exe+".new", exe); err != nil {
			t.Error(err)
		}
	}
	install("echo slow >> '" + calls + "'\nsleep 5\necho 'provider  model'\necho 'local  first'\necho end >> '" + calls + "'\n")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report harnessAgentsReport
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil || len(report.Agents) != 2 {
			t.Error("invalid report")
			return
		}
		state := report.Agents[1].Reason
		for _, model := range report.Agents[1].Models {
			state += " " + model.Model
		}
		switch seen = append(seen, state); {
		case len(seen) == 1:
			for data := []byte(nil); len(data) == 0 && ctx.Err() == nil; data, _ = os.ReadFile(calls) {
				time.Sleep(10 * time.Millisecond) // The list must run before its program goes.
			}
			if err := os.Remove(exe); err != nil {
				t.Error(err)
			}
		case len(seen) == 2:
			install("echo second >> '" + calls + "'\necho 'provider  model'\necho 'local  second'\n")
		case state == " second":
			cancel()
		}
		_, _ = w.Write([]byte(`{"agents":{"claude":{},"pi":{}}}`))
	}))
	defer server.Close()
	c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "fixture", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude", executable: "/bin/sh"}, "pi": {adapter: "pi", executable: exe}})}
	c.runHarnessControl(ctx)
	if len(seen) < 4 || !slices.Equal(seen[:3], []string{"", "program_missing", ""}) || seen[len(seen)-1] != " second" {
		t.Errorf("reports %q, want three while the first list runs and the new models last", seen)
	}
	if data, _ := os.ReadFile(calls); string(data) != "slow\nend\nsecond\n" {
		t.Errorf("lists %q, want one after the other", data)
	}
}

// The Controller may have assigned a job before its answer was lost. It gives that job again only to the same offer.
func TestAgentProgramAwayAfterALostClaimAnswerRepeatsTheOffer(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "claude")
	mustWrite(t, exe, "#!/bin/sh\n", 0o700)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var claims []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch claims = append(claims, body); len(claims) {
		case 1:
			if err := os.Remove(exe); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case 3:
			cancel()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "fixture", workerID: "worker", bootID: "boot", requireCredentials: true, harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude", executable: exe}})}
	c.harnessRuns["claude"].key = "fixture"
	if err := runRemoteWorkerSlot(ctx, ctx, restserver.RemoteWorkerConfig{}, c); err != nil || len(claims) != 3 {
		t.Fatalf("%d claims: %v", len(claims), err)
	}
	if first := claims[0]; first["execution_ready"] != true || first["live_notes"] != true || first["reply_jobs"] != true || !reflect.DeepEqual(first, claims[1]) {
		t.Errorf("first %v, then %v", first, claims[1])
	}
	if next := claims[2]; next["claim_id"] == claims[0]["claim_id"] || next["execution_ready"] != false || next["live_notes"] != nil || len(next["ready_agents"].([]any)) != 0 {
		t.Errorf("a new claim did not look again: %v", next)
	}
}

func TestAgentProgramLegacy(t *testing.T) {
	f := newFactsFixture(t)
	c := factsClient(t, f)
	f.remove(t, "claude")
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report harnessAgentsReport
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil || len(report.Agents) != 2 {
			t.Error("invalid report")
			return
		}
		a := report.Agents[0]
		seen = append(seen, a.Result+":"+a.Reason)
		if a.Reason == "program_missing" {
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	c.baseURL, c.client, c.secret = server.URL, server.Client(), "fixture"
	err := c.syncAgents(t.Context())
	server.Close()
	if err != nil || !slices.Equal(seen, []string{"idle:program_missing", "idle:"}) {
		t.Fatalf("reports %v: %v", seen, err)
	}
}

func TestPostgresAgentProgramQueue(t *testing.T) {
	s := runtimePostgresStore(t)
	f := newFactsFixture(t)
	c := factsClient(t, f)
	f.remove(t, "claude")
	for _, name := range []string{"claude", "codex"} {
		if _, _, err := s.Admit("job-"+name, restjobs.Request{Repository: "widget", Task: "work", Agent: name}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"codex", "claude"} {
		ready := *c.claimReadyAgents()
		var choices []restjobs.HarnessSelection
		for _, name := range ready {
			choices = append(choices, restjobs.HarnessSelection{Agent: name, Revision: 1, Provider: "local", Model: "test"})
		}
		claim, err := s.ClaimRemoteAttemptWithHarness(t.Context(), "claim-"+want, "worker", "boot", []string{"widget"}, false, ready, choices)
		if err != nil || claim.Job.Request.Agent != want || claim.Job.ClaimedAgent != want {
			t.Fatalf("requested %q, claimed %q, want %s: %v", claim.Job.Request.Agent, claim.Job.ClaimedAgent, want, err)
		}
		if want == "codex" {
			f.agent(t, "claude", "exit 0")
		}
	}
}

// An update can take the program away for a moment after the claim. The notes of that run must still reach its agent.
func TestAgentProgramAwayAfterTheClaimKeepsLiveNotes(t *testing.T) {
	withFastLiveNotes(t)
	for _, resumes := range []bool{true, false} {
		t.Run(map[bool]string{true: "resumes", false: "cannot resume"}[resumes], func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), "claude")
			if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			f := newLiveFake()
			attempt := remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker", BootID: "boot"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/worker/claims" {
					f.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(remoteWorkerClaim{Job: remoteWorkerJob{ID: sandboxTestJob}, Attempt: attempt})
			}))
			defer server.Close()
			c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "fixture", workerID: "worker", bootID: "boot", harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {adapter: "claude", executable: exe}})}
			claim, err := c.claim(t.Context(), "claim")
			if err != nil {
				t.Fatal(err)
			}
			claim.liveNotesAdapter = resumes
			if err := os.Remove(exe); err != nil {
				t.Fatal(err)
			}
			live := liveNotesFor(c, *claim, true)
			if !resumes {
				if _, closes := f.recorded(); live != nil || closes != 1 {
					t.Fatalf("live notes %v, closed %d times", live != nil, closes)
				}
				return
			}
			if live == nil {
				t.Fatal("the run takes no live notes")
			}
			runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
				if n == 0 {
					f.queue <- note(1, "use the cache")
					<-ctx.Done()
					return harness.Reply{}, context.Cause(ctx)
				}
				started(task)
				return harness.Reply{Text: "done"}, nil
			}}
			if _, err := runLiveTurns(t.Context(), runner, harness.Task{Prompt: "original task"}, live); err != nil {
				t.Fatal(err)
			}
			if turns := runner.turns(); len(turns) != 2 || !strings.Contains(turns[1].Prompt, "use the cache") {
				t.Fatalf("turns %+v", turns)
			}
		})
	}
}
