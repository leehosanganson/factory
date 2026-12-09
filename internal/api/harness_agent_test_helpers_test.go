package restapi

// testAgentFor returns the legacy agent, creating it for tests that set its state directly.
func testAgentFor(h *Handler) *agentHarness {
	if h.harness.agents == nil {
		h.harness.agents = map[string]*agentHarness{}
	}
	if h.harness.agents[""] == nil {
		h.harness.agents[""] = &agentHarness{}
	}
	return h.harness.agents[""]
}
