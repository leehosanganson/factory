package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func agentReport(agents ...string) string {
	parts := make([]string, 0, len(agents))
	for _, agent := range agents {
		name, adapter, _ := strings.Cut(agent, ":")
		parts = append(parts, fmt.Sprintf(`{"name":%q,"adapter":%q,"result":"idle"}`, name, adapter))
	}
	return `{"worker_id":"worker-1","boot_id":"boot-1","agents":[` + strings.Join(parts, ",") + `]}`
}

func labels(h *Handler) []string {
	var got []string
	for _, choice := range h.AgentChoices() {
		got = append(got, choice.Name+"="+choice.Label)
	}
	return got
}

// Without names from the admin, a list must still tell agents of one program apart. With one agent for each program, the
// label stays the program's name, whatever the agent is called.
func TestDefaultLabelsTellAgentsOfOneProgramApart(t *testing.T) {
	for _, tc := range []struct{ agents, want []string }{
		{[]string{"claude:claude", "codex:codex"}, []string{"claude=Claude Code", "codex=Codex"}},
		{[]string{"compose:a2a-pi"}, []string{"compose=Pi"}},
		{[]string{"writer:claude", "claude:claude", "reviewer:claude", "codex:codex"}, []string{"claude=Claude Code", "codex=Codex", "reviewer=reviewer", "writer=writer"}},
		{[]string{"reviewer:claude", "writer:claude"}, []string{"reviewer=reviewer", "writer=writer"}},
		{[]string{"pi:a2a-pi", "helper:pi"}, []string{"pi=Pi", "helper=helper"}},
		// An ID that is another program's gives no right to a name.
		{[]string{"codex:claude", "claude:claude"}, []string{"claude=Claude Code", "codex=codex"}},
	} {
		h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
		reportAgents(t, h, agentReport(tc.agents...))
		got := labels(h)
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v: labels %v, want %v", tc.agents, got, tc.want)
		}
	}
}

func TestNamingAgentsOfOneProgram(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	reportAgents(t, h, agentReport("claude:claude", "reviewer:claude", "writer:claude"))
	for name, code := range map[string]int{"Claude Code": 409, "claude": 409, "writer": 409, "Critic": 200} {
		if w := nameAgent(h, "reviewer", name, ""); w.Code != code {
			t.Errorf("reviewer as %q: %d %s, want %d", name, w.Code, w.Body, code)
		}
	}
	if got := agentCalled(t, h, "reviewer"); got.Label != "Critic" || got.DefaultLabel != "reviewer" || got.Program != "Claude Code" {
		t.Fatalf("named: %+v", got)
	}
	// Claude Code stays claude's default, also while the admin calls claude something else.
	mustNameAgent(t, h, "claude", "Builder", "")
	if w := nameAgent(h, "reviewer", "Claude Code", ""); w.Code != 409 {
		t.Fatalf("reviewer took the default of claude: %d", w.Code)
	}
	for _, name := range []string{"", "reviewer"} {
		mustNameAgent(t, h, "reviewer", "Critic", "")
		mustNameAgent(t, h, "reviewer", name, "")
		if got := agentCalled(t, h, "reviewer"); got.Label != "reviewer" {
			t.Fatalf("after %q: %+v", name, got)
		}
	}
}

// A comment reaches the one agent it names, by its ID or by its label.
func TestMentionsOfAgentsOfOneProgramAreNotConfused(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	reportAgents(t, h, agentReport("claude:claude", "reviewer:claude", "writer:claude"))
	policy := &restjobs.ReplyPolicy{}
	var got []string
	seen := map[string]bool{}
	for _, candidate := range h.mentionDirectory(httptest.NewRequest("GET", "/", nil), restjobs.ThreadSnapshot{}, policy) {
		for _, alias := range []string{candidate.ID, candidate.Name} {
			alias = strings.ToLower(alias)
			if seen[alias] && !strings.EqualFold(candidate.ID, candidate.Name) {
				t.Errorf("%q names two agents", alias)
			}
			seen[alias] = true
		}
		got = append(got, candidate.ID+"="+candidate.Name)
	}
	if want := []string{"claude=Claude Code", "reviewer=reviewer", "writer=writer"}; !slices.Equal(got, want) {
		t.Fatalf("mentions %v, want %v", got, want)
	}
}

// Each agent has its own model and its own check. A job that names no agent still goes to claude first.
func TestAgentsOfOneProgramAreCheckedAndOfferedByName(t *testing.T) {
	f := newHarnessFixture(t, t.TempDir()+"/harness.json")
	now := time.Now()
	f.h.now = func() time.Time { return now }
	a := f.join("worker-a", "boot-a", map[string]string{"writer": "passed", "claude": "passed", "reviewer": "model_unavailable"})
	a.adapter = "claude"
	a.report()
	models := map[string]string{"claude": "opus", "reviewer": "missing", "writer": "haiku"}
	for name, model := range models {
		f.operator(fmt.Sprintf(`{"action":"save","agent":%q,"revision":0,"provider":"anthropic","model":%q}`, name, model))
		f.operator(fmt.Sprintf(`{"action":"validate","agent":%q,"revision":1,"use":true}`, name))
	}
	rounds(3, a)
	a.wantOffered("claude", "writer")
	if a.checks != 3 {
		t.Fatalf("%d checks, want one for each agent", a.checks)
	}
	f.h.harness.mu.Lock()
	defer f.h.harness.mu.Unlock()
	for _, s := range f.h.claimableHarnessSelectionsLocked("worker-a", func(string) bool { return true }) {
		if s.Model != models[s.Agent] {
			t.Errorf("%s would run %s, want %s", s.Agent, s.Model, models[s.Agent])
		}
	}
}

// Sixteen agents with full model lists fit in one report, or a Worker that offers them would never be ready.
func TestTheLargestAgentReportIsAccepted(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	report := harnessReport{WorkerID: "worker-1", BootID: "boot-1"}
	for i := range maxHarnessAgents {
		agent := harnessAgentReport{Name: fmt.Sprintf("agent-%d", i), Adapter: "pi", Result: "idle"}
		for j := range maxHarnessModels {
			agent.Models = append(agent.Models, HarnessModel{Provider: "some-longer-provider-name", Model: fmt.Sprintf("a-model-with-a-rather-long-name-%d-%s", j, strings.Repeat("x", 60))})
		}
		report.Agents = append(report.Agents, agent)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	reportAgents(t, h, string(body))
	if got := len(h.AgentChoices()); got != maxHarnessAgents {
		t.Fatalf("%d agents, want %d", got, maxHarnessAgents)
	}
}
