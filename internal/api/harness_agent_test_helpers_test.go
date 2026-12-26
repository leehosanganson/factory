package restapi

// testAgentFor returns the legacy agent, creating it for tests that set its state directly.
// passOnTestWorker says that one connected Worker offers every known agent and passed its check.
func passOnTestWorker(h *Handler, workerID string) {
	for _, agent := range h.harness.agents {
		s := agent.settings
		agent.checks = map[string]*workerCheck{workerID: {keyProviders: agent.keyProviders, revision: s.Revision, base: s.Validation, validation: s.Validation, status: "passed"}}
	}
	h.keepWorkerLocked(workerID, workerIsolation{seen: h.now(), agreed: h.now()})
}

func testAgentFor(h *Handler) *agentHarness {
	if h.harness.agents == nil {
		h.harness.agents = map[string]*agentHarness{}
	}
	if h.harness.agents[""] == nil {
		h.harness.agents[""] = &agentHarness{}
	}
	return h.harness.agents[""]
}
