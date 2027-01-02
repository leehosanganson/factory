package runtime

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
