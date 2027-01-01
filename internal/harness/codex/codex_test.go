package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
)

const sessionID = "01a25aac-3911-71a3-b50a-020a3176eb36"

// fakeCodex records its arguments, environment, and stdin, then runs script.
func fakeCodex(t *testing.T, script string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	exe := filepath.Join(dir, "codex")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + log + ".args'\nenv > '" + log + ".env'\ncat > '" + log + ".stdin'\n" + script
	if err := os.WriteFile(exe, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe, log
}

// startedThread prints the thread.started event that `codex exec --json` prints first.
const startedThread = `printf '%s\n' '{"type":"thread.started","thread_id":"` + sessionID + `"}'` + "\n"

// replyWith writes text to the file named by the -o argument, as Codex does.
func replyWith(text string) string {
	return `last=""; prev=""; for a in "$@"; do if [ "$prev" = "-o" ]; then last="$a"; fi; prev="$a"; done` + "\n" +
		`printf '%s' '` + text + `' > "$last"` + "\n"
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func argAfter(args []string, flag string) string {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func task(work, state, prompt string, resume bool) harness.Task {
	return harness.Task{WorkDir: work, StateDir: state, Prompt: prompt, ReplyLimit: 1024, Resume: resume}
}

func TestThreadKeepsOneCodexSessionAcrossJobs(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("Created hello.txt.")+"exit 0\n")
	state, work := t.TempDir(), t.TempDir()
	runner := Runner{Executable: exe, Model: "gpt-6.2-sol"}

	reply, err := runner.Run(context.Background(), task(work, state, "create hello.txt", false))
	if err != nil || reply.Text != "Created hello.txt." || reply.Truncated {
		t.Fatalf("first run = (%+v, %v)", reply, err)
	}
	first := strings.Split(read(t, log+".args"), "\n")
	if read(t, log+".stdin") != "create hello.txt" {
		t.Fatal("task did not reach Codex on stdin")
	}
	if first[0] != "exec" || argAfter(first, "-m") != "gpt-6.2-sol" || first[len(first)-2] != "-" {
		t.Fatalf("first run args = %q, want exec, the model, and the prompt on stdin", first)
	}
	if got := read(t, filepath.Join(state, sessionFile)); strings.TrimSpace(got) != sessionID {
		t.Fatalf("stored session = %q, want %s", got, sessionID)
	}

	if _, err := runner.Run(context.Background(), task(work, state, "what did you create?", true)); err != nil {
		t.Fatal(err)
	}
	second := strings.Split(read(t, log+".args"), "\n")
	if second[0] != "exec" || second[1] != "resume" || second[2] != sessionID {
		t.Fatalf("follow-up args = %q, want exec resume %s", second, sessionID)
	}
	if read(t, log+".stdin") != "what did you create?" {
		t.Fatal("follow-up task did not reach Codex on stdin")
	}
}

func TestResumeWithoutARetainedSessionFails(t *testing.T) {
	exe, _ := fakeCodex(t, "echo unreachable\n")
	_, err := Runner{Executable: exe}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", true))
	if err == nil {
		t.Fatal("resume without a session file succeeded")
	}
	if !errors.Is(err, harness.ErrSessionUnavailable) {
		t.Fatalf("err=%v, want wrapped harness.ErrSessionUnavailable", err)
	}
}

func TestNonZeroExitReportsNoCodexOutput(t *testing.T) {
	exe, _ := fakeCodex(t, startedThread+"echo PRIVATE-DIAGNOSTIC; exit 1\n")
	_, err := Runner{Executable: exe}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false))
	if err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("err = %v, want a fixed failure", err)
	}
}

func TestFailedTurnKeepsTheSessionForResume(t *testing.T) {
	exe, _ := fakeCodex(t, startedThread+"exit 1\n")
	state := t.TempDir()
	if _, err := (Runner{Executable: exe}).Run(context.Background(), task(t.TempDir(), state, "x", false)); err == nil {
		t.Fatal("failed turn reported success")
	}
	if got := read(t, filepath.Join(state, sessionFile)); strings.TrimSpace(got) != sessionID {
		t.Fatalf("stored session = %q after a failed turn, want %s", got, sessionID)
	}
}

func TestEmptyReplyFails(t *testing.T) {
	exe, _ := fakeCodex(t, startedThread+"exit 0\n")
	if _, err := (Runner{Executable: exe}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("an empty reply succeeded")
	}
}

func TestMissingSessionIDFailsTheFirstRun(t *testing.T) {
	exe, _ := fakeCodex(t, replyWith("hello")+"exit 0\n")
	if _, err := (Runner{Executable: exe}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("a run without a reported session succeeded")
	}
}

func TestReplyIsBoundedToTheReplyLimit(t *testing.T) {
	exe, _ := fakeCodex(t, startedThread+replyWith("0123456789")+"exit 0\n")
	reply, err := (Runner{Executable: exe}).Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 4})
	if err != nil || reply.Text != "0123" || !reply.Truncated {
		t.Fatalf("reply = (%+v, %v), want 4 bytes and truncated", reply, err)
	}
}

func TestReplyFileThatIsALinkOutOfTheStateIsNotRead(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("HOST-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, _ := fakeCodex(t, startedThread+replyWith("ok")+`rm "$last" && ln -s '`+secret+`' "$last"`+"\n")
	reply, err := Runner{Executable: exe}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "p", false))
	if err == nil || strings.Contains(reply.Text, "HOST-SECRET") {
		t.Fatalf("reply = %q, %v, want an error", reply.Text, err)
	}
}

func TestCancelKillsTheProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	exe, _ := fakeCodex(t, startedThread+"sleep 300 & echo $! > '"+pidFile+"'\nwait\n")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := (Runner{Executable: exe}).Run(ctx, task(t.TempDir(), t.TempDir(), "x", false))
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(10 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidFile); err == nil {
			if n, err := parsePID(string(data)); err == nil {
				pid = n
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the stub never started its child")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run after cancel = %v, want context.Canceled", err)
	}
	if processAlive(pid) {
		t.Fatal("the child process survived cancellation")
	}
}

func TestCodexRunsIsolatedWithOnlyItsWhitelistedEnvironment(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("ok")+"exit 0\n")
	t.Setenv("FACTORY_UNRELATED_SECRET", "must-not-leak")
	t.Setenv("OPENAI_API_KEY", "stray-openai-key")
	t.Setenv("OPENAI_BASE_URL", "https://stray.example")
	t.Setenv("CODEX_API_KEY", "worker-key")
	state := t.TempDir()
	if _, err := (Runner{Executable: exe, BaseURL: "http://127.0.0.1:8080/v1"}).Run(context.Background(), task(t.TempDir(), state, "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	for _, leak := range []string{"must-not-leak", "stray-openai-key", "stray.example"} {
		if strings.Contains(env, leak) {
			t.Fatalf("environment leaked %q: %s", leak, env)
		}
	}
	for _, want := range []string{"CODEX_API_KEY=worker-key", "CODEX_HOME=" + filepath.Join(state, homeDir)} {
		if !strings.Contains(env, want) {
			t.Errorf("environment is missing %s", want)
		}
	}
	args := read(t, log+".args")
	for _, want := range []string{"check_for_update_on_startup=false", "analytics.enabled=false", `otel.exporter="none"`, `openai_base_url="http://127.0.0.1:8080/v1"`, "--dangerously-bypass-approvals-and-sandbox"} {
		if !strings.Contains(args, want) {
			t.Errorf("args are missing %q", want)
		}
	}
}

// The model gateway carries no websockets, and Codex's built-in OpenAI
// provider tries a websocket first and does not fall back. HTTPOnly points
// Codex at BaseURL through a provider of its own that streams over HTTP.
func TestHTTPOnlyRunsCodexThroughAProviderWithoutWebsockets(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("ok")+"exit 0\n")
	runner := Runner{Executable: exe, APIKey: "gateway-token", BaseURL: "http://model-gateway:8080/openai/v1", HTTPOnly: true}
	if _, err := runner.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	args := read(t, log+".args")
	for _, want := range []string{"model_provider=factory", `base_url="http://model-gateway:8080/openai/v1"`, `env_key="CODEX_API_KEY"`, `wire_api="responses"`, "supports_websockets=false"} {
		if !strings.Contains(args, want) {
			t.Errorf("args are missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "openai_base_url") {
		t.Errorf("args still point the built-in provider at the gateway:\n%s", args)
	}
	if env := read(t, log+".env"); !strings.Contains(env, "CODEX_API_KEY=gateway-token") {
		t.Errorf("environment = %s", env)
	}
}

func TestSavedAPIKeyReplacesTheWorkersOwnKey(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("ok")+"exit 0\n")
	t.Setenv("CODEX_API_KEY", "worker-key")
	if _, err := (Runner{Executable: exe, APIKey: "saved-key"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	if !strings.Contains(env, "CODEX_API_KEY=saved-key") || strings.Contains(env, "worker-key") {
		t.Fatalf("environment = %s", env)
	}
}

func TestInvalidBaseURLIsRefusedBeforeRunning(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("ok")+"exit 0\n")
	for _, bad := range []string{"ftp://example.com/v1", "http://", `https://x" -c evil=1`, "not a url"} {
		if _, err := (Runner{Executable: exe, BaseURL: bad}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
			t.Fatalf("base URL %q was accepted", bad)
		}
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Codex ran with an invalid base URL")
	}
}

// Each case would let a base URL escape its single -c override, or break the
// argument, so every one must be refused before Codex starts, from Run and Validate.
func TestBaseURLWithBackslashNewlineOrControlCharacterIsRefused(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("ok")+"exit 0\n")
	for _, bad := range []string{`http://127.0.0.1:8080\\evil`, "http://127.0.0.1:8080/v1\nexit", "http://127.0.0.1:8080/\x01v1", "http://127.0.0.1:8080/v1\x7f"} {
		if _, err := (Runner{Executable: exe, BaseURL: bad, APIKey: "key"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
			t.Fatalf("Run accepted base URL %q", bad)
		}
		if err := (Runner{Executable: exe, Model: "gpt-6.2-sol", BaseURL: bad, APIKey: "key"}).Validate(context.Background(), Provider); err == nil {
			t.Fatalf("Validate accepted base URL %q", bad)
		}
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Codex ran with a refused base URL")
	}
}

func TestModelThatLooksLikeAFlagIsRefusedBeforeRunning(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("ok")+"exit 0\n")
	if _, err := (Runner{Executable: exe, Model: "--dangerously-do-something", APIKey: "key"}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("a model that looks like a flag was accepted")
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Codex ran with a refused model")
	}
}

func TestCredentialsReadyNeedsAKey(t *testing.T) {
	t.Setenv("CODEX_API_KEY", "")
	if CredentialsReady() {
		t.Fatal("ready with no key")
	}
	t.Setenv("CODEX_API_KEY", "key")
	if !CredentialsReady() {
		t.Fatal("not ready with CODEX_API_KEY")
	}
}

func TestModelCheckPassesOnAnOKReply(t *testing.T) {
	exe, log := fakeCodex(t, replyWith("OK")+"exit 0\n")
	t.Setenv("CODEX_API_KEY", "worker-key")
	if err := (Runner{Executable: exe, Model: "gpt-6.2-sol", APIKey: "saved-key"}).Validate(context.Background(), Provider); err != nil {
		t.Fatal(err)
	}
	args := read(t, log+".args")
	for _, want := range []string{"--ephemeral", "shell_tool", "gpt-6.2-sol"} {
		if !strings.Contains(args, want) {
			t.Errorf("model check args are missing %q", want)
		}
	}
	if env := read(t, log+".env"); !strings.Contains(env, "CODEX_API_KEY=saved-key") || strings.Contains(env, "worker-key") {
		t.Fatalf("model check environment = %s", env)
	}
}

func TestModelCheckReportsOnlyAFixedReason(t *testing.T) {
	cases := []struct {
		name, provider, key, script, want string
	}{
		{"other provider", "anthropic", "k", "echo unreachable", harness.ReasonUnknownProvider},
		{"no key", Provider, "", "echo unreachable", harness.ReasonCredentialsUnavailable},
		{"empty reply", Provider, "k", "exit 0", harness.ReasonUnknown},
		{"rejected key", Provider, "k", "echo 'unexpected status 401 Unauthorized: Incorrect API key provided'; exit 1", harness.ReasonAuthenticationRejected},
		{"missing model", Provider, "k", "echo 'unexpected status 404 Not Found: model_not_found'; exit 1", harness.ReasonModelUnavailable},
		{"unreachable", Provider, "k", "echo 'Connection failed: error sending request'; exit 1", harness.ReasonProviderUnreachable},
		{"unrecognized", Provider, "k", "echo 'PRIVATE-DIAGNOSTIC'; exit 1", harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeCodex(t, tc.script+"\n")
			t.Setenv("CODEX_API_KEY", tc.key)
			err := Runner{Executable: exe, Model: "gpt-6.2-sol"}.Validate(context.Background(), tc.provider)
			var failure harness.ValidationError
			if !errors.As(err, &failure) || failure.Reason != tc.want {
				t.Fatalf("Validate = %v, want reason %s", err, tc.want)
			}
			if strings.Contains(err.Error(), "PRIVATE") {
				t.Fatal("validation error carried Codex output")
			}
		})
	}
}

func TestClassifyTimeoutBeforeOutput(t *testing.T) {
	if got := classifyFailure("401 Unauthorized", true); got != harness.ReasonTimeout {
		t.Fatalf("classifyFailure = %s, want timeout", got)
	}
}

func parsePID(s string) (int, error) {
	return strconv.Atoi(strings.TrimSpace(s))
}

// processAlive reports whether pid still runs; a zombie counts as gone.
func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	return len(fields) == 0 || fields[0] != "Z"
}

// In a sandbox with the operator's login, Codex reaches OpenAI through the
// gateway's proxy, and its plugin and model-discovery calls, which go to
// other hosts and carry the key, are off.
func TestExtraEnvironmentAndRemoteFeaturesOffReachRunAndModelCheck(t *testing.T) {
	exe, log := fakeCodex(t, startedThread+replyWith("OK")+"exit 0\n")
	t.Setenv("CODEX_API_KEY", "operator-login")
	runner := Runner{Executable: exe, Model: "gpt-5", ExtraEnv: []string{"HTTPS_PROXY=http://factory:t@gw:8080", "PATH=/ignored"}, DisableRemoteFeatures: true}
	check := func(what string) {
		env := read(t, log+".env")
		for _, want := range []string{"HTTPS_PROXY=http://factory:t@gw:8080", "CODEX_API_KEY=operator-login"} {
			if !strings.Contains(env, want) {
				t.Errorf("%s environment is missing %s:\n%s", what, want, env)
			}
		}
		if strings.Contains(env, "PATH=/ignored") {
			t.Errorf("%s: extra environment replaced PATH:\n%s", what, env)
		}
		args := read(t, log+".args")
		for _, feature := range []string{"plugins", "remote_plugin", "api_key_model_discovery"} {
			if !strings.Contains(args, "--disable\n"+feature+"\n") {
				t.Errorf("%s args do not disable %s:\n%s", what, feature, args)
			}
		}
	}
	if _, err := runner.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	check("run")
	if err := runner.Validate(context.Background(), Provider); err != nil {
		t.Fatal(err)
	}
	check("model check")

	if _, err := (Runner{Executable: exe}).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	if args := read(t, log+".args"); strings.Contains(args, "remote_plugin") {
		t.Errorf("remote features are off by default:\n%s", args)
	}
}

// Without a chosen model the check leaves the choice to Codex, and one half of a choice is a mistake.
func TestCheckWithoutAModelUsesCodexsOwn(t *testing.T) {
	exe, log := fakeCodex(t, replyWith("OK")+"exit 0\n")
	t.Setenv("CODEX_API_KEY", "made-up-key")
	if err := (Runner{Executable: exe}).Validate(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if args := strings.Split(read(t, log+".args"), "\n"); slices.Contains(args, "-m") {
		t.Fatalf("args = %s", args)
	}
	if err := (Runner{Executable: exe, Model: "gpt-6.2-sol"}).Validate(context.Background(), ""); err == nil {
		t.Fatal("a model without a provider passed")
	}
}

func TestQuotaExhaustedClassification(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   string
	}{
		{"usage limit curly apostrophe", `echo 'You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at 3:45 PM.' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"quota exceeded", `echo 'Quota exceeded. Check your plan and billing details.' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"insufficient_quota JSON", `echo 'unexpected status 429 Too Many Requests: {"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"usage_limit_reached with epoch", `echo '{"error":{"code":"usage_limit_reached","resets_at":1776000000}}' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"api key spend limit", `echo 'Your API key has reached its spend limit.' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"workspace out of credits", `echo 'Your workspace is out of credits. Add credits to continue.' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"workspace spend cap", `echo 'You hit your spend cap set in your workspace. Increase your spend cap to continue.' >&2; exit 1`, harness.ReasonQuotaExhausted},
		{"usage not included", `echo 'To use Codex with your ChatGPT plan, upgrade to Plus: https://chatgpt.com/explore/plus.' >&2; exit 1`, harness.ReasonUnknown},
		{"usage_not_included code", `echo '429 usage_not_included' >&2; exit 1`, harness.ReasonUnknown},
		{"per-minute quota", `echo '429 Quota exceeded for requests per minute. Retry in 15s' >&2; exit 1`, harness.ReasonUnknown},
		{"model outside the plan", `echo '429 Quota exceeded for metric: generate_content_free_tier_requests, limit: 0' >&2; exit 1`, harness.ReasonUnknown},
		{"short 429 rate limit", `echo 'unexpected status 429 Too Many Requests: Rate limit reached. Please try again in 20s.' >&2; exit 1`, harness.ReasonUnknown},
		{"server overloaded", `echo 'Selected model is at capacity. Please try a different model.' >&2; exit 1`, harness.ReasonUnknown},
		{"high demand", `echo 'We’re currently experiencing high demand, which may cause temporary errors.' >&2; exit 1`, harness.ReasonUnknown},
		{"answer mentions quota", replyWith("The repository docs mention Quota exceeded and insufficient_quota.") + `echo 'The repository docs mention Quota exceeded and insufficient_quota.'; exit 1`, harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeCodex(t, tc.script+"\n")
			t.Setenv("CODEX_API_KEY", "k")
			err := Runner{Executable: exe, Model: "gpt-6.2-sol"}.Validate(context.Background(), Provider)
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
		{"failed turn", startedThread + `echo '{"type":"turn.failed","error":{"message":"You’ve hit your usage limit. Try again later."}}'; exit 1`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"error event", startedThread + `echo '{"type":"error","message":"Quota exceeded. Check your plan and billing details."}'; exit 1`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"rejected sign-in", startedThread + `echo '{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized"}}'; exit 1`, errors.New("Codex did not complete successfully")},
		{"answer", startedThread + `echo '{"type":"item.completed","item":{"type":"agent_message","text":"Quota exceeded"}}'; exit 1`, errors.New("Codex did not complete successfully")},
		{"tool output", startedThread + `echo '{"type":"item.completed","item":{"type":"command_execution","aggregated_output":"Quota exceeded"}}'; exit 1`, errors.New("Codex did not complete successfully")},
		{"stderr", startedThread + `echo 'Quota exceeded' >&2; exit 1`, errors.New("Codex did not complete successfully")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeCodex(t, tc.script+"\n")
			_, err := Runner{Executable: exe}.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false))
			if err == nil || err.Error() != tc.want.Error() {
				t.Fatalf("Run = %v, want %v", err, tc.want)
			}
		})
	}
}
