package runtime

import (
	"context"
	"slices"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness/codex"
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
