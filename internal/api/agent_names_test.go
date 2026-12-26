package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const twoAgentsReport = `{"worker_id":"worker-1","boot_id":"boot-1","agents":[{"name":"claude","adapter":"claude","revision":0,"validation":0,"result":"idle"},{"name":"codex","adapter":"codex","revision":0,"validation":0,"result":"idle"}]}`

func reportAgents(t *testing.T, h *Handler, body string) {
	t.Helper()
	if response := remoteRequest(h, "/v1/worker/harness", body, remoteTestSecret); response.Code != 200 {
		t.Fatalf("report: %d %s", response.Code, response.Body)
	}
}

func nameAgent(h *Handler, agent, name, initials string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"action": "name", "agent": agent, "name": name, "initials": initials})
	r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, r)
	return w
}

func mustNameAgent(t *testing.T, h *Handler, agent, name, initials string) {
	t.Helper()
	if w := nameAgent(h, agent, name, initials); w.Code != 200 {
		t.Fatalf("name %s %q %q: %d %s", agent, name, initials, w.Code, w.Body)
	}
}

func agentCalled(t *testing.T, h *Handler, name string) AgentChoice {
	t.Helper()
	for _, choice := range h.AgentChoices() {
		if choice.Name == name {
			return choice
		}
	}
	t.Fatalf("no agent %q in %+v", name, h.AgentChoices())
	return AgentChoice{}
}

func TestAdminNamesAnAgentAndResetsIt(t *testing.T) {
	h := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness.json")).h
	reportAgents(t, h, twoAgentsReport)
	mustNameAgent(t, h, "codex", "  Reviewer ", "rv")
	if got := agentCalled(t, h, "codex"); got.Label != "Reviewer" || got.Initials != "RV" || got.Program != "Codex" {
		t.Fatalf("named agent = %+v", got)
	}
	if got := agentCalled(t, h, "claude"); got.Label != "Claude Code" || got.Initials != "" {
		t.Fatalf("other agent changed: %+v", got)
	}
	view := harnessSnapshot(t, h)["agents"].([]any)[1].(map[string]any)
	if view["label"] != "Reviewer" || view["initials"] != "RV" || view["program"] != "Codex" || view["name"] != "codex" {
		t.Fatalf("settings view = %+v", view)
	}
	for _, name := range []string{"", "  ", "codex", "Codex"} {
		mustNameAgent(t, h, "codex", "Reviewer", "")
		mustNameAgent(t, h, "codex", name, "")
		if got := agentCalled(t, h, "codex"); got.Label != "Codex" || got.Initials != "" {
			t.Fatalf("after %q: %+v", name, got)
		}
	}
	if len(h.harness.names) != 0 {
		t.Fatalf("a default name is stored: %+v", h.harness.names)
	}
}

func TestAgentNameRules(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	h.config.People = []Person{{ID: "jo", Name: "Jo Park", Role: "submitter", Enabled: true}}
	reportAgents(t, h, twoAgentsReport)
	mustNameAgent(t, h, "claude", "Builder", "B")
	for _, tc := range []struct {
		name, initials string
		code           int
	}{
		{"builder", "", 409}, {"CLAUDE", "", 409}, {"claude code", "", 409}, {"Gemini CLI", "", 409},
		{"any agent", "", 409}, {"jo park", "", 409}, {"Reviewer", "b", 409},
		{strings.Repeat("x", 41), "", 400}, {"two\nlines", "", 400}, {"tab\there", "", 400}, {"\u202eright", "", 400}, {"@codex", "", 400}, {"<b>", "", 400}, {"...", "", 400},
		{"Reviewer", "RVW", 400}, {"Reviewer", "R!", 400}, {"Reviewer", "R V", 400},
		{strings.Repeat("é", 40), "ÉÉ", 200}, {"Reviewer 2", "r2", 200},
	} {
		if w := nameAgent(h, "codex", tc.name, tc.initials); w.Code != tc.code {
			t.Errorf("%q %q: %d %s, want %d", tc.name, tc.initials, w.Code, w.Body, tc.code)
		}
	}
	if got := agentCalled(t, h, "codex"); got.Label != "Reviewer 2" || got.Initials != "R2" {
		t.Fatalf("a refused name changed the agent: %+v", got)
	}
	for _, unknown := range []string{"", "gemini", "../x"} {
		if w := nameAgent(h, unknown, "Someone", ""); w.Code != 400 {
			t.Errorf("agent %q: %d", unknown, w.Code)
		}
	}
	r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(`{"action":"name","agent":"codex","name":"Mine"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "jo", Role: "submitter"})
	if w.Code != http.StatusNotFound || agentCalled(t, h, "codex").Label != "Reviewer 2" {
		t.Fatalf("a teammate named an agent: %d %s", w.Code, w.Body)
	}
}

func TestAgentNameLeavesTheModelAlone(t *testing.T) {
	h := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness.json")).h
	reportAgents(t, h, twoAgentsReport)
	for _, body := range []string{
		`{"action":"save","agent":"codex","revision":0,"provider":"openai","model":"gpt-5"}`,
		`{"action":"validate","agent":"codex","revision":1,"use":true}`,
	} {
		if code := postHarness(t, h, body); code != 200 {
			t.Fatalf("%s: %d", body, code)
		}
	}
	before := *h.harness.agents["codex"]
	mustNameAgent(t, h, "codex", "Reviewer", "RV")
	if after := *h.harness.agents["codex"]; !reflect.DeepEqual(after, before) {
		t.Fatalf("naming changed the running check: %+v, was %+v", after, before)
	}
	if code := postHarness(t, h, `{"action":"save","agent":"codex","revision":1,"provider":"openai","model":"gpt-6"}`); code != 200 {
		t.Fatal(code)
	}
	if got := agentCalled(t, h, "codex"); got.Label != "Reviewer" || got.Initials != "RV" || got.Model != "gpt-6" {
		t.Fatalf("a model save lost the name: %+v", got)
	}
}

func TestNameAndModelSavedAtTheSameTimeBothStay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness.json")
	h := newHarnessFixture(t, file).h
	reportAgents(t, h, twoAgentsReport)
	const rounds = 20
	var both sync.WaitGroup
	both.Add(2)
	go func() {
		defer both.Done()
		for i := range rounds {
			if w := nameAgent(h, "codex", fmt.Sprintf("Reviewer %d", i), "RV"); w.Code != 200 {
				t.Errorf("name %d: %d %s", i, w.Code, w.Body)
			}
		}
	}()
	go func() {
		defer both.Done()
		for i := range rounds {
			if code := postHarness(t, h, fmt.Sprintf(`{"action":"save","agent":"codex","revision":%d,"provider":"openai","model":"gpt-%d"}`, i, i)); code != 200 {
				t.Errorf("model %d: %d", i, code)
			}
		}
	}()
	both.Wait()
	// The file is what a restart reads, so it must hold the last of both.
	h = newHarnessFixture(t, file).h
	reportAgents(t, h, twoAgentsReport)
	if got := agentCalled(t, h, "codex"); got.Label != "Reviewer 19" || got.Model != "gpt-19" {
		t.Fatalf("one save lost the other: %+v", got)
	}
}

func TestAgentNameSurvivesRestartAndAnAbsentWorker(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness.json")
	h := newHarnessFixture(t, file).h
	reportAgents(t, h, twoAgentsReport)
	// Codex has no model yet, so only its name is in the file.
	mustNameAgent(t, h, "codex", "Reviewer", "RV")
	h = newHarnessFixture(t, file).h
	if h.harness.legacy || len(h.AgentChoices()) != 0 {
		t.Fatalf("a file with only names made an agent: %+v", h.AgentChoices())
	}
	reportAgents(t, h, `{"worker_id":"worker-1","boot_id":"boot-1","agents":[{"name":"claude","adapter":"claude","revision":0,"validation":0,"result":"idle"}]}`)
	mustNameAgent(t, h, "claude", "Builder", "")
	if w := nameAgent(h, "claude", "Reviewer", ""); w.Code != 409 {
		t.Fatalf("the name of an absent agent was free: %d", w.Code)
	}
	reportAgents(t, h, twoAgentsReport)
	if got := agentCalled(t, h, "codex"); got.Label != "Reviewer" || got.Initials != "RV" {
		t.Fatalf("name lost: %+v", got)
	}
}

func TestAgentNamesInOldAndDamagedFiles(t *testing.T) {
	const agents = `"agents":{"codex":{"revision":3,"provider":"openai","model":"gpt-5","confirmed":false}},"revision":3,"provider":"openai","model":"gpt-5","confirmed":false`
	load := func(t *testing.T, content string) (*Handler, string) {
		file := filepath.Join(t.TempDir(), "harness.json")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return newHarnessFixture(t, file).h, file
	}
	t.Run("a file without names", func(t *testing.T) {
		h, file := load(t, "{"+agents+"}")
		reportAgents(t, h, twoAgentsReport)
		mustNameAgent(t, h, "codex", "Reviewer", "")
		// An older server ignores the new key and reads the same choice as before.
		data, err := os.ReadFile(file)
		var old struct {
			Agents map[string]harnessFileAgent `json:"agents"`
			Model  string                      `json:"model"`
		}
		if err != nil || json.Unmarshal(data, &old) != nil || len(old.Agents) != 1 || old.Agents["codex"].Revision != 3 || old.Model != "gpt-5" {
			t.Fatalf("file = %s, %v", data, err)
		}
	})
	t.Run("the oldest file keeps its unnamed agent and its name follows adoption", func(t *testing.T) {
		h, file := load(t, `{"revision":2,"provider":"openai","model":"gpt-5","confirmed":false}`)
		reportAgents(t, h, `{"worker_id":"worker-1","boot_id":"boot-1","agents":[{"name":"codex","adapter":"codex","revision":0,"validation":0,"result":"idle"}]}`)
		mustNameAgent(t, h, "codex", "Reviewer", "")
		h = newHarnessFixture(t, file).h
		if got := agentCalled(t, h, "codex"); got.Label != "Reviewer" || got.Model != "gpt-5" {
			t.Fatalf("after adoption: %+v", got)
		}
	})
	for name, names := range map[string]string{
		"wrong type":       `["codex"]`,
		"wrong entry type": `{"codex":7}`,
		"bad characters":   `{"codex":{"name":"two\nlines"}}`,
		"too long":         `{"codex":{"name":"` + strings.Repeat("x", 41) + `"}}`,
		"bad agent":        `{"../x":{"name":"Reviewer"}}`,
		"same name twice":  `{"claude":{"name":"Reviewer"},"codex":{"name":"reviewer"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := load(t, "{"+agents+`,"names":`+names+"}")
			reportAgents(t, h, twoAgentsReport)
			if got := agentCalled(t, h, "codex"); got.Label != "Codex" || got.Model != "gpt-5" {
				t.Fatalf("codex = %+v", got)
			}
		})
	}
}

func TestAgentNameStaysWhenItCannotBeSaved(t *testing.T) {
	h := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness.json")).h
	reportAgents(t, h, twoAgentsReport)
	mustNameAgent(t, h, "codex", "Reviewer", "")
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "missing", "harness.json")
	if w := nameAgent(h, "codex", "Builder", ""); w.Code != 503 {
		t.Fatalf("save failure: %d", w.Code)
	}
	if got := agentCalled(t, h, "codex"); got.Label != "Reviewer" {
		t.Fatalf("after a failed save: %+v", got)
	}
}

func TestAgentNameShowsWhereWorkAndCreditIsShown(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	h.config.People = []Person{{ID: "jo", Name: "Jo Park", Role: "submitter", Enabled: true}}
	reportAgents(t, h, twoAgentsReport)
	oldCredits := h.pageCredits("jo", "codex")
	mustNameAgent(t, h, "codex", "Reviewer", "RV")

	snapshot := restjobs.ThreadSnapshot{Thread: restjobs.Thread{ID: "sample", Submitter: "jo", Agent: "codex"}, Jobs: []restjobs.Snapshot{{ID: "one", Status: restjobs.StatusRunning, ClaimedAgent: "codex"}}}
	if row := h.projectDashboardThread(snapshot, "jo"); row.RunAgent != "Reviewer" || row.AssignedAgent != "codex" {
		t.Fatalf("ticket = %+v", row)
	}
	if got := projectSubmitterDashboardJob(snapshot.Jobs[0], h.agentStatuses()); got.Agent != "Reviewer" || got.AgentName != "codex" {
		t.Fatalf("job = %+v", got)
	}
	// Notes written before the change follow it too.
	for _, credits := range []string{oldCredits, h.pageCredits("jo", "codex")} {
		if got := h.pageVersion(projectsfolder.Version{Credits: credits}, "operator", false); got.Who != "Reviewer, approved by Jo Park" {
			t.Fatalf("credit = %q", got.Who)
		}
	}
	directory := h.mentionDirectory(httptest.NewRequest("GET", "/", nil), snapshot, &restjobs.ReplyPolicy{})
	named := false
	for _, candidate := range directory {
		named = named || candidate.Mention == restjobs.Mention{Kind: "agent", ID: "codex", Name: "Reviewer"}
	}
	if !named {
		t.Fatalf("mentions = %+v", directory)
	}
}
