package restapi

import (
	"path/filepath"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func legacyPendingSettings(h *Handler) {
	testAgentFor(h).settings = HarnessSettings{Revision: 1, Validation: 1, Provider: "local", Model: "safe", Status: "pending"}
	h.harness.legacy = true
}

func TestOldShapeReportKeepsLegacyAdoptionPendingForNamedReport(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	legacyPendingSettings(h)
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Revision: 1, Validation: 1, Result: "passed"})
	if _, ok := h.harness.agents[""]; !ok || !h.harness.legacy {
		t.Fatal("an old-shape report discarded the legacy settings")
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{
		{Name: "pi", Adapter: "a2a-pi", Revision: 1, Validation: 1, Result: "passed"},
	}})
	if _, ok := h.harness.agents[""]; ok || h.harness.legacy {
		t.Fatal("named report did not adopt the pending legacy settings")
	}
	if got := h.harness.agents["pi"]; got == nil || got.settings.Model != "safe" {
		t.Fatalf("pi did not adopt the legacy settings: %+v", got)
	}
}

func TestLegacyAdoptionSurvivesSaveAndRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "harness.json")
	h := newHarnessFixture(t, file).h
	legacyPendingSettings(h)
	h.harness.mu.Lock()
	err := h.saveHarnessLocked()
	h.harness.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	restarted := newHarnessFixture(t, file).h
	if !restarted.harness.legacy || restarted.harness.agents[""] == nil {
		t.Fatal("reload lost the pending legacy settings")
	}
	restarted.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{
		{Name: "codex", Adapter: "codex", Revision: 1, Validation: 1, Result: "passed"},
	}})
	if got := restarted.harness.agents["codex"]; got == nil || got.settings.Model != "safe" || restarted.harness.agents[""] != nil {
		t.Fatalf("codex did not adopt the settings after restart: %+v", got)
	}
}

// firstSelection names the default agent of a claim's selections, if there are any.
func firstSelection(selections []restjobs.HarnessSelection) (string, bool) {
	if len(selections) == 0 {
		return "", false
	}
	return selections[0].Agent, true
}

func TestDefaultAgentIsFirstReadyInFixedOrder(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	ready := HarnessSettings{Revision: 1, Validation: 1, Provider: "p", Model: "m", Status: "passed", Confirmed: true}
	h.harness.agents = map[string]*agentHarness{}
	for _, name := range []string{"pi", "gemini", "opencode", "codex", "claude", "zeta"} {
		h.harness.agents[name] = &agentHarness{present: true, settings: ready}
	}
	passOnTestWorker(h, "worker-1")
	pick := func(workerReady func(string) bool) string {
		h.harness.mu.Lock()
		defer h.harness.mu.Unlock()
		name, ok := firstSelection(h.claimableHarnessSelectionsLocked("worker-1", workerReady))
		if !ok {
			return ""
		}
		return name
	}
	all := func(string) bool { return true }
	for _, want := range []string{"claude", "codex", "opencode", "gemini", "pi", "zeta"} {
		if got := pick(all); got != want {
			t.Fatalf("default = %q, want %q", got, want)
		}
		h.harness.agents[want].settings.Confirmed = false
	}
	if got := pick(all); got != "" {
		t.Fatalf("no ready agent still picked %q", got)
	}
}

func TestDefaultSkipsAnAgentTheWorkerCannotRunNow(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	ready := HarnessSettings{Revision: 1, Validation: 1, Provider: "p", Model: "m", Status: "passed", Confirmed: true}
	h.harness.agents = map[string]*agentHarness{
		"claude": {present: true, settings: ready},
		"codex":  {present: true, settings: ready},
	}
	passOnTestWorker(h, "worker-1")
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	name, ok := firstSelection(h.claimableHarnessSelectionsLocked("worker-1", func(agent string) bool { return agent != "claude" }))
	if !ok || name != "codex" {
		t.Fatalf("default = %q (%v), want codex when claude is not ready on the Worker", name, ok)
	}
}

func TestDefaultWithNoVisibleAgentNamesNothing(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	if name, ok := firstSelection(h.claimableHarnessSelectionsLocked("worker-1", func(string) bool { return true })); ok || name != "" {
		t.Fatalf("default = %q with no agent; the Worker should apply the SHA rule", name)
	}
}
