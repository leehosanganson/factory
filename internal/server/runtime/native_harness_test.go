package runtime

import (
	"context"
	"slices"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness/codex"
	"github.com/leehosanganson/factory/internal/harness/gemini"
	"github.com/leehosanganson/factory/internal/harness/opencode"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestCodexIsADispatchedNativeHarness(t *testing.T) {
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("CODEX_BASE_URL", "http://model:8080/v1")
	h := nativeHarness{adapter: "codex", executable: "/usr/local/bin/codex"}
	if !isNativeAdapter("codex") || h.name() != "Codex" {
		t.Fatalf("codex is not a named native adapter: name=%q", h.name())
	}
	if !slices.Equal(h.apiKeyProviders(), []string{codex.Provider}) {
		t.Fatalf("apiKeyProviders() = %v, want the OpenAI provider", h.apiKeyProviders())
	}
	if h.credentialsReady() {
		t.Fatal("codex reported ready credentials with no key")
	}
	models := h.models(context.Background())
	if len(models) != len(codex.Models) || models[0] != (restapi.HarnessModel{Provider: codex.Provider, Model: codex.Models[0]}) {
		t.Fatalf("models() = %v", models)
	}
	runner, ok := h.runner(restapi.HarnessSettings{Provider: codex.Provider, Model: codex.Models[0]}, "saved-key").(codex.Runner)
	if !ok || runner.Model != codex.Models[0] || runner.APIKey != "saved-key" || runner.BaseURL != "http://model:8080/v1" || runner.Executable != h.executable {
		t.Fatalf("runner() = %#v", runner)
	}
}

func TestOpenCodeIsADispatchedNativeHarness(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENCODE_BASE_URL", "http://model:8080/v1")
	h := nativeHarness{adapter: "opencode", executable: "/usr/local/bin/opencode"}
	if !isNativeAdapter("opencode") || h.name() != "OpenCode" {
		t.Fatalf("opencode is not a named native adapter: name=%q", h.name())
	}
	if !slices.Equal(h.apiKeyProviders(), []string{"anthropic", "openai"}) {
		t.Fatalf("apiKeyProviders() = %v, want Anthropic and OpenAI", h.apiKeyProviders())
	}
	if h.credentialsReady() {
		t.Fatal("opencode reported ready credentials with no key")
	}
	models := h.models(context.Background())
	first := opencode.Models[0]
	if len(models) != len(opencode.Models) || models[0] != (restapi.HarnessModel{Provider: first.Provider, Model: first.Model}) {
		t.Fatalf("models() = %v", models)
	}
	runner, ok := h.runner(restapi.HarnessSettings{Provider: "openai", Model: "gpt-5.6-sol"}, "saved-key").(opencode.Runner)
	if !ok || runner.Provider != "openai" || runner.Model != "gpt-5.6-sol" || runner.APIKey != "saved-key" || runner.BaseURL != "http://model:8080/v1" || runner.Executable != h.executable {
		t.Fatalf("runner() = %#v", runner)
	}
}

func TestGeminiIsADispatchedNativeHarness(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GEMINI_BASE_URL", "http://model:8080")
	h := nativeHarness{adapter: "gemini", executable: "/usr/local/bin/gemini"}
	if !isNativeAdapter("gemini") || h.name() != "Gemini CLI" {
		t.Fatalf("gemini is not a named native adapter: name=%q", h.name())
	}
	if !slices.Equal(h.apiKeyProviders(), []string{gemini.Provider}) {
		t.Fatalf("apiKeyProviders() = %v, want the Google provider", h.apiKeyProviders())
	}
	if h.credentialsReady() {
		t.Fatal("gemini reported ready credentials with no key")
	}
	models := h.models(context.Background())
	if len(models) != len(gemini.Models) || models[0] != (restapi.HarnessModel{Provider: gemini.Provider, Model: gemini.Models[0]}) {
		t.Fatalf("models() = %v", models)
	}
	runner, ok := h.runner(restapi.HarnessSettings{Provider: gemini.Provider, Model: gemini.Models[0]}, "saved-key").(gemini.Runner)
	if !ok || runner.Model != gemini.Models[0] || runner.APIKey != "saved-key" || runner.BaseURL != "http://model:8080" || runner.SystemSettings != gemini.SystemSettingsPath || runner.Executable != h.executable {
		t.Fatalf("runner() = %#v", runner)
	}
}

func TestAClaimedAgentIDCannotBeAPath(t *testing.T) {
	config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"claude": {Adapter: "claude"}}}
	for id, valid := range map[string]bool{"agent-0123456789ab": true, "../claude": false, "a/b": false, "..": false, "/tmp/x": false} {
		claim := remoteWorkerClaim{Harness: &restapi.WorkerHarnessReply{Agent: id, Harness: "claude"}}
		if _, _, err := selectClaimedHarness(config, claim, true); (err == nil) != valid {
			t.Errorf("agent %q: %v", id, err)
		}
	}
}
