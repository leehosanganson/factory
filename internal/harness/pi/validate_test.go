package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func TestValidationHasNoToolsOrSessionAndUsesSelectedModel(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/probe-args\"\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	if err := (Runner{Executable: exe, Provider: "local", Model: "safe-model"}).Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "probe-args"))
	args := string(data)
	for _, flag := range []string{"--no-tools", "--no-session", "--no-extensions", "--no-skills", "--no-mcp", "--no-prompt-templates", "--provider\nlocal", "--model\nsafe-model"} {
		if !strings.Contains(args, flag) {
			t.Fatalf("missing %s: %s", flag, args)
		}
	}
}

func TestExtraEnvironmentReachesRunAndModelCheckBehindPisOwn(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	envLog := filepath.Join(dir, "env")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nenv > '"+envLog+"'\nprintf OK\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(dir, "agent"))
	runner := Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-4-5", ExtraEnv: []string{"HTTPS_PROXY=http://factory:t@gw:8080", "PI_CODING_AGENT_DIR=/elsewhere"}}
	check := func(what string) {
		data, _ := os.ReadFile(envLog)
		env := string(data)
		for _, want := range []string{"HTTPS_PROXY=http://factory:t@gw:8080", "PI_CODING_AGENT_DIR=" + filepath.Join(dir, "agent")} {
			if !strings.Contains(env, want) {
				t.Errorf("%s environment is missing %s:\n%s", what, want, env)
			}
		}
		if strings.Contains(env, "/elsewhere") {
			t.Errorf("%s: extra environment replaced Pi's own:\n%s", what, env)
		}
	}
	if _, err := runner.Run(context.Background(), harness.Task{WorkDir: dir, StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64}); err != nil {
		t.Fatal(err)
	}
	check("run")
	if err := runner.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	check("model check")
}

// Without a chosen model the check leaves the choice to Pi. Its default can come from an extension, so those load.
func TestCheckWithoutAModelUsesPisOwn(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+dir+"/args'\necho OK\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (Runner{Executable: exe}).Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, flag := range []string{"--provider", "--model", "--thinking", "--no-extensions"} {
		if strings.Contains(string(data), flag) {
			t.Errorf("%s in %s", flag, data)
		}
	}
	if !strings.Contains(string(data), "--no-tools") {
		t.Errorf("tools are not off: %s", data)
	}
	if err := (Runner{Executable: exe, Provider: "local"}).Validate(context.Background()); err == nil {
		t.Error("a provider without a model passed")
	}
}

func TestValidateSeparatesStderrErrorsFromStdoutAnswers(t *testing.T) {
	t.Run("stderr quota error classifies as quota_exhausted", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "pi")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\necho 'You have hit your ChatGPT usage limit (plus plan). Try again in ~120 min.' >&2\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		err := (Runner{Executable: exe}).Validate(context.Background())
		var failure harness.ValidationError
		if !errors.As(err, &failure) || failure.Reason != harness.ReasonQuotaExhausted {
			t.Fatalf("Validate = %#v, want quota_exhausted", err)
		}
	})
	t.Run("stdout answer mentioning quota is ignored", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "pi")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\necho 'You have hit your ChatGPT usage limit (plus plan).' \nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		err := (Runner{Executable: exe}).Validate(context.Background())
		var failure harness.ValidationError
		if !errors.As(err, &failure) || failure.Reason != harness.ReasonUnknown {
			t.Fatalf("Validate = %#v, want unknown", err)
		}
	})
}
