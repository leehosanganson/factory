package runtime

import (
	"context"
	"os"
	"slices"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/a2api"
	"github.com/leehosanganson/factory/internal/harness/claude"
	"github.com/leehosanganson/factory/internal/harness/codex"
	"github.com/leehosanganson/factory/internal/harness/gemini"
	"github.com/leehosanganson/factory/internal/harness/opencode"
	"github.com/leehosanganson/factory/internal/harness/pi"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// nativeHarness is a coding agent the Worker drives itself, as opposed to a
// generic command run through the Factory workflow. It uses the model that its
// own settings name, unless an older choice in Harness settings names one; the
// adapter decides how that choice is used.
type nativeHarness struct {
	declarations []restserver.CapabilityDeclaration
	// lookPath replaces exec.LookPath in tests.
	lookPath   func(string) (string, error)
	adapter    string
	executable string
	// sandbox, when set, runs and checks the agent in the Worker's sandbox,
	// which reaches models only through the model gateway. The executable
	// and the Worker's own agent sign-ins are then unused.
	sandbox *sandboxExecutor
	// host, when set and sandbox is nil, runs the agent as an ordinary program
	// confined by the host sandbox. See hostsandbox.
	host *hostsandbox.Sandbox
}

func isNativeAdapter(adapter string) bool {
	switch adapter {
	case "pi", "a2a-pi", "claude", "codex", "opencode", "gemini":
		return true
	}
	return false
}

// configuredNativeHarnesses returns the Worker's native harnesses keyed by
// profile name. Several profiles may run the same adapter.
func configuredNativeHarnesses(config restserver.RemoteWorkerConfig) map[string]nativeHarness {
	harnesses := make(map[string]nativeHarness)
	for name, profile := range config.HarnessProfiles {
		if isNativeAdapter(profile.Adapter) {
			harnesses[name] = nativeHarness{adapter: profile.Adapter, executable: profile.Executable, declarations: profile.Capabilities}
		}
	}
	return harnesses
}

// isolation is where the agent's runs execute, as run evidence names it.
func (h nativeHarness) isolation() string {
	if h.sandbox != nil {
		return restjobs.IsolationSandbox
	}
	return restjobs.IsolationProcess
}

func (h nativeHarness) name() string {
	switch h.adapter {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "opencode":
		return "OpenCode"
	case "gemini":
		return "Gemini CLI"
	}
	return "Pi"
}

// runner builds the adapter for one job. The Codex, OpenCode and Gemini base URLs are
// operator-only: they come from the Worker's own environment, never from the browser or Controller.
func (h nativeHarness) runner(settings restapi.HarnessSettings, apiKey string) harness.Runner {
	if h.sandbox != nil {
		return sandboxAgent{executor: h.sandbox, adapter: h.adapter, provider: settings.Provider, model: settings.Model, apiKey: apiKey}
	}
	switch h.adapter {
	case "claude":
		return claude.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, Sandbox: h.host}
	case "codex":
		return codex.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("CODEX_BASE_URL"), Sandbox: h.host}
	case "opencode":
		return opencode.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("OPENCODE_BASE_URL"), Sandbox: h.host}
	case "gemini":
		return gemini.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("GEMINI_BASE_URL"), SystemSettings: gemini.SystemSettingsPath, Sandbox: h.host}
	case "a2a-pi":
		return a2api.Runner{Native: pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model, Sandbox: h.host}}
	default:
		return pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model, Sandbox: h.host}
	}
}

func (h nativeHarness) validate(ctx context.Context, settings restapi.HarnessSettings, apiKey string) error {
	if h.sandbox != nil {
		return h.sandbox.validate(ctx, h.adapter, settings, apiKey)
	}
	switch h.adapter {
	case "claude":
		return claude.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, Sandbox: h.host}.Validate(ctx, settings.Provider)
	case "codex":
		return codex.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("CODEX_BASE_URL"), Sandbox: h.host}.Validate(ctx, settings.Provider)
	case "opencode":
		return opencode.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("OPENCODE_BASE_URL"), Sandbox: h.host}.Validate(ctx, settings.Provider)
	case "gemini":
		return gemini.Runner{Executable: h.executable, Model: settings.Model, APIKey: apiKey, BaseURL: os.Getenv("GEMINI_BASE_URL"), SystemSettings: gemini.SystemSettingsPath, Sandbox: h.host}.Validate(ctx, settings.Provider)
	}
	return pi.Runner{Executable: h.executable, Provider: settings.Provider, Model: settings.Model, Sandbox: h.host}.Validate(ctx)
}

// models lists the choices offered in Harness settings. Pi reads its local
// catalog; Claude Code's tier aliases always resolve to current models; Codex
// offers the models its pinned CLI lists as API-supported; OpenCode offers the
// models its pinned CLI bundles for Anthropic and OpenAI; Gemini CLI offers its
// current Gemini models. A sandboxed Pi has no catalog on this host, so it
// offers OpenCode's list for the same two providers.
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
	case "opencode":
		for _, choice := range opencode.Models {
			models = append(models, restapi.HarnessModel{Provider: choice.Provider, Model: choice.Model})
		}
	case "gemini":
		for _, model := range gemini.Models {
			models = append(models, restapi.HarnessModel{Provider: gemini.Provider, Model: model})
		}
	default:
		if h.sandbox != nil {
			for _, choice := range opencode.Models {
				models = append(models, restapi.HarnessModel{Provider: choice.Provider, Model: choice.Model})
			}
			break
		}
		if output, err := pi.ListModels(ctx, h.host, h.executable); err == nil {
			models = parseHarnessModels(output)
		}
	}
	return models
}

// hasOperatorLogin reports whether this sandboxed agent uses the operator's
// own login in place of a gateway key.
func (h nativeHarness) hasOperatorLogin() bool {
	return h.sandbox != nil && h.sandbox.login(h.adapter) != nil
}

// unknownProvider reports a provider that a sandboxed agent cannot use
// because the gateway does not serve it to this agent. It is false outside
// the sandbox, where the harness's own check names an unknown provider.
func (h nativeHarness) unknownProvider(provider string) bool {
	return h.sandbox != nil && !slices.Contains(sandbox.GatewayProviders(h.adapter), provider)
}

// needsModel reports whether the agent can run only with a chosen provider and
// model. OpenCode and Gemini CLI always get one, and a sandboxed agent has no
// settings of its own to take one from.
func (h nativeHarness) needsModel() bool {
	return h.sandbox != nil || h.adapter == "opencode" || h.adapter == "gemini"
}

// takesKey reports whether the agent can use a saved key for this provider.
// Without a chosen provider, only the key for the program's own one counts.
func (h nativeHarness) takesKey(provider string) bool {
	if provider == "" && !h.needsModel() {
		provider = harness.OwnProvider(h.adapter)
	}
	return slices.Contains(h.apiKeyProviders(), provider)
}

// apiKeyProviders are the providers whose browser-saved API key this harness
// can use. Pi on the host reads keys only from its own files, so it has none
// yet. A sandboxed agent uses the key for each provider the gateway serves it,
// unless it has an operator login, which takes the place of any saved key.
func (h nativeHarness) apiKeyProviders() []string {
	if h.sandbox != nil {
		if h.sandbox.login(h.adapter) != nil {
			return nil
		}
		return sandbox.GatewayProviders(h.adapter)
	}
	switch h.adapter {
	case "claude":
		return []string{claude.Provider}
	case "codex":
		return []string{codex.Provider}
	case "opencode":
		return opencode.Providers
	case "gemini":
		return []string{gemini.Provider}
	}
	return nil
}

// credentialsReady reports the Worker's own sign-in for the agent. A sandboxed
// agent never uses it: only a key saved in the Controller, or a usable
// operator login, makes it ready.
func (h nativeHarness) credentialsReady() bool {
	if h.hasOperatorLogin() {
		return loginProblem(h.sandbox.login(h.adapter)) == nil
	}
	if h.sandbox != nil {
		return false
	}
	switch h.adapter {
	case "claude":
		return claude.CredentialsReady(h.host != nil)
	case "codex":
		return codex.CredentialsReady()
	case "opencode":
		return opencode.CredentialsReady()
	case "gemini":
		return gemini.CredentialsReady()
	}
	return pi.CredentialsReady()
}
