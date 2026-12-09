package runtime

import (
	"context"
	"os"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/a2api"
	"github.com/leehosanganson/factory/internal/harness/claude"
	"github.com/leehosanganson/factory/internal/harness/codex"
	"github.com/leehosanganson/factory/internal/harness/pi"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// nativeHarness is a coding agent the Worker drives itself, as opposed to a
// generic command run through the Factory workflow. The operator picks its
// model in Harness settings; the adapter decides how that choice is used.
type nativeHarness struct {
	adapter    string
	executable string
}

func isNativeAdapter(adapter string) bool {
	switch adapter {
	case "pi", "a2a-pi", "claude", "codex":
		return true
	}
	return false
}

// configuredNativeHarness returns the Worker's native harness, if it has one.
// Validation allows at most one profile when a native adapter is configured.
func configuredNativeHarness(config restserver.RemoteWorkerConfig) (nativeHarness, bool) {
	for _, profile := range config.HarnessProfiles {
		if isNativeAdapter(profile.Adapter) {
			return nativeHarness{adapter: profile.Adapter, executable: profile.Executable}, true
		}
	}
	return nativeHarness{}, false
}

func (h nativeHarness) name() string {
	switch h.adapter {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	}
	return "Pi"
}

// runner builds the adapter for one job. The Codex base URL is operator-only:
// it comes from the Worker's own environment, never from the browser or Controller.
func (h nativeHarness) runner(settings restapi.HarnessSettings, apiKey string) harness.Runner {
	switch h.adapter {
	case "claude":
		return claude.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey}
	case "codex":
		return codex.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("CODEX_BASE_URL")}
	case "a2a-pi":
		return a2api.Runner{Native: pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model}}
	default:
		return pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model}
	}
}

func (h nativeHarness) validate(ctx context.Context, settings restapi.HarnessSettings, apiKey string) error {
	switch h.adapter {
	case "claude":
		return claude.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey}.Validate(ctx, settings.Provider)
	case "codex":
		return codex.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("CODEX_BASE_URL")}.Validate(ctx, settings.Provider)
	}
	return pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model}.Validate(ctx)
}

// models lists the choices offered in Harness settings. Pi reads its local
// catalog; Claude Code's tier aliases always resolve to current models; Codex
// offers the models its pinned CLI lists as API-supported.
func (h nativeHarness) models(ctx context.Context) []restapi.HarnessModel {
	models := []restapi.HarnessModel{}
	switch h.adapter {
	case "claude":
		for _, model := range claude.Models {
			models = append(models, restapi.HarnessModel{Provider: claude.Provider, Model: model})
		}
	case "codex":
		for _, model := range codex.Models {
			models = append(models, restapi.HarnessModel{Provider: codex.Provider, Model: model})
		}
	default:
		if output, err := pi.ListModels(ctx, h.executable); err == nil {
			models = parseHarnessModels(output)
		}
	}
	return models
}

// apiKeyProviders are the providers whose browser-saved API key this harness
// can use. Pi reads keys only from its own files, so it has none yet.
func (h nativeHarness) apiKeyProviders() []string {
	switch h.adapter {
	case "claude":
		return []string{claude.Provider}
	case "codex":
		return []string{codex.Provider}
	}
	return nil
}

func (h nativeHarness) credentialsReady() bool {
	switch h.adapter {
	case "claude":
		return claude.CredentialsReady()
	case "codex":
		return codex.CredentialsReady()
	}
	return pi.CredentialsReady()
}
