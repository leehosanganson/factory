package gemini

import (
	"context"
	_ "embed"
	"encoding/json"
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

//go:embed system-settings.json
var shippedSettings string

// fakeGemini records its arguments, environment, and stdin, then runs script.
// It writes the shipped system settings beside the fake executable, so runner can
// point at a real file that the test user owns.
func fakeGemini(t *testing.T, script string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	exe := filepath.Join(dir, "gemini")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + log + ".args'\nenv > '" + log + ".env'\ncat > '" + log + ".stdin'\n" + script
	if err := os.WriteFile(exe, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsBeside(exe), []byte(shippedSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	return exe, log
}

// settingsBeside is the system settings file fakeGemini writes next to exe.
func settingsBeside(exe string) string {
	return filepath.Join(filepath.Dir(exe), "system-settings.json")
}

// replyJSON prints the one JSON object `gemini --output-format json` prints, with the
// session ID the CLI was given by --session-id or --resume.
func replyJSON(text string) string {
	return sessionFromArgs + `printf '{"session_id":"%s","response":"` + text + `"}\n' "$sid"` + "\n"
}

// sessionFromArgs sets $sid to the value after --session-id or --resume.
const sessionFromArgs = `sid=""; prev=""; for a in "$@"; do if [ "$prev" = "--session-id" ] || [ "$prev" = "--resume" ]; then sid="$a"; fi; prev="$a"; done` + "\n"

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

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

func task(work, state, prompt string, resume bool) harness.Task {
	return harness.Task{WorkDir: work, StateDir: state, Prompt: prompt, ReplyLimit: 1024, Resume: resume}
}

// runner uses the settings file fakeGemini wrote, and trusts the test user as its owner.
func runner(exe string) Runner {
	return Runner{Executable: exe, Model: "gemini-3.8-flash", APIKey: "key", SystemSettings: settingsBeside(exe), settingsOwner: os.Getuid()}
}

func TestRunSaysThatTheAgentStarted(t *testing.T) {
	exe, _ := fakeGemini(t, "exit 1\n")
	starts := 0
	job := task(t.TempDir(), t.TempDir(), "x", false)
	job.Started = func() { starts++ }
	if _, err := runner(exe).Run(context.Background(), job); err == nil || starts != 1 {
		t.Fatalf("err=%v starts=%d", err, starts)
	}
}

func TestThreadKeepsOneGeminiSessionAcrossJobs(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("Created hello.txt.")+"exit 0\n")
	state, work := t.TempDir(), t.TempDir()

	reply, err := runner(exe).Run(context.Background(), task(work, state, "create hello.txt", false))
	if err != nil || reply.Text != "Created hello.txt." || reply.Truncated {
		t.Fatalf("first run = (%+v, %v)", reply, err)
	}
	first := argLines(t, log)
	want := []string{"--model", "gemini-3.8-flash", "--approval-mode", "yolo", "--output-format", "json", "--session-id"}
	if !slices.Equal(first[:len(want)], want) || first[len(first)-2] != "-p" || first[len(first)-1] != "" {
		t.Fatalf("first run args = %q, want %q then -p with an empty prompt", first, want)
	}
	if read(t, log+".stdin") != "create hello.txt" {
		t.Fatal("task did not reach Gemini on stdin")
	}
	id := argAfter(first, "--session-id")
	if !sessionIDPattern.MatchString(id) {
		t.Fatalf("session ID %q is not a UUID", id)
	}
	if got := read(t, filepath.Join(state, sessionFile)); strings.TrimSpace(got) != id {
		t.Fatalf("stored session = %q, want %s", got, id)
	}

	if _, err := runner(exe).Run(context.Background(), task(work, state, "what did you create?", true)); err != nil {
		t.Fatal(err)
	}
	second := argLines(t, log)
	if argAfter(second, "--resume") != id || argAfter(second, "--session-id") != "" {
		t.Fatalf("follow-up args = %q, want --resume %s and no new session", second, id)
	}
	if read(t, log+".stdin") != "what did you create?" {
		t.Fatal("follow-up task did not reach Gemini on stdin")
	}
}

// Gemini reads outside its working folder only what it is given by name.
func TestGeminiMayReadTheNotesFolder(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	given := task(t.TempDir(), t.TempDir(), "do it", false)
	for _, notes := range []string{"", "/state/project-notes"} {
		given.NotesDir = notes
		if _, err := runner(exe).Run(context.Background(), given); err != nil {
			t.Fatal(err)
		}
		if args := argLines(t, log); argAfter(args, "--include-directories") != notes || args[len(args)-2] != "-p" {
			t.Errorf("notes folder %q: args = %q", notes, args)
		}
	}
	given.HandInDir = "/state/hand-in"
	if _, err := runner(exe).Run(context.Background(), given); err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(argLines(t, log), " "); !strings.Contains(args, "--include-directories /state/project-notes --include-directories /state/hand-in ") {
		t.Errorf("with a hand-in folder: args = %q", args)
	}
}

func TestEachThreadGetsItsOwnSession(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	ids := map[string]bool{}
	for range 2 {
		if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
			t.Fatal(err)
		}
		ids[argAfter(argLines(t, log), "--session-id")] = true
	}
	if len(ids) != 2 {
		t.Fatalf("two Threads shared a session: %v", ids)
	}
}

// A prompt starting with "-" must never be read as a flag, and it is not an argument at all.
func TestPromptIsSentOnStdinNotAsAnArgument(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "--yolo --model evil", false)); err != nil {
		t.Fatal(err)
	}
	for _, arg := range argLines(t, log) {
		if strings.Contains(arg, "evil") {
			t.Fatalf("the prompt was passed as an argument: %q", argLines(t, log))
		}
	}
	if read(t, log+".stdin") != "--yolo --model evil" {
		t.Fatal("the prompt did not reach stdin")
	}
}

// Prompts can be up to 262144 characters, which argv cannot carry on Linux, so the whole prompt must arrive on stdin.
func TestLargePromptGoesToStdin(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	prompt := strings.Repeat("a", 262144-len("END")) + "END"
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), prompt, false)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, log+".stdin"); got != prompt {
		t.Fatalf("stdin carried %d bytes, want the whole %d-byte prompt", len(got), len(prompt))
	}
}

func TestResumeWithoutARetainedSessionFails(t *testing.T) {
	exe, log := fakeGemini(t, "echo unreachable\n")
	// The session error lets the caller start a new conversation instead.
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", true)); !errors.Is(err, harness.ErrSessionUnavailable) {
		t.Fatalf("resume without a session file = %v, want the session to be unavailable", err)
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Gemini ran to resume a session that was never stored")
	}
}

func TestNonZeroExitReportsNoGeminiOutput(t *testing.T) {
	exe, _ := fakeGemini(t, "echo PRIVATE-DIAGNOSTIC; echo PRIVATE-DIAGNOSTIC >&2; exit 1\n")
	_, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false))
	if err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("err = %v, want a fixed failure", err)
	}
}

// A failed turn still prints the session ID, so the session is kept for a later Resume.
func TestErrorResultFailsTheTurnButKeepsTheSessionForResume(t *testing.T) {
	exe, _ := fakeGemini(t, sessionFromArgs+`printf '{"session_id":"%s","error":{"type":"Error","message":"quota"},"stats":{}}\n' "$sid"`+"\nexit 0\n")
	state := t.TempDir()
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), state, "x", false)); err == nil {
		t.Fatal("an error result reported success")
	}
	if _, err := storedSession(state); err != nil {
		t.Fatalf("session not kept after a failed turn: %v", err)
	}
}

func TestReplyIsTheResponseAndIsTruncated(t *testing.T) {
	exe, _ := fakeGemini(t, replyJSON("0123456789")+"exit 0\n")
	reply, err := runner(exe).Run(context.Background(), harness.Task{WorkDir: t.TempDir(), StateDir: t.TempDir(), Prompt: "x", ReplyLimit: 4})
	if err != nil || reply.Text != "0123" || !reply.Truncated {
		t.Fatalf("reply = (%+v, %v), want the reply cut to 4 bytes", reply, err)
	}
}

func TestEmptyReplyFails(t *testing.T) {
	exe, _ := fakeGemini(t, replyJSON("")+"exit 0\n")
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("a run with no reply reported success")
	}
}

// When the CLI ignores the system settings, its repository settings would apply, so the turn must fail.
func TestSkippedSystemSettingsFailsTheTurn(t *testing.T) {
	exe, _ := fakeGemini(t, "echo 'Security Warning: Skipping system settings file' >&2\n"+replyJSON("ok")+"exit 0\n")
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("a run with skipped system settings reported success")
	}
	if err := runner(exe).Validate(context.Background(), Provider); err == nil {
		t.Fatal("validation with skipped system settings reported success")
	}
}

func TestRunnerRefusesToStartWithoutSystemSettings(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	r := runner(exe)
	r.SystemSettings = ""
	if _, err := r.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
		t.Fatal("Run started without system settings")
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Gemini ran without system settings")
	}
}

// Each case must be refused before Gemini starts, from Run and Validate.
func TestInvalidModelIsRefusedBeforeRunning(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	for _, model := range []string{"--yolo", "", "gemini 3", "../x"} {
		r := runner(exe)
		r.Model = model
		if _, err := r.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
			t.Fatalf("Run accepted model %q", model)
		}
		if err := r.Validate(context.Background(), Provider); err == nil {
			t.Fatalf("Validate accepted model %q", model)
		}
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Gemini ran with a refused model")
	}
}

// Each case would let a base URL escape its environment value, so every one must be refused.
func TestBaseURLWithBackslashNewlineOrControlCharacterIsRefused(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	for _, bad := range []string{`http://127.0.0.1:8080\\evil`, "http://127.0.0.1:8080/v1\nexit", "http://127.0.0.1:8080/\x01v1", "http://127.0.0.1:8080/v1\x7f", `http://127.0.0.1:8080/"v1`, "ftp://model:8080", "model:8080"} {
		r := runner(exe)
		r.BaseURL = bad
		if _, err := r.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
			t.Fatalf("Run accepted base URL %q", bad)
		}
		if err := r.Validate(context.Background(), Provider); err == nil {
			t.Fatalf("Validate accepted base URL %q", bad)
		}
	}
	if _, err := os.Stat(log + ".args"); err == nil {
		t.Fatal("Gemini ran with a refused base URL")
	}
}

func TestBaseURLIsPassedAsTheGeminiEndpoint(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	r := runner(exe)
	r.BaseURL = "http://model:8080"
	if _, err := r.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	if env := read(t, log+".env"); !strings.Contains(env, "GOOGLE_GEMINI_BASE_URL=http://model:8080\n") {
		t.Fatalf("env does not carry the base URL: %s", env)
	}
}

// The saved key replaces the Worker's own key, and no other provider key or Google key reaches Gemini.
func TestGeminiRunsWithOnlyTheSavedKeyAndAPrivateHome(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	t.Setenv("GEMINI_API_KEY", "worker-key")
	t.Setenv("GOOGLE_API_KEY", "worker-google-key")
	t.Setenv("ANTHROPIC_API_KEY", "other-provider-key")
	t.Setenv("OPENAI_API_KEY", "other-provider-key")
	state := t.TempDir()
	r := runner(exe)
	r.APIKey = "saved-key"
	if _, err := r.Run(context.Background(), task(t.TempDir(), state, "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	for _, want := range []string{
		"GEMINI_API_KEY=saved-key",
		"HOME=" + filepath.Join(state, homeDir),
		"GEMINI_CLI_HOME=" + filepath.Join(state, homeDir),
		"GEMINI_CLI_TRUST_WORKSPACE=true",
		"GEMINI_CLI_SYSTEM_SETTINGS_PATH=" + r.SystemSettings,
		"GEMINI_TELEMETRY_ENABLED=false",
	} {
		if !strings.Contains(env, want+"\n") {
			t.Fatalf("env lacks %q: %s", want, env)
		}
	}
	for _, leak := range []string{"worker-key", "worker-google-key", "other-provider-key", "ANTHROPIC_API_KEY=", "OPENAI_API_KEY="} {
		if strings.Contains(env, leak) {
			t.Fatalf("env carries %q, which Gemini should not get: %s", leak, env)
		}
	}
}

func TestCredentialsReadyNeedsAKey(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	if CredentialsReady() {
		t.Fatal("ready with no key")
	}
	t.Setenv("GEMINI_API_KEY", "key")
	if !CredentialsReady() {
		t.Fatal("not ready with GEMINI_API_KEY")
	}
}

func TestValidateReportsOnlyAFixedReason(t *testing.T) {
	cases := []struct {
		name   string
		script string
		key    string
		reason string
	}{
		{"accepted", replyJSON("OK") + "exit 0\n", "key", ""},
		{"no key", "exit 0\n", "", harness.ReasonCredentialsUnavailable},
		{"rejected key", "echo '{\"error\":{\"message\":\"PRIVATE API key not valid\"}}'\nexit 41\n", "key", harness.ReasonAuthenticationRejected},
		{"missing model", "echo 'PRIVATE models/gemini-3.8-flash is not found for API version v1beta'\nexit 1\n", "key", harness.ReasonModelUnavailable},
		{"unreachable", "echo 'PRIVATE fetch failed'\nexit 1\n", "key", harness.ReasonProviderUnreachable},
		{"unknown", "echo 'PRIVATE odd failure'\nexit 1\n", "key", harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeGemini(t, tc.script)
			t.Setenv("GEMINI_API_KEY", "")
			r := runner(exe)
			r.APIKey = tc.key
			err := r.Validate(context.Background(), Provider)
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
				t.Fatal("validation error carried Gemini output")
			}
		})
	}
}

func TestValidateRefusesAnUnknownProvider(t *testing.T) {
	exe, _ := fakeGemini(t, "exit 0\n")
	err := runner(exe).Validate(context.Background(), "anthropic")
	if verr, ok := err.(harness.ValidationError); !ok || verr.Reason != harness.ReasonUnknownProvider {
		t.Fatalf("Validate = %v, want unknown_provider", err)
	}
}

func TestGeminiTimeoutIsReportedAsATimeout(t *testing.T) {
	exe, _ := fakeGemini(t, "sleep 300\n")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := runner(exe).Validate(ctx, Provider)
	if verr, ok := err.(harness.ValidationError); !ok || verr.Reason != harness.ReasonTimeout {
		t.Fatalf("Validate = %v, want a timeout validation error", err)
	}
}

func TestCancelKillsTheWholeProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	exe, _ := fakeGemini(t, "sleep 300 & echo $! > '"+pidFile+"'\nwait\n")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, _ = runner(exe).Run(ctx, task(t.TempDir(), t.TempDir(), "x", false))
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

// The shipped system settings are what keep a repository's settings from changing auth, telemetry, hooks or MCP servers.
func TestShippedSystemSettingsPinTheSwitches(t *testing.T) {
	var settings struct {
		Security struct {
			Auth struct {
				SelectedType string `json:"selectedType"`
			} `json:"auth"`
		} `json:"security"`
		General struct {
			EnableAutoUpdate bool `json:"enableAutoUpdate"`
		} `json:"general"`
		Telemetry struct {
			Enabled bool `json:"enabled"`
		} `json:"telemetry"`
		HooksConfig struct {
			Enabled bool `json:"enabled"`
		} `json:"hooksConfig"`
		MCP struct {
			Enabled bool `json:"enabled"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(shippedSettings), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Security.Auth.SelectedType != "gemini-api-key" || settings.General.EnableAutoUpdate || settings.Telemetry.Enabled || settings.HooksConfig.Enabled || settings.MCP.Enabled {
		t.Fatalf("system settings do not pin the switches: %+v", settings)
	}
}

// The shipped settings keep a repository's .env from supplying routing variables: plain .env files are ignored,
// and every routing variable is excluded from project .env files.
func TestShippedSystemSettingsIgnoreRepositoryEnvFiles(t *testing.T) {
	var settings struct {
		Advanced struct {
			IgnoreLocalEnv  bool     `json:"ignoreLocalEnv"`
			ExcludedEnvVars []string `json:"excludedEnvVars"`
		} `json:"advanced"`
	}
	if err := json.Unmarshal([]byte(shippedSettings), &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Advanced.IgnoreLocalEnv {
		t.Fatal("system settings do not ignore a repository .env file")
	}
	for _, name := range routingVariables {
		if !slices.Contains(settings.Advanced.ExcludedEnvVars, name) {
			t.Fatalf("system settings do not exclude %s from project .env files", name)
		}
	}
}

// A repository .env file must not reach Gemini with a value for any routing variable, and the official endpoint is explicit.
func TestRoutingVariablesAreBlankAndTheOfficialEndpointIsExplicit(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	env := read(t, log+".env")
	if !strings.Contains(env, "GOOGLE_GEMINI_BASE_URL="+OfficialBaseURL+"\n") {
		t.Fatalf("env lacks the official endpoint when no base URL is set: %s", env)
	}
	for _, name := range routingVariables {
		if !strings.Contains(env, name+"=\n") {
			t.Fatalf("env does not blank %s: %s", name, env)
		}
	}
}

// ExtraEnv, such as a sandbox's proxy, reaches the CLI, but Gemini's own
// variables win and every routing variable ExtraEnv does not set stays blank.
func TestExtraEnvironmentReachesRunAndModelCheckBehindGeminisOwn(t *testing.T) {
	exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	t.Setenv("GEMINI_API_KEY", "operator-login")
	r := runner(exe)
	r.APIKey = ""
	r.ExtraEnv = []string{"HTTPS_PROXY=http://factory:t@gw:8080", "GEMINI_API_KEY=operator-login", "GEMINI_TELEMETRY_ENABLED=true"}
	check := func(what string) {
		env := read(t, log+".env")
		for _, want := range []string{"HTTPS_PROXY=http://factory:t@gw:8080\n", "GEMINI_API_KEY=operator-login\n", "GEMINI_TELEMETRY_ENABLED=false\n", "GOOGLE_GEMINI_BASE_URL=" + OfficialBaseURL + "\n"} {
			if !strings.Contains(env, want) {
				t.Errorf("%s environment is missing %q:\n%s", what, want, env)
			}
		}
		for _, name := range routingVariables {
			if name != "HTTPS_PROXY" && !strings.Contains(env, name+"=\n") {
				t.Errorf("%s environment does not blank %s:\n%s", what, name, env)
			}
		}
	}
	if _, err := r.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatal(err)
	}
	check("run")
	if err := r.Validate(context.Background(), Provider); err != nil {
		t.Fatal(err)
	}
	check("model check")
}

// The system settings file must be a regular file the expected owner controls, and a missing or unsafe one
// must stop the run before Gemini starts, since the CLI would otherwise run with repository settings.
func TestUntrustedSystemSettingsAreRefusedBeforeRunning(t *testing.T) {
	cases := map[string]func(t *testing.T, exe string, r *Runner){
		"missing": func(t *testing.T, exe string, r *Runner) {
			r.SystemSettings = filepath.Join(t.TempDir(), "absent.json")
		},
		"directory": func(t *testing.T, exe string, r *Runner) {
			r.SystemSettings = t.TempDir()
		},
		"symlink": func(t *testing.T, exe string, r *Runner) {
			link := filepath.Join(t.TempDir(), "link.json")
			if err := os.Symlink(r.SystemSettings, link); err != nil {
				t.Fatal(err)
			}
			r.SystemSettings = link
		},
		"owned by another user": func(t *testing.T, exe string, r *Runner) {
			r.settingsOwner = os.Getuid() + 1
		},
		"writable by group": func(t *testing.T, exe string, r *Runner) {
			chmod(t, r.SystemSettings, 0o620)
		},
		"writable by others": func(t *testing.T, exe string, r *Runner) {
			chmod(t, r.SystemSettings, 0o602)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			exe, log := fakeGemini(t, replyJSON("ok")+"exit 0\n")
			r := runner(exe)
			change(t, exe, &r)
			if _, err := r.Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err == nil {
				t.Fatal("Run started with untrusted system settings")
			}
			if err := r.Validate(context.Background(), Provider); err == nil {
				t.Fatal("Validate started with untrusted system settings")
			}
			if _, err := os.Stat(log + ".args"); err == nil {
				t.Fatal("Gemini ran with untrusted system settings")
			}
		})
	}
}

// A file the expected owner controls, with no group or other write bits, is accepted.
func TestTrustedSystemSettingsAreAccepted(t *testing.T) {
	exe, _ := fakeGemini(t, replyJSON("ok")+"exit 0\n")
	chmod(t, settingsBeside(exe), 0o644)
	if _, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false)); err != nil {
		t.Fatalf("Run refused trusted system settings: %v", err)
	}
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaExhaustedClassification(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   string
	}{
		{"daily quota exhausted", `echo '{"error":{"type":"TerminalQuotaError","message":"You have exhausted your daily quota on this model."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"exhausted capacity", `echo '{"error":{"message":"You have exhausted your capacity on this model."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"monthly spending cap", `echo '{"error":{"message":"Your project has exceeded its monthly spending cap. Please go to AI Studio at https://ai.studio/spend to manage your project spend cap."}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"model outside the plan", `echo '{"error":{"message":"429 RESOURCE_EXHAUSTED: Quota exceeded for metric: generate_content_free_tier_requests, limit: 0"}}'; exit 1`, harness.ReasonUnknown},
		{"terminal error with a zero limit", `echo '{"error":{"type":"TerminalQuotaError","message":"Quota exceeded, limit: 0"}}'; exit 1`, harness.ReasonUnknown},
		{"per-minute quota", `echo '{"error":{"message":"429 Quota exceeded for requests per minute. Retry in 15s"}}'; exit 1`, harness.ReasonUnknown},
		{"per-minute capacity", `echo '{"error":{"type":"TerminalQuotaError","message":"You have exhausted your capacity on this model. Retry in 15s"}}'; exit 1`, harness.ReasonUnknown},
		{"cloudcode QUOTA_EXHAUSTED", `echo '{"error":{"message":"QUOTA_EXHAUSTED on cloudcode-pa.googleapis.com"}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"insufficient credits", `echo '{"error":{"message":"INSUFFICIENT_G1_CREDITS_BALANCE"}}'; exit 1`, harness.ReasonQuotaExhausted},
		{"short 429 retryable", `echo '{"error":{"type":"RetryableQuotaError","message":"429 RESOURCE_EXHAUSTED: Please retry in 15s."}}'; exit 1`, harness.ReasonUnknown},
		{"overloaded 503", `echo '{"error":{"message":"503 UNAVAILABLE: The model is overloaded. Please try again later."}}'; exit 1`, harness.ReasonUnknown},
		{"server capacity exhausted not user quota", `echo '{"error":{"type":"TerminalQuotaError","message":"MODEL_CAPACITY_EXHAUSTED: no capacity available"}}'; exit 1`, harness.ReasonUnknown},
		{"limit decimal not zero", `echo '{"error":{"message":"rate limit: 0.5 requests per second"}}'; exit 1`, harness.ReasonUnknown},
		{"response text mentioning quota is ignored", replyJSON("Repository docs say: You have exhausted your daily quota on this model.") + `exit 1`, harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeGemini(t, tc.script+"\n")
			err := runner(exe).Validate(context.Background(), Provider)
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
		{"error on stdout", sessionFromArgs + `printf '{\n  "session_id": "%s",\n  "error": {"type": "TerminalQuotaError", "message": "You have exhausted your daily quota on this model."}\n}\n' "$sid"; exit 0`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"error on stderr", sessionFromArgs + `head -c 20000 /dev/zero | tr '\0' x >&2; printf '[ERROR] {\n  "session_id": "%s",\n  "error": {"type": "TerminalQuotaError", "message": "You have exhausted your daily quota on this model."}\n}\n' "$sid" >&2; exit 1`, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}},
		{"rejected key", sessionFromArgs + `printf '[ERROR] {\n  "session_id": "%s",\n  "error": {"type": "Error", "message": "401 API key not valid"}\n}\n' "$sid" >&2; exit 1`, errors.New("Gemini did not complete successfully")},
		{"answer", replyJSON("You have exhausted your daily quota on this model.") + "exit 1", errors.New("Gemini did not complete successfully")},
		{"tool output", sessionFromArgs + `echo 'Error executing tool run_shell_command: You have exhausted your daily quota on this model.' >&2; exit 1`, errors.New("Gemini did not complete successfully")},
		{"tool output before another error", sessionFromArgs + `echo 'Error executing tool run_shell_command: You have exhausted your daily quota on this model.' >&2; printf '[ERROR] {\n  "session_id": "%s",\n  "error": {"type": "Error", "message": "503 UNAVAILABLE"}\n}\n' "$sid" >&2; exit 1`, errors.New("Gemini did not complete successfully")},
		{"fatal tool error", sessionFromArgs + `printf '[ERROR] {\n  "session_id": "%s",\n  "error": {"type": "FatalToolExecutionError", "message": "Error executing tool write_file: You have exhausted your daily quota on this model."}\n}\n' "$sid" >&2; exit 1`, errors.New("Gemini did not complete successfully")},
		{"error of another session", sessionFromArgs + `printf '[ERROR] {\n  "session_id": "%s",\n  "error": {"type": "TerminalQuotaError", "message": "You have exhausted your daily quota on this model."}\n}\n' "other" >&2; exit 1`, errors.New("Gemini did not complete successfully")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, _ := fakeGemini(t, tc.script+"\n")
			_, err := runner(exe).Run(context.Background(), task(t.TempDir(), t.TempDir(), "x", false))
			if err == nil || err.Error() != tc.want.Error() {
				t.Fatalf("Run = %v, want %v", err, tc.want)
			}
		})
	}
}
