package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

// fakeClaude records its arguments, environment, and stdin, then prints reply.
func fakeClaude(t *testing.T, script string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	exe := filepath.Join(dir, "claude")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + log + ".args'\nenv > '" + log + ".env'\ncat > '" + log + ".stdin'\n" + script
	if err := os.WriteFile(exe, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe, log
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestThreadKeepsOneClaudeSessionAcrossJobs(t *testing.T) {
	exe, log := fakeClaude(t, `echo '{"type":"result","result":"Created hello.txt."}'`)
	state, work := t.TempDir(), t.TempDir()
	runner := Runner{Executable: exe, Model: "sonnet"}

	reply, err := runner.Run(context.Background(), harness.Task{WorkDir: work, StateDir: state, Prompt: "create hello.txt", ReplyLimit: 1024})
	if err != nil || reply.Text != "Created hello.txt." {
		t.Fatalf("first run = (%+v, %v)", reply, err)
	}
	first := strings.Split(read(t, log+".args"), "\n")
	if read(t, log+".stdin") != "create hello.txt" {
		t.Fatal("task did not reach Claude Code on stdin")
	}
	sessionID := argAfter(first, "--session-id")
	if sessionID == "" || argAfter(first, "--model") != "sonnet" {
		t.Fatalf("first run args = %q, want a new session and the chosen model", first)
	}

	if _, err := runner.Run(context.Background(), harness.Task{WorkDir: work, StateDir: state, Prompt: "what did you create?", ReplyLimit: 1024, Resume: true}); err != nil {
		t.Fatal(err)
	}
	second := strings.Split(read(t, log+".args"), "\n")
	if argAfter(second, "--resume") != sessionID || argAfter(second, "--session-id") != "" {
		t.Fatalf("follow-up args = %q, want --resume %s", second, sessionID)
	}
}

func TestResumeWithoutARetainedSessionFails(t *testing.T) {
	exe, _ := fakeClaude(t, "echo unreachable\n")
	_, err := Runner{Executable: exe}.Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64, Resume: true})
	if err == nil {
		t.Fatal("resume without a session file succeeded")
	}
	if !errors.Is(err, harness.ErrSessionUnavailable) {
		t.Fatalf("err=%v, want wrapped harness.ErrSessionUnavailable", err)
	}
}

func TestClaudeRunLeavesOutUnrelatedEnvironment(t *testing.T) {
	exe, log := fakeClaude(t, "echo ok\n")
	t.Setenv("FACTORY_UNRELATED_SECRET", "must-not-leak")
	t.Setenv("CLAUDE_CONFIG_DIR", "/private/claude")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token-value")
	if _, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64}); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	if strings.Contains(env, "must-not-leak") {
		t.Fatal("an unrelated environment variable reached Claude Code")
	}
	for _, want := range []string{"CLAUDE_CONFIG_DIR=/private/claude", "CLAUDE_CODE_OAUTH_TOKEN=token-value", "DISABLE_AUTOUPDATER=1"} {
		if !strings.Contains(env, want) {
			t.Errorf("environment is missing %s", want)
		}
	}
}

// The project's own .claude and .mcp.json never load: --setting-sources user is what leaves them out.
func TestTicketRunUsesTheOwnersSetupAndNothingElseDoes(t *testing.T) {
	exe, log := fakeClaude(t, `echo '{"type":"result","is_error":false,"result":"OK"}'`+"\n")
	runner := Runner{Executable: exe, Model: "sonnet"}
	work, state := t.TempDir(), t.TempDir()
	run := func(task harness.Task) func() error {
		task.WorkDir, task.StateDir, task.Prompt, task.ReplyLimit = work, state, "x", 64
		return func() error {
			_, err := runner.Run(context.Background(), task)
			return err
		}
	}
	for _, tc := range []struct {
		name  string
		call  func() error
		plain bool
	}{
		{"first run", run(harness.Task{}), false},
		{"resumed run", run(harness.Task{Resume: true}), false},
		{"text-only reply", run(harness.Task{TextOnly: true}), true},
		{"model check", func() error { return runner.Validate(context.Background(), Provider) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); err != nil {
				t.Fatal(err)
			}
			args := strings.Split(read(t, log+".args"), "\n")
			if argAfter(args, "--setting-sources") != "user" {
				t.Errorf("args = %q, want only the owner's settings", args)
			}
			for _, flag := range []string{"--strict-mcp-config", "--disable-slash-commands"} {
				if slices.Contains(args, flag) != tc.plain {
					t.Errorf("args = %q, want %s: %v", args, flag, tc.plain)
				}
			}
		})
	}
}

func TestFailedRunReportsNoClaudeOutput(t *testing.T) {
	exe, _ := fakeClaude(t, "echo PRIVATE-DIAGNOSTIC; exit 1\n")
	_, err := Runner{Executable: exe}.Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64})
	if err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("err = %v, want a fixed failure", err)
	}
}

func TestModelCheckReportsOnlyAFixedReason(t *testing.T) {
	cases := []struct {
		name, provider, script, want string
	}{
		{"passes", Provider, `echo '{"type":"result","is_error":false,"result":"OK"}'`, ""},
		{"other provider", "openai", "echo unreachable", harness.ReasonUnknownProvider},
		{"not signed in", Provider, `echo '{"type":"result","is_error":true,"result":"Not logged in · Please run /login"}'`, harness.ReasonCredentialsUnavailable},
		{"rejected key", Provider, `echo '{"is_error":true,"result":"Invalid API key · Fix external API key"}'`, harness.ReasonAuthenticationRejected},
		{"missing model", Provider, `echo 'API Error: 404 {"type":"error","error":{"type":"not_found_error","message":"model: nope"}}'; exit 1`, harness.ReasonModelUnavailable},
		{"unreachable", Provider, `echo 'API Error: Connection error.'; exit 1`, harness.ReasonProviderUnreachable},
		{"unrecognized", Provider, `echo 'PRIVATE-DIAGNOSTIC'; exit 1`, harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeClaude(t, tc.script+"\n")
			err := Runner{Executable: exe, Model: "sonnet"}.Validate(context.Background(), tc.provider)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want success", err)
				}
				return
			}
			var failure harness.ValidationError
			if !errors.As(err, &failure) || failure.Reason != tc.want {
				t.Fatalf("Validate = %v, want reason %s", err, tc.want)
			}
		})
	}
}

func TestCredentialsReadyAcceptsATokenKeyOrSignedInFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	if CredentialsReady(false) {
		t.Fatal("ready with no credentials")
	}
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if CredentialsReady(false) {
		t.Fatal("ready with an empty credentials file")
	}
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !CredentialsReady(false) {
		t.Fatal("not ready with a signed-in credentials file")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token")
	if !CredentialsReady(false) {
		t.Fatal("not ready with CLAUDE_CODE_OAUTH_TOKEN")
	}
}

func argAfter(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestSavedAPIKeyReplacesTheWorkersOwnCredentials(t *testing.T) {
	exe, log := fakeClaude(t, "echo ok\n")
	t.Setenv("CLAUDE_CONFIG_DIR", "/private/claude")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "worker-token")
	t.Setenv("ANTHROPIC_API_KEY", "worker-key")
	if _, err := (Runner{Executable: exe, APIKey: "saved-key"}).Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64}); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	if !strings.Contains(env, "ANTHROPIC_API_KEY=saved-key") || !strings.Contains(env, "CLAUDE_CONFIG_DIR=/private/claude") {
		t.Fatalf("environment = %s", env)
	}
	if strings.Contains(env, "worker-token") || strings.Contains(env, "worker-key") {
		t.Fatal("the Worker's own credentials reached Claude Code alongside the saved key")
	}
}

func TestModelCheckUsesTheSavedKeyAndFewRetries(t *testing.T) {
	exe, log := fakeClaude(t, `echo '{"type":"result","is_error":false,"result":"OK"}'`+"\n")
	t.Setenv("ANTHROPIC_API_KEY", "worker-key")
	if err := (Runner{Executable: exe, Model: "sonnet", APIKey: "saved-key"}).Validate(context.Background(), Provider); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	if !strings.Contains(env, "ANTHROPIC_API_KEY=saved-key") || strings.Contains(env, "worker-key") || !strings.Contains(env, "CLAUDE_CODE_MAX_RETRIES=2") {
		t.Fatalf("model check environment = %s", env)
	}
}

func TestExtraEnvironmentReachesRunAndModelCheckBehindClaudesOwn(t *testing.T) {
	exe, log := fakeClaude(t, `echo '{"type":"result","is_error":false,"result":"OK"}'`+"\n")
	runner := Runner{Executable: exe, Model: "sonnet", ExtraEnv: []string{"HTTPS_PROXY=http://factory:t@gw:8080", "CLAUDE_CODE_OAUTH_TOKEN=operator-login", "DISABLE_AUTOUPDATER=0"}}
	check := func(what string) {
		env := read(t, log+".env")
		for _, want := range []string{"HTTPS_PROXY=http://factory:t@gw:8080", "CLAUDE_CODE_OAUTH_TOKEN=operator-login", "DISABLE_AUTOUPDATER=1"} {
			if !strings.Contains(env, want) {
				t.Errorf("%s environment is missing %s:\n%s", what, want, env)
			}
		}
		if strings.Contains(env, "DISABLE_AUTOUPDATER=0") {
			t.Errorf("%s: extra environment replaced Claude Code's own:\n%s", what, env)
		}
	}
	if _, err := runner.Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64}); err != nil {
		t.Fatal(err)
	}
	check("run")
	if err := runner.Validate(context.Background(), Provider); err != nil {
		t.Fatal(err)
	}
	check("model check")
}

func TestTextOnlyRunHasNoToolsPermissionsOrSession(t *testing.T) {
	exe, log := fakeClaude(t, `echo '{"type":"result","is_error":false,"result":"Looks good.","usage":{"input_tokens":5}}'`+"\n")
	state := t.TempDir()
	var usage harness.UsageLog
	reply, err := Runner{Executable: exe}.Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: state, Prompt: "review", ReplyLimit: 1024, TextOnly: true, Usage: &usage, OnStep: func(step string) { t.Errorf("reported the step %q", step) }})
	if err != nil || reply.Text != "Looks good." || usage.Report() != nil {
		t.Fatalf("run = (%+v, %v)", reply, err)
	}
	args := strings.Split(read(t, log+".args"), "\n")
	if !slices.Contains(args, "--no-session-persistence") || !slices.Contains(args, "--tools") || argAfter(args, "--tools") != "" {
		t.Fatalf("args = %q, want no tools and no saved session", args)
	}
	if slices.Contains(args, "bypassPermissions") || argAfter(args, "--session-id") != "" {
		t.Fatalf("args = %q, want no permission bypass or session", args)
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Fatalf("state dir has %d files, want none", len(entries))
	}
}

// Without a chosen model the check leaves the choice to Claude Code, and one half of a choice is a mistake.
func TestCheckWithoutAModelUsesClaudesOwn(t *testing.T) {
	exe, log := fakeClaude(t, `echo '{"type":"result","is_error":false,"result":"OK"}'`+"\n")
	t.Setenv("ANTHROPIC_API_KEY", "made-up-key")
	if err := (Runner{Executable: exe}).Validate(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if args := read(t, log+".args"); strings.Contains(args, "--model") {
		t.Fatalf("args = %s", args)
	}
	if err := (Runner{Executable: exe, Model: "opus"}).Validate(context.Background(), ""); err == nil {
		t.Fatal("a model without a provider passed")
	}
}

func TestQuotaExhaustedClassification(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   string
	}{
		{"session limit", `echo '{"type":"result","is_error":true,"result":"You'\''ve hit your session limit · resets 3:45pm"}'`, harness.ReasonQuotaExhausted},
		{"weekly limit", `echo '{"type":"result","is_error":true,"result":"You'\''ve hit your weekly limit · resets Mon 12:00am"}'`, harness.ReasonQuotaExhausted},
		{"opus limit", `echo '{"type":"result","is_error":true,"result":"You'\''ve hit your Opus limit · resets 3:45pm"}'`, harness.ReasonQuotaExhausted},
		{"monthly spend limit", `echo '{"type":"result","is_error":true,"result":"You'\''ve hit your monthly spend limit · raise it at https://claude.ai/settings/usage?from=cc_cli_limit_message"}'`, harness.ReasonQuotaExhausted},
		{"gateway spend limit with UTC reset", `echo '{"type":"result","is_error":true,"result":"spend limit reached (daily; resets 2026-08-09 00:00 UTC)"}'`, harness.ReasonQuotaExhausted},
		{"group budget", `echo '{"type":"result","is_error":true,"result":"This request exceeds your group'\''s budget. Ask your organization'\''s admins to raise it, or try again after it resets on November 1 at 00:00 UTC."}'`, harness.ReasonQuotaExhausted},
		{"credit balance too low", `echo '{"type":"result","is_error":true,"result":"Credit balance is too low"}'`, harness.ReasonQuotaExhausted},
		{"usage credits ran out", `echo '{"type":"result","is_error":true,"result":"Usage credits ran out before the response was finished."}'`, harness.ReasonQuotaExhausted},
		{"transient 429 rejected", `echo 'API Error: Request rejected (429) · this may be a temporary capacity issue.'; exit 1`, harness.ReasonUnknown},
		{"transient server throttle", `echo 'Server is temporarily limiting requests'; exit 1`, harness.ReasonUnknown},
		{"overloaded 529", `echo 'API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}'; exit 1`, harness.ReasonUnknown},
		{"short rpm rate limit", `echo 'API Error: 429 {"type":"error","error":{"type":"rate_limit_error","message":"Too many requests, try again in 5s"}}'; exit 1`, harness.ReasonUnknown},
		{"per-minute quota", `echo '{"type":"result","is_error":true,"result":"API Error: 429 Quota exceeded for requests per minute. Retry in 15s"}'`, harness.ReasonUnknown},
		{"entitlement check not quota", `echo '{"type":"result","is_error":true,"result":"API Error: Usage credits required for 1M context"}'`, harness.ReasonUnknown},
		{"spend limit unavailable", `echo '{"type":"result","is_error":true,"result":"spend limit unavailable"}'`, harness.ReasonUnknown},
		{"answer mentions quota and limit", `echo '{"type":"result","is_error":false,"result":"The README mentions quota and You'\''ve hit your session limit"}'; exit 1`, harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeClaude(t, tc.script+"\n")
			err := Runner{Executable: exe, Model: "sonnet"}.Validate(context.Background(), Provider)
			var failure harness.ValidationError
			if !errors.As(err, &failure) || failure.Reason != tc.want {
				t.Fatalf("Validate = %v, want reason %s", err, tc.want)
			}
		})
	}
}

func TestRunReportsOnlyAUsedUpPlan(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		want         error
	}{
		{"error result", `echo '{"type":"result","is_error":true,"result":"You'\''ve hit your session limit · resets 3:45pm"}'; exit 1`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"error result with status 0", `echo '{"type":"result","is_error":true,"result":"Credit balance is too low"}'; exit 0`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"rejected by the rate limit", `echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}'; echo '{"type":"result","is_error":true,"result":"You have used your plan'\''s limit"}'; exit 1`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"rejected but paid as extra use", `echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","isUsingOverage":true}}'; echo '{"type":"result","is_error":true,"result":"You have used your plan'\''s limit"}'; exit 1`, errors.New("Claude Code did not complete successfully")},
		{"rejected, then a refused sign-in", `echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}'; echo '{"type":"result","is_error":true,"result":"API Error: 401 authentication_error"}'; exit 1`, errors.New("Claude Code did not complete successfully")},
		{"rejected, then a server error", `echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}'; echo '{"type":"result","is_error":true,"result":"API Error: 500 Internal server error"}'; exit 1`, errors.New("Claude Code did not complete successfully")},
		{"rejected, then a per-minute limit", `echo '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}'; echo '{"type":"result","is_error":true,"result":"API Error: 429 rate_limit_error: requests per minute exceeded the limit, retry in 15s"}'; exit 1`, errors.New("Claude Code did not complete successfully")},
		{"rejected sign-in", `echo '{"type":"result","is_error":true,"result":"API Error: 401 authentication_error"}'; exit 1`, errors.New("Claude Code did not complete successfully")},
		{"answer", `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"Usage limit reached"}]}}'; echo '{"type":"result","is_error":false,"result":"Usage limit reached"}'; exit 1`, errors.New("Claude Code did not complete successfully")},
		{"tool output", `echo '{"type":"user","message":{"content":[{"type":"tool_result","content":"Usage limit reached"}]}}'; echo 'Usage limit reached' >&2; exit 1`, errors.New("Claude Code did not complete successfully")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeClaude(t, tc.script+"\n")
			for _, textOnly := range []bool{false, true} {
				_, err := Runner{Executable: exe}.Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 64, TextOnly: textOnly})
				if err == nil || err.Error() != tc.want.Error() {
					t.Fatalf("Run (text only: %v) = %v, want %v", textOnly, err, tc.want)
				}
			}
		})
	}
}
