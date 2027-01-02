package workflow

import (
	"strings"
	"testing"
	"time"
)

func TestConfigRequiresTaskAndSystemPromptExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		args    []string
		wantErr string
	}{
		{name: "valid in arguments", command: "pi", args: []string{"{task}", "{system_prompt}"}},
		{name: "valid across command and arguments", command: "agent-{task}", args: []string{"{system_prompt}"}},
		{name: "optional stage and workdir", command: "pi", args: []string{"{task}", "{system_prompt}", "{stage}", "{workdir}"}},
		{name: "missing task", command: "pi", args: []string{"{system_prompt}"}, wantErr: "{task}"},
		{name: "missing system prompt", command: "pi", args: []string{"{task}"}, wantErr: "{system_prompt}"},
		{name: "duplicate task", command: "pi-{task}", args: []string{"{task}", "{system_prompt}"}, wantErr: "{task}"},
		{name: "duplicate system prompt", command: "pi", args: []string{"{task}", "{system_prompt}", "--prompt={system_prompt}"}, wantErr: "{system_prompt}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (Config{Command: tc.command, Args: tc.args}).Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("valid placeholders rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() error = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestDefaultConfigIsValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Command != "pi" || cfg.ParallelImplementation != nil {
		t.Fatalf("default config = %#v", cfg)
	}
}

func TestConfigRejectsUnsafeValues(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"empty command":               func(c *Config) { c.Command = "" },
		"NUL in an argument":          func(c *Config) { c.Args = append(c.Args, "bad\x00arg") },
		"relative state directory":    func(c *Config) { c.StateDir = "relative" },
		"empty check":                 func(c *Config) { c.PipelineChecks = [][]string{{}} },
		"check without an executable": func(c *Config) { c.PipelineChecks = [][]string{{"", "arg"}} },
		"NUL in a check":              func(c *Config) { c.PipelineChecks = [][]string{{"make", "bad\x00arg"}} },
		"too many parallel agents": func(c *Config) {
			c.ParallelImplementation = &ParallelImplementationConfig{Enabled: true, MaxConcurrency: maxParallelSubtasks + 1}
		},
	} {
		cfg := DefaultConfig()
		change(&cfg)
		if cfg.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestConfigAgentTimeout(t *testing.T) {
	for value, want := range map[string]time.Duration{"": time.Hour, "2m30s": 150 * time.Second, "soon": 0, "0s": 0, "-1s": 0} {
		cfg := DefaultConfig()
		cfg.AgentTimeout = value
		got, err := cfg.AgentTimeoutDuration()
		if got != want || (err == nil) != (want > 0) || (cfg.Validate() == nil) != (want > 0) {
			t.Errorf("agent timeout %q = %s, %v; want %s", value, got, err, want)
		}
	}
}

func TestLoadPromptKnowsOnlyTheStages(t *testing.T) {
	if got, err := LoadPrompt("requirements"); err != nil || !strings.Contains(got, "Do not implement") {
		t.Fatalf("requirements prompt = %q, %v", got, err)
	}
	for _, stage := range []string{"../../bad", "evaluate"} {
		if _, err := LoadPrompt(stage); err == nil || !strings.Contains(err.Error(), "unknown prompt stage") {
			t.Errorf("LoadPrompt(%q) error = %v, want unknown stage", stage, err)
		}
	}
}
