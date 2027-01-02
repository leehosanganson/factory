package runtime

import "testing"

func TestKeyForNativeGoesOnlyToAProviderTheAdapterUses(t *testing.T) {
	codex := nativeHarness{adapter: "codex", executable: "/usr/local/bin/codex"}
	if got := keyForNative(codex, "openai", "saved-key"); got != "saved-key" {
		t.Fatalf("codex dropped the key for its own provider: %q", got)
	}
	if got := keyForNative(codex, "anthropic", "saved-key"); got != "" {
		t.Fatalf("codex received a key for another provider: %q", got)
	}
}

func TestClaimReadyAgentsSendsAnEmptyListForANativeWorkerWithNoReadyAgent(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	native := &remoteWorkerClient{requireCredentials: true, harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "a2a-pi", executable: "/bin/sh"}})}
	ready := native.claimReadyAgents()
	if ready == nil || len(*ready) != 0 {
		t.Fatalf("native Worker with no ready agent sent %v; want a non-nil empty list", ready)
	}
	generic := &remoteWorkerClient{}
	if generic.claimReadyAgents() != nil {
		t.Fatal("a Worker without native agents sent ready_agents, which an old Controller rejects")
	}
}
