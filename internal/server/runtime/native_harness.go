package runtime

import (
	"context"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/a2api"
	"github.com/leehosanganson/factory/internal/harness/claude"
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
	return adapter == "pi" || adapter == "a2a-pi" || adapter == "claude"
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
	if h.adapter == "claude" {
		return "Claude Code"
	}
	return "Pi"
}

func (h nativeHarness) runner(settings restapi.HarnessSettings, apiKey string) harness.Runner {
	switch h.adapter {
	case "claude":
		return claude.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey}
	case "a2a-pi":
		return a2api.Runner{Native: pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model}}
	default:
		return pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model}
	}
}

func (h nativeHarness) validate(ctx context.Context, settings restapi.HarnessSettings, apiKey string) error {
	if h.adapter == "claude" {
		return claude.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey}.Validate(ctx, settings.Provider)
	}
	return pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model}.Validate(ctx)
}

// models lists the choices offered in Harness settings. Pi reads its local
// catalog; Claude Code's tier aliases always resolve to current models.
func (h nativeHarness) models(ctx context.Context) []restapi.HarnessModel {
	models := []restapi.HarnessModel{}
	if h.adapter == "claude" {
		for _, model := range claude.Models {
			models = append(models, restapi.HarnessModel{Provider: claude.Provider, Model: model})
		}
		return models
	}
	if output, err := pi.ListModels(ctx, h.executable); err == nil {
		models = parseHarnessModels(output)
	}
	return models
}

// apiKeyProviders are the providers whose browser-saved API key this harness
// can use. Pi reads keys only from its own files, so it has none yet.
func (h nativeHarness) apiKeyProviders() []string {
	if h.adapter == "claude" {
		return []string{claude.Provider}
	}
	return nil
}

func (h nativeHarness) credentialsReady() bool {
	if h.adapter == "claude" {
		return claude.CredentialsReady()
	}
	return pi.CredentialsReady()
}
