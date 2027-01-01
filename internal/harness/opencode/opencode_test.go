package opencode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
)

const sessionID = "ses_4f2a9c1b7d3e5f60a8b2"

// fakeOpenCode records its arguments and environment, then runs script.
func fakeOpenCode(t *testing.T, script string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	exe := filepath.Join(dir, "opencode")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + log + ".args'\nenv > '" + log + ".env'\ncat > '" + log + ".stdin'\n" + script
	if err := os.WriteFile(exe, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe, log
}

// startedSession prints the first event of `opencode run --format json`, which carries the session ID.
const startedSession = `printf '%s\n' '{"type":"step_start","sessionID":"` + sessionID + `","part":{"type":"step-start"}}'` + "\n"

// replyEvent prints one text event, as `opencode run --format json` does.
func replyEvent(text string) string {
	return `printf '%s\n' '{"type":"text","sessionID":"` + sessionID + `","part":{"type":"text","text":"` + text + `"}}'` + "\n"
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func task(work, state, prompt string, resume bool) harness.Task {
	return harness.Task{WorkDir: work, StateDir: state, Prompt: prompt, ReplyLimit: 1024, Resume: resume}
}

func TestThreadKeepsOneOpenCodeSessionAcrossJobs(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("Created hello.txt.")+"exit 0\n")
	state, work := t.TempDir(), t.TempDir()
	runner := Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}

	reply, err := runner.Run(context.Background(), task(work, state, "create hello.txt", false))
	if err != nil || reply.Text != "Created hello.txt." || reply.Truncated {
		t.Fatalf("first run = (%+v, %v)", reply, err)
	}
	want := []string{"run", "--format", "json", "--auto", "--model", "anthropic/claude-sonnet-5"}
	if first := argLines(t, log); !slices.Equal(first, want) {
		t.Fatalf("first run args = %q, want %q (the message goes on stdin)", first, want)
	}
	if read(t, log+".stdin") != "create hello.txt" {
		t.Fatal("task did not reach OpenCode on stdin")
	}
	if got := read(t, filepath.Join(state, sessionFile)); strings.TrimSpace(got) != sessionID {
		t.Fatalf("stored session = %q, want %s", got, sessionID)
	}

	if _, err := runner.Run(context.Background(), task(work, state, "what did you create?", true)); err != nil {
		t.Fatal(err)
	}
	second := argLines(t, log)
	if argAfter(second, "--session") != sessionID || second[len(second)-1] != sessionID {
		t.Fatalf("follow-up args = %q, want --session %s", second, sessionID)
	}
	if read(t, log+".stdin") != "what did you create?" {
		t.Fatal("follow-up task did not reach OpenCode on stdin")
	}
}

// A prompt starting with "-" must never be read as a flag, and it is not an argument at all.
func TestPromptIsSentOnStdinNotAsAnArgument(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	if _, err := (Runner{Executable: exe, Provider: "openai", Model: "gpt-5.6-sol"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "--auto --model evil", false)); err != nil {
		t.Fatal(err)
	}
	for _, arg := range argLines(t, log) {
		if strings.Contains(arg, "evil") {
			t.Fatalf("the prompt was passed as an argument: %q", argLines(t, log))
		}
	}
	if read(t, log+".stdin") != "--auto --model evil" {
		t.Fatal("the prompt did not reach stdin")
	}
}

// Prompts can be up to 262144 characters. Argv cannot carry a single argument that large on Linux,
// so the whole prompt must arrive on stdin, unchanged.
func TestLargePromptGoesToStdin(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	prompt := strings.Repeat("a", 262144-len("END")) + "END"
	if _, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", APIKey: "key"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), prompt, false)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, log+".stdin"); got != prompt {
		t.Fatalf("stdin carried %d bytes, want the whole %d-byte prompt", len(got), len(prompt))
	}
	for _, arg := range argLines(t, log) {
		if len(arg) > 1024 {
			t.Fatalf("an argument carries the prompt: %d bytes", len(arg))
		}
	}
}

// argLines returns the arguments the fake recorded, one per line.
func argLines(t *testing.T, log string) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(read(t, log+".args"), "\n"), "\n")
}

func argAfter(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestResumeWithoutARetainedSessionFails(t *testing.T) {
	exe, _ := fakeOpenCode(t, "echo unreachable\n")
	_, err := Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", true))
	if err == nil {
		t.Fatal("resume without a session file succeeded")
	}
	if !errors.Is(err, harness.ErrSessionUnavailable) {
		t.Fatalf("err=%v, want wrapped harness.ErrSessionUnavailable", err)
	}
}

func TestNonZeroExitReportsNoOpenCodeOutput(t *testing.T) {
	exe, _ := fakeOpenCode(t, startedSession+"echo PRIVATE-DIAGNOSTIC; exit 1\n")
	_, err := Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false))
	if err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("err = %v, want a fixed failure", err)
	}
}

func TestErrorEventFailsTheTurnButKeepsTheSessionForResume(t *testing.T) {
	exe, _ := fakeOpenCode(t, startedSession+`printf '%s\n' '{"type":"error","sessionID":"`+sessionID+`","error":{"name":"UnknownError"}}'`+"\nexit 0\n")
	state := t.TempDir()
	if _, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}).Run(context.Background(), task(t.TempDir(), state, "x", false)); err == nil {
		t.Fatal("an error event reported success")
	}
	if got := read(t, filepath.Join(state, sessionFile)); strings.TrimSpace(got) != sessionID {
		t.Fatalf("stored session = %q after a failed turn, want %s", got, sessionID)
	}
}

func TestReplyIsTheLastTextEventAndIsTruncated(t *testing.T) {
	exe, _ := fakeOpenCode(t, startedSession+replyEvent("first")+replyEvent("0123456789")+"exit 0\n")
	reply, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}).Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 4})
	if err != nil || reply.Text != "0123" || !reply.Truncated {
		t.Fatalf("reply = (%+v, %v), want the last text cut to 4 bytes", reply, err)
	}
}

func TestEmptyReplyFails(t *testing.T) {
	exe, _ := fakeOpenCode(t, startedSession+"exit 0\n")
	if _, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("a run with no text reported success")
	}
}

// Each case must be refused before OpenCode starts, from Run and Validate.
func TestInvalidProviderOrModelIsRefusedBeforeRunning(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	for _, bad := range []Runner{
		{Executable: exe, Provider: "xai", Model: "claude-sonnet-5", APIKey: "key"},
		{Executable: exe, Provider: "anthropic", Model: "--dangerously-do-something", APIKey: "key"},
		{Executable: exe, Provider: "anthropic", Model: "", APIKey: "key"},
	} {
		if _, err := bad.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
			t.Fatalf("Run accepted %+v", bad)
		}
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("OpenCode ran with a refused provider or model")
	}
}

// Each case would let a base URL escape its one config field, so every one must be refused.
func TestBaseURLWithBackslashNewlineOrControlCharacterIsRefused(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	for _, bad := range []string{`http://127.0.0.1:8080\\evil`, "http://127.0.0.1:8080/v1\nexit", "http://127.0.0.1:8080/\x01v1", "http://127.0.0.1:8080/v1\x7f", `http://127.0.0.1:8080/"v1`} {
		if _, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", BaseURL: bad, APIKey: "key"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
			t.Fatalf("Run accepted base URL %q", bad)
		}
		if err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", BaseURL: bad, APIKey: "key"}).Validate(context.Background(), "anthropic"); err == nil {
			t.Fatalf("Validate accepted base URL %q", bad)
		}
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("OpenCode ran with a refused base URL")
	}
}

func TestBaseURLIsPassedAsInlineProviderConfig(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	if _, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", BaseURL: "http://model:8080/v1", APIKey: "key"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	want := `OPENCODE_CONFIG_CONTENT={"$schema":"https://opencode.ai/config.json","provider":{"anthropic":{"options":{"baseURL":"http://model:8080/v1"}}}}`
	if !strings.Contains(env, want) {
		t.Fatalf("env does not carry the base URL config %s", want)
	}
}

func TestOpenCodeRunsWithOnlyTheSavedKeyForItsProvider(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	t.Setenv("ANTHROPIC_API_KEY", "worker-key")
	t.Setenv("OPENAI_API_KEY", "other-provider-key")
	state := t.TempDir()
	if _, err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", APIKey: "saved-key"}).Run(context.Background(), task(t.TempDir(), state, "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	for _, want := range []string{"ANTHROPIC_API_KEY=saved-key", "HOME=" + filepath.Join(state, homeDir), "OPENCODE_DISABLE_PROJECT_CONFIG=1"} {
		if !strings.Contains(env, want) {
			t.Fatalf("env lacks %q", want)
		}
	}
	if strings.Contains(env, "worker-key") || strings.Contains(env, "other-provider-key") || strings.Contains(env, "OPENAI_API_KEY=") {
		t.Fatalf("env carries a key it should not: %s", env)
	}
}

func TestOpenAIRunUsesItsOwnKeyVariable(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("ok")+"exit 0\n")
	t.Setenv("OPENAI_API_KEY", "worker-openai")
	if _, err := (Runner{Executable: exe, Provider: "openai", Model: "gpt-5.6-sol", APIKey: "saved-openai"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	if !strings.Contains(env, "OPENAI_API_KEY=saved-openai") || strings.Contains(env, "worker-openai") || strings.Contains(env, "ANTHROPIC_API_KEY=") {
		t.Fatalf("env = %s", env)
	}
}

func TestCredentialsReadyNeedsAKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	if CredentialsReady() {
		t.Fatal("ready with no key")
	}
	t.Setenv("OPENAI_API_KEY", "key")
	if !CredentialsReady() {
		t.Fatal("not ready with OPENAI_API_KEY")
	}
}

func TestValidateReportsOnlyAFixedReason(t *testing.T) {
	cases := []struct {
		name   string
		script string
		key    string
		reason string
	}{
		{"accepted", replyEvent("OK") + "exit 0\n", "key", ""},
		{"no key", "exit 0\n", "", harness.ReasonCredentialsUnavailable},
		{"rejected key", "echo 'PRIVATE authentication_error 401'\nexit 1\n", "key", harness.ReasonAuthenticationRejected},
		{"missing model", "echo 'Model not found: anthropic/claude-sonnet-5'\nexit 1\n", "key", harness.ReasonModelUnavailable},
		{"unreachable", "echo 'Unable to connect to the provider'\nexit 1\n", "key", harness.ReasonProviderUnreachable},
		{"unknown", "echo 'PRIVATE odd failure'\nexit 1\n", "key", harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeOpenCode(t, tc.script)
			t.Setenv("ANTHROPIC_API_KEY", "")
			err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", APIKey: tc.key}).Validate(context.Background(), "anthropic")
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want success", err)
				}
				return
			}
			verr, ok := err.(harness.ValidationError)
			if !ok || verr.Reason != tc.reason {
				t.Fatalf("Validate = %v, want reason %s", err, tc.reason)
			}
			if strings.Contains(verr.Error(), "PRIVATE") {
				t.Fatal("validation error carried OpenCode output")
			}
		})
	}
}

func TestValidateRefusesAnUnknownProvider(t *testing.T) {
	exe, _ := fakeOpenCode(t, "exit 0\n")
	err := (Runner{Executable: exe, Provider: "xai", Model: "claude-sonnet-5", APIKey: "key"}).Validate(context.Background(), "xai")
	if verr, ok := err.(harness.ValidationError); !ok || verr.Reason != harness.ReasonUnknownProvider {
		t.Fatalf("Validate = %v, want unknown_provider", err)
	}
}

func TestOpenCodeTimeoutIsReportedAsATimeout(t *testing.T) {
	exe, _ := fakeOpenCode(t, "sleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", APIKey: "key"}).Validate(ctx, "anthropic")
	if verr, ok := err.(harness.ValidationError); !ok || verr.Reason != harness.ReasonTimeout {
		t.Fatalf("Validate = %v, want a timeout validation error", err)
	}
}

func TestCancelKillsTheWholeProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	exe, _ := fakeOpenCode(t, startedSession+"sleep 300 & echo $! > '"+pidFile+"'\nwait\n")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, _ = (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", APIKey: "key"}).Run(ctx, task(t.TempDir(), t.TempDir(), "x", false))
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for _, c := range strings.TrimSpace(string(data)) {
		pid = pid*10 + int(c-'0')
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("background child survived cancellation")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestExtraEnvironmentReachesRunAndModelCheckBehindOpenCodesOwn(t *testing.T) {
	exe, log := fakeOpenCode(t, startedSession+replyEvent("OK")+"exit 0\n")
	// In a sandbox the login is in OpenCode's caller's environment too.
	t.Setenv("ANTHROPIC_API_KEY", "operator-login")
	runner := Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-4-5", ExtraEnv: []string{"HTTPS_PROXY=http://factory:t@gw:8080", "ANTHROPIC_API_KEY=operator-login", "OPENCODE_DISABLE_AUTOUPDATE=0"}}
	check := func(what string) {
		env := read(t, log+".env")
		for _, want := range []string{"HTTPS_PROXY=http://factory:t@gw:8080", "ANTHROPIC_API_KEY=operator-login", "OPENCODE_DISABLE_AUTOUPDATE=1"} {
			if !strings.Contains(env, want) {
				t.Errorf("%s environment is missing %s:\n%s", what, want, env)
			}
		}
		if strings.Contains(env, "OPENCODE_DISABLE_AUTOUPDATE=0") {
			t.Errorf("%s: extra environment replaced OpenCode's own:\n%s", what, env)
		}
	}
	if _, err := runner.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	check("run")
	if err := runner.Validate(context.Background(), "anthropic"); err != nil {
		t.Fatal(err)
	}
	check("model check")
}

func TestQuotaExhaustedClassification(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   string
	}{
		{"free usage limit", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"type":"provider.free-limit","message":"Free usage limit reached. Connect a provider or subscribe to OpenCode Go to keep going, or switch models."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"opencode go weekly limit", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"type":"provider.go-limit","message":"OpenCode Go weekly usage limit reached. Switch to a free model, or turn on Extra Usage on the Go page in OpenCode Console to keep going."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"workspace budget limit", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"type":"provider.budget-limit","message":"Workspace usage limit reached. Model use is paused until the limit resets."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"chatgpt limit", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"type":"provider.chatgpt-limit","message":"ChatGPT usage limit reached. Check ChatGPT Settings → Usage for details."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"insufficient_quota", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 insufficient_quota"}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"contract spend limit", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 contract_spend_limit_reached"}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"credit balance too low", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"Credit balance is too low"}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"per-minute quota", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 Quota exceeded for requests per minute. Retry in 15s"}}'; exit 1`, harness.ReasonUnknown},
		{"model outside the plan", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 Quota exceeded for metric: generate_content_free_tier_requests, limit: 0"}}'; exit 1`, harness.ReasonUnknown},
		{"model outside the plan", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 usage_not_included"}}'; exit 1`, harness.ReasonUnknown},
		{"short 429 rate limit", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 Too Many Requests. Please try again in 5s."}}'; exit 1`, harness.ReasonUnknown},
		{"overloaded 529", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"529 overloaded_error: Overloaded"}}'; exit 1`, harness.ReasonUnknown},
		{"per-minute token_quota_exceeded", `printf '%s\n' '{"type":"error","sessionID":"` + sessionID + `","error":{"message":"429 token_quota_exceeded: per-minute rate limit"}}'; exit 1`, harness.ReasonUnknown},
		{"text event mentioning quota is ignored", replyEvent("The repo README mentions insufficient_quota and Free usage limit reached.") + `exit 1`, harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeOpenCode(t, tc.script+"\n")
			err := (Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5", APIKey: "key"}).Validate(context.Background(), "anthropic")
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
		{"error event", startedSession + `echo '{"type":"error","error":{"name":"APIError","data":{"message":"Free usage limit reached."}}}'; exit 1`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"error event with status 0", startedSession + `echo '{"type":"error","error":{"name":"APIError","data":{"message":"insufficient_quota","statusCode":429}}}'; exit 0`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"rejected key", startedSession + `echo '{"type":"error","error":{"name":"APIError","data":{"message":"invalid x-api-key","statusCode":401}}}'; exit 1`, errors.New("OpenCode did not complete successfully")},
		{"rejected key with status 0", startedSession + `echo '{"type":"error","error":{"name":"APIError","data":{"message":"invalid x-api-key","statusCode":401}}}'; exit 0`, errors.New("OpenCode reported an error")},
		{"answer", startedSession + replyEvent("Free usage limit reached") + "exit 1", errors.New("OpenCode did not complete successfully")},
		{"tool output", startedSession + `echo '{"type":"tool_use","part":{"type":"tool","state":{"status":"error","error":"insufficient_quota"}}}'; exit 1`, errors.New("OpenCode did not complete successfully")},
		{"stderr", startedSession + `echo 'insufficient_quota' >&2; exit 1`, errors.New("OpenCode did not complete successfully")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeOpenCode(t, tc.script+"\n")
			_, err := Runner{Executable: exe, Provider: "anthropic", Model: "claude-sonnet-5"}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false))
			if err == nil || err.Error() != tc.want.Error() {
				t.Fatalf("Run = %v, want %v", err, tc.want)
			}
		})
	}
}
