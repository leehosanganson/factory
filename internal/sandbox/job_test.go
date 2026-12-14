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
		"future version":            func(s *sandbox.JobSpec) { s.Version = 2 },
		"unknown mode":              func(s *sandbox.JobSpec) { s.Mode = "shell" },
		"gemini has no gateway":     func(s *sandbox.JobSpec) { s.Adapter, s.Provider = "gemini", "google" },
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
		"validation with a prompt": func(s *sandbox.JobSpec) { s.Mode, s.Checks = sandbox.ModeValidate, nil },
		"validation with checks":   func(s *sandbox.JobSpec) { s.Mode, s.Prompt, s.ReplyLimit = sandbox.ModeValidate, "", 0 },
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
