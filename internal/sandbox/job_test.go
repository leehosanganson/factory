package sandbox_test

import (
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

func agentSpec() sandbox.JobSpec {
	return sandbox.JobSpec{
		Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "claude-sonnet-4-5",
		Prompt: "fix the typo", ReplyLimit: 8 << 10,
		Checks: []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"go", "test", "./..."}, TimeoutSeconds: 120}},
	}
}

func TestJobSpecRoundTripsThroughJSON(t *testing.T) {
	want := agentSpec()
	want.Resume = true
	data, err := want.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, err := sandbox.DecodeJobSpec(data)
	if err != nil {
		t.Fatalf("DecodeJobSpec: %v", err)
	}
	if got.Prompt != want.Prompt || got.Model != want.Model || !got.Resume || len(got.Checks) != 1 || got.Checks[0].Argv[2] != "./..." {
		t.Fatalf("decoded %+v, want %+v", got, want)
	}
}

func TestJobSpecAcceptsEachSandboxAdapterWithAGatewayProvider(t *testing.T) {
	for _, choice := range []struct{ adapter, provider string }{
		{"claude", "anthropic"}, {"codex", "openai"},
		{"opencode", "anthropic"}, {"opencode", "openai"},
		{"pi", "anthropic"}, {"pi", "openai"},
		{"gemini", "google"},
	} {
		spec := agentSpec()
		spec.Adapter, spec.Provider = choice.adapter, choice.provider
		if err := spec.Validate(); err != nil {
			t.Errorf("%s with %s refused: %v", choice.adapter, choice.provider, err)
		}
	}
}

func TestJobSpecRefusesInvalidJobs(t *testing.T) {
	for name, change := range map[string]func(*sandbox.JobSpec){
		"skip required checks":      func(s *sandbox.JobSpec) { s.SkipUnchanged = true },
		"future version":            func(s *sandbox.JobSpec) { s.Version = 2 },
		"unknown mode":              func(s *sandbox.JobSpec) { s.Mode = "shell" },
		"gemini through anthropic":  func(s *sandbox.JobSpec) { s.Adapter = "gemini" },
		"unknown adapter":           func(s *sandbox.JobSpec) { s.Adapter = "aider" },
		"claude through openai":     func(s *sandbox.JobSpec) { s.Provider = "openai" },
		"codex through anthropic":   func(s *sandbox.JobSpec) { s.Adapter = "codex" },
		"provider with no gateway":  func(s *sandbox.JobSpec) { s.Adapter, s.Provider = "pi", "openrouter" },
		"model as a URL":            func(s *sandbox.JobSpec) { s.Model = "https://evil.example/model" },
		"model as an option":        func(s *sandbox.JobSpec) { s.Model = "--dangerously" },
		"missing model":             func(s *sandbox.JobSpec) { s.Model = "" },
		"empty prompt":              func(s *sandbox.JobSpec) { s.Prompt = "" },
		"prompt is not UTF-8":       func(s *sandbox.JobSpec) { s.Prompt = "\xff" },
		"no reply limit":            func(s *sandbox.JobSpec) { s.ReplyLimit = 0 },
		"reply limit beyond a task": func(s *sandbox.JobSpec) { s.ReplyLimit = 1 << 20 },
		"check without a program":   func(s *sandbox.JobSpec) { s.Checks[0].Argv = nil },
		"check without a timeout":   func(s *sandbox.JobSpec) { s.Checks[0].TimeoutSeconds = 0 },
		"check name with a newline": func(s *sandbox.JobSpec) { s.Checks[0].Name = "a\nb" },
		"check argument with a NUL": func(s *sandbox.JobSpec) { s.Checks[0].Argv = []string{"go", "te\x00st"} },
		"duplicate check names": func(s *sandbox.JobSpec) {
			s.Checks = append(s.Checks, s.Checks[0])
		},
		"mixed advisory and configured checks": func(s *sandbox.JobSpec) {
			s.Checks = append(s.Checks, sandbox.CheckSpec{Name: "go-vet", Argv: []string{"go", "vet"}, Advisory: true, TimeoutSeconds: 60})
		},
		"independent check with other checks": func(s *sandbox.JobSpec) { s.Review = true },
		"independent check that resumes":      func(s *sandbox.JobSpec) { s.Review, s.Checks, s.Resume = true, nil, true },
		"independent check with a hand-in":    func(s *sandbox.JobSpec) { s.Review, s.Checks, s.HandIn = true, nil, true },
		"validation with a prompt":            func(s *sandbox.JobSpec) { s.Mode, s.Checks = sandbox.ModeValidate, nil },
		"validation with checks":              func(s *sandbox.JobSpec) { s.Mode, s.Prompt, s.ReplyLimit = sandbox.ModeValidate, "", 0 },
	} {
		t.Run(name, func(t *testing.T) {
			spec := agentSpec()
			spec.Checks = append([]sandbox.CheckSpec(nil), spec.Checks...)
			change(&spec)
			if err := spec.Validate(); err == nil {
				t.Fatalf("Validate accepted %+v", spec)
			}
			if _, err := spec.Encode(); err == nil {
				t.Fatalf("Encode accepted %+v", spec)
			}
		})
	}
}

func TestJobSpecAcceptsAValidationJob(t *testing.T) {
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeValidate, Adapter: "pi", Provider: "openai", Model: "gpt-5"}
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestDecodeJobSpecRefusesUnknownFieldsAndTrailingData(t *testing.T) {
	data, err := agentSpec().Encode()
	if err != nil {
		t.Fatal(err)
	}
	withField := strings.Replace(string(data), `{`, `{"api_key":"sk-real",`, 1)
	for name, text := range map[string]string{"unknown field": withField, "trailing data": string(data) + "{}", "not JSON": "version: 1"} {
		if _, err := sandbox.DecodeJobSpec([]byte(text)); err == nil {
			t.Errorf("%s: DecodeJobSpec accepted %q", name, text)
		}
	}
}

func TestValidateLoginAcceptsEnvironmentNamesForEachSandboxAgent(t *testing.T) {
	for adapter, names := range map[string][]string{
		"claude":   {"CLAUDE_CODE_OAUTH_TOKEN"},
		"codex":    {"CODEX_API_KEY"},
		"opencode": {"ANTHROPIC_API_KEY", "OPENAI_API_KEY"},
		"pi":       {"ANTHROPIC_API_KEY"},
		"gemini":   {"GEMINI_API_KEY"},
	} {
		if err := sandbox.ValidateLogin(adapter, names); err != nil {
			t.Errorf("%s with %v refused: %v", adapter, names, err)
		}
	}
}

func TestValidateLoginRefusesUnsafeNamesAndAgents(t *testing.T) {
	for name, login := range map[string]struct {
		adapter string
		names   []string
	}{
		"unknown agent":          {"aider", []string{"ANTHROPIC_API_KEY"}},
		"no names":               {"claude", nil},
		"lower case":             {"claude", []string{"anthropic_api_key"}},
		"leading digit":          {"claude", []string{"1KEY"}},
		"leading underscore":     {"claude", []string{"_KEY"}},
		"punctuation":            {"claude", []string{"ANTHROPIC-API-KEY"}},
		"too long":               {"claude", []string{"K" + strings.Repeat("E", 64)}},
		"Factory variable":       {"claude", []string{"FACTORY_SHARED_SECRET"}},
		"Docker variable":        {"claude", []string{"DOCKER_HOST"}},
		"PATH":                   {"claude", []string{"PATH"}},
		"HOME":                   {"claude", []string{"HOME"}},
		"proxy":                  {"claude", []string{"HTTPS_PROXY"}},
		"no proxy":               {"claude", []string{"NO_PROXY"}},
		"duplicate":              {"claude", []string{"ANTHROPIC_API_KEY", "ANTHROPIC_API_KEY"}},
		"base URL":               {"claude", []string{"ANTHROPIC_BASE_URL"}},
		"Codex without its key":  {"codex", []string{"OPENAI_API_KEY"}},
		"Gemini without its key": {"gemini", []string{"GOOGLE_API_KEY"}},
		"Gemini with Vertex AI":  {"gemini", []string{"GEMINI_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI"}},
		"Gemini with a project":  {"gemini", []string{"GEMINI_API_KEY", "GOOGLE_CLOUD_PROJECT"}},
		"Gemini with Node flags": {"gemini", []string{"GEMINI_API_KEY", "NODE_OPTIONS"}},
	} {
		if err := sandbox.ValidateLogin(login.adapter, login.names); err == nil {
			t.Errorf("%s: ValidateLogin accepted %s with %v", name, login.adapter, login.names)
		}
	}
}

func TestJobSpecCarriesOnlyValidLoginNames(t *testing.T) {
	spec := agentSpec()
	spec.LoginEnv = []string{"CLAUDE_CODE_OAUTH_TOKEN"}
	data, err := spec.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	got, err := sandbox.DecodeJobSpec(data)
	if err != nil || len(got.LoginEnv) != 1 || got.LoginEnv[0] != "CLAUDE_CODE_OAUTH_TOKEN" {
		t.Fatalf("decoded %+v, %v", got, err)
	}
	spec.LoginEnv = []string{"HTTPS_PROXY"}
	if err := spec.Validate(); err == nil {
		t.Fatal("Validate accepted a proxy variable as a login")
	}
}

// A login value must be long enough that removing it from what the sandbox
// returns cannot match ordinary text; an error names only the variable.
func TestCheckLoginValueRefusesAnEmptyOrShortValueByNameOnly(t *testing.T) {
	for _, value := range []string{"", "short77"} {
		err := sandbox.CheckLoginValue("CODEX_API_KEY", value)
		if err == nil || !strings.Contains(err.Error(), "CODEX_API_KEY") || value != "" && strings.Contains(err.Error(), value) {
			t.Errorf("CheckLoginValue(%q) = %v, want an error naming only the variable", value, err)
		}
	}
	if err := sandbox.CheckLoginValue("CODEX_API_KEY", "eight888"); err != nil {
		t.Errorf("CheckLoginValue of 8 characters = %v", err)
	}
}
