package restapi

import "testing"

func TestNamedAgentsValidateAndConfirmIndependently(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.harness.agents = map[string]*agentHarness{
		"claude": {settings: HarnessSettings{Revision: 1, Validation: 1, Status: "pending"}},
		"codex":  {settings: HarnessSettings{Revision: 1, Validation: 1, Status: "pending"}},
	}
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{
		{Name: "claude", Adapter: "claude", Revision: 1, Validation: 1, Result: "passed"},
		{Name: "codex", Adapter: "codex", Revision: 1, Validation: 1, Result: "failed", Reason: "authentication_rejected"},
	}})
	if !h.confirmHarness("claude", 1, 1) {
		t.Fatal("claude confirmation was refused")
	}
	if !h.harness.agents["claude"].settings.Confirmed {
		t.Fatal("claude is not confirmed after its confirmation")
	}
	if h.harness.agents["codex"].settings.Confirmed {
		t.Fatal("codex was confirmed by claude's confirmation")
	}
	if !h.agentReadyLocked(h.harness.agents["claude"]) || h.agentReadyLocked(h.harness.agents["codex"]) {
		t.Fatal("readiness leaked between agents")
	}
}

func TestLegacySingleAgentFileIsAdoptedByTheOnlyNamedAgent(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	testAgentFor(h).settings = HarnessSettings{Revision: 1, Validation: 1, Provider: "local", Model: "safe", Status: "pending"}
	h.harness.legacy = true
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{
		{Name: "pi", Adapter: "a2a-pi", Revision: 1, Validation: 1, Result: "passed"},
	}})
	if _, ok := h.harness.agents[""]; ok {
		t.Fatal("legacy entry was kept after adoption")
	}
	if got := h.harness.agents["pi"]; got == nil || got.settings.Model != "safe" || got.settings.Revision != 1 {
		t.Fatalf("pi did not adopt the legacy settings: %+v", got)
	}
}
