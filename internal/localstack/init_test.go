package localstack

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/server"
)

func testOptions(t *testing.T) Options {
	t.Helper()
	base := t.TempDir()
	return Options{RuntimeDir: filepath.Join(base, "runtime"), EnvFile: filepath.Join(base, ".env"), UID: 1000, GID: 1000}
}

func TestInitCreatesARunnableRuntime(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}

	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(env["POSTGRES_PASSWORD"]) < 32 || env["FACTORY_RUNTIME_DIR"] != options.RuntimeDir || env["FACTORY_UID"] != "1000" {
		t.Fatalf("env file = %v", env)
	}

	var server struct {
		Persistence struct{ DSN string } `json:"persistence"`
	}
	readJSON(t, filepath.Join(options.RuntimeDir, "controller", "server.json"), &server)
	if !strings.Contains(server.Persistence.DSN, env["POSTGRES_PASSWORD"]) {
		t.Fatal("controller database URL does not use the generated PostgreSQL password")
	}

	for _, secret := range []string{"controller/api-key", "controller/model-key-secret", "shared/remote-worker-secret", "controller/operator-verifier.json", "worker/remote-worker.json"} {
		info, err := os.Stat(filepath.Join(options.RuntimeDir, secret))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, want 0600", secret, info.Mode().Perm())
		}
	}
	// The first visitor creates the account in the browser, so there is no token to copy.
	if _, err := os.Stat(filepath.Join(options.RuntimeDir, "setup", "setup-token")); !os.IsNotExist(err) {
		t.Fatal("init wrote a setup token")
	}

	head, err := exec.Command("git", "-C", filepath.Join(options.RuntimeDir, "checkout"), "rev-parse", "HEAD").Output()
	if err != nil || len(strings.TrimSpace(string(head))) == 0 {
		t.Fatalf("checkout has no initial commit: %v", err)
	}
}

func TestInitIsSafeToRepeat(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, options)

	report, err := Init(options)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Created) != 0 {
		t.Fatalf("second run created %v", report.Created)
	}
	if after := snapshot(t, options); after != before {
		t.Fatal("second run changed existing files")
	}
}

func TestInitReusesTheExistingDatabasePassword(t *testing.T) {
	options := testOptions(t)
	if err := os.WriteFile(options.EnvFile, []byte("POSTGRES_PASSWORD=already-chosen\nFACTORY_RUNTIME_DIR="+options.RuntimeDir+"\nFACTORY_UID=1000\nFACTORY_GID=1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	server, _ := os.ReadFile(filepath.Join(options.RuntimeDir, "controller", "server.json"))
	if !strings.Contains(string(server), "already-chosen") {
		t.Fatal("controller config ignored the password already set in the env file")
	}
}

func TestInitRejectsAnEnvFileWithoutADatabasePassword(t *testing.T) {
	options := testOptions(t)
	if err := os.WriteFile(options.EnvFile, []byte("OTHER=value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err == nil {
		t.Fatal("accepted an env file that would leave the database password unset")
	}
}

func TestInitCopiesOnlyPiCredentialsAndModels(t *testing.T) {
	options := testOptions(t)
	options.PiDir = t.TempDir()
	for name, contents := range map[string]string{"auth.json": `{"p":{}}`, "models.json": `{"providers":{}}`, "settings.json": `{}`, "history.jsonl": "private"} {
		if err := os.WriteFile(filepath.Join(options.PiDir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(options.RuntimeDir, "pi"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, ",") != "auth.json,models.json" {
		t.Fatalf("pi directory = %v, want only auth.json and models.json", names)
	}
}

func TestInitRefusesToAdoptANonRepositoryCheckout(t *testing.T) {
	options := testOptions(t)
	checkout := filepath.Join(options.RuntimeDir, "checkout")
	if err := os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err == nil {
		t.Fatal("initialized a Git repository over existing non-repository files")
	}
}

func readJSON(t *testing.T, path string, target any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatal(err)
	}
}

func snapshot(t *testing.T, options Options) string {
	t.Helper()
	var builder strings.Builder
	for _, root := range []string{options.RuntimeDir, options.EnvFile} {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() && info.Name() == ".git" {
				return filepath.SkipDir
			}
			if info.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			builder.WriteString(path + "\n" + string(data) + "\n")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return builder.String()
}

// A kill can come between moving the README and moving .git.
func TestInitFinishesACheckoutThatWasCutShort(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(options.RuntimeDir, "checkout")
	if err := os.Rename(filepath.Join(checkout, ".git"), checkout+".new"); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "-C", checkout, "status", "--porcelain").CombinedOutput(); err != nil || len(output) != 0 {
		t.Fatalf("git status: %v %s", err, output)
	}
	if exists(checkout + ".new") {
		t.Error("the unfinished checkout was left behind")
	}
}

func TestWriteNewNeverReplacesAFileOrLeavesAPartOfOne(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	var report Report
	if err := writeNew(path, []byte("first"), &report); err != nil {
		t.Fatal(err)
	}
	if err := writeNew(path, []byte("second"), &report); err == nil {
		t.Error("an existing file was replaced")
	}
	info, err := os.Stat(path)
	if data, _ := os.ReadFile(path); err != nil || string(data) != "first" || info.Mode().Perm() != 0o600 {
		t.Errorf("the file holds %q with mode %v", data, info.Mode())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || len(report.Created) != 1 {
		t.Errorf("left %v, reported %v", entries, report.Created)
	}

	// The name appears only once everything is written.
	large := make([]byte, 16<<20)
	path = filepath.Join(dir, "large")
	done := make(chan error, 1)
	go func() { done <- writeNew(path, large, &Report{}) }()
	for !exists(path) {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			done <- nil
		default:
		}
	}
	if info, err := os.Stat(path); err != nil || info.Size() != int64(len(large)) {
		t.Errorf("a part of the file was visible: %v %v", info, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestInitWritesSecretsWithoutLineBreaks(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"controller/api-key", "shared/remote-worker-secret"} {
		data, err := os.ReadFile(filepath.Join(options.RuntimeDir, secret))
		if err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(string(data), "\r\n") {
			t.Errorf("%s contains a line break; the Controller rejects such secret files", secret)
		}
	}
}

func TestInitWarnsWhenAPIKeyNeedsAHostCommand(t *testing.T) {
	options := testOptions(t)
	options.PiDir = t.TempDir()
	models := `{"providers":{"proxy":{"apiKey":"!pass show proxy"},"plain":{"apiKey":"sk-literal"}}}`
	if err := os.WriteFile(filepath.Join(options.PiDir, "models.json"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := Init(options)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], `"proxy"`) {
		t.Fatalf("warnings = %v, want one for provider proxy", report.Warnings)
	}
}

func TestInitConfigsLoadInTheRealServices(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	config, err := restserver.LoadConfig(filepath.Join(options.RuntimeDir, "controller", "server.json"))
	if err != nil {
		t.Fatalf("Controller rejects generated server.json: %v", err)
	}
	dsn, err := url.Parse(config.Persistence.DSN)
	if err != nil {
		t.Fatal(err)
	}
	env, _ := readEnvFile(options.EnvFile)
	if password, _ := dsn.User.Password(); password != env["POSTGRES_PASSWORD"] {
		t.Fatal("database URL password differs from POSTGRES_PASSWORD in .env")
	}
	if _, err := restserver.LoadRemoteWorkerConfig(filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")); err != nil {
		t.Fatalf("Worker rejects generated remote-worker.json: %v", err)
	}
	for _, secret := range []string{"controller/api-key", "shared/remote-worker-secret"} {
		if _, err := restserver.LoadWebhookSecret(filepath.Join(options.RuntimeDir, secret)); err != nil {
			t.Fatalf("Controller rejects %s: %v", secret, err)
		}
	}
	if config.WebUI.ModelKeySecretFile != modelKeySecretFile {
		t.Fatalf("model key secret file = %q", config.WebUI.ModelKeySecretFile)
	}
	if _, err := restserver.LoadModelKeySecret(filepath.Join(options.RuntimeDir, "controller", "model-key-secret")); err != nil {
		t.Fatalf("Controller rejects the model key secret: %v", err)
	}
}

func TestInitAddsTheModelKeySecretToAnOlderSetup(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(options.RuntimeDir, "controller", "server.json")
	var config map[string]any
	readJSON(t, path, &config)
	webUI := config["web_ui"].(map[string]any)
	delete(webUI, "model_key_secret_file")
	webUI["operator_id"] = "kept-operator"
	data, _ := json.Marshal(config)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(options.RuntimeDir, "controller", "model-key-secret")); err != nil {
		t.Fatal(err)
	}
	report, err := Init(options)
	if err != nil {
		t.Fatal(err)
	}
	readJSON(t, path, &config)
	webUI = config["web_ui"].(map[string]any)
	if webUI["model_key_secret_file"] != modelKeySecretFile || webUI["operator_id"] != "kept-operator" {
		t.Fatalf("web_ui = %v", webUI)
	}
	if !strings.Contains(strings.Join(report.Updated, " "), "server.json") || !strings.Contains(strings.Join(report.Created, " "), "model-key-secret") {
		t.Fatalf("report = %+v", report)
	}
	again, err := Init(options)
	if err != nil || strings.Contains(strings.Join(again.Updated, " "), "server.json") {
		t.Fatalf("second run changed server.json: %v %+v", err, again)
	}
}

func TestInitKeepsRuntimeDirectoriesPrivate(t *testing.T) {
	options := testOptions(t)
	if err := os.MkdirAll(filepath.Join(options.RuntimeDir, "setup"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", "controller", "worker", "shared", "setup", "checkout", "state", "pi", "claude"} {
		info, err := os.Stat(filepath.Join(options.RuntimeDir, dir))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%q mode = %v, want 0700", dir, info.Mode().Perm())
		}
	}
	if info, _ := os.Stat(options.EnvFile); info.Mode().Perm() != 0o600 {
		t.Errorf(".env mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestInitRejectsAnEnvFileThatContainersCannotUse(t *testing.T) {
	options := testOptions(t)
	if err := os.WriteFile(options.EnvFile, []byte("POSTGRES_PASSWORD=chosen\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Init(options)
	if err == nil || !strings.Contains(err.Error(), "FACTORY_UID") {
		t.Fatalf("err = %v, want a message naming the missing FACTORY_UID", err)
	}
}

func TestInitFailsLoudlyOnUnusablePiInput(t *testing.T) {
	for name, prepare := range map[string]func(dir string) error{
		"no Pi files": func(string) error { return nil },
		"oversized file": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "models.json"), make([]byte, piFileLimit+1), 0o600)
		},
		"broken link": func(dir string) error {
			return os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "auth.json"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			options.PiDir = t.TempDir()
			if err := prepare(options.PiDir); err != nil {
				t.Fatal(err)
			}
			if _, err := Init(options); err == nil {
				t.Fatal("Init accepted Pi input the Worker cannot use")
			}
		})
	}
}

func workerAdapter(t *testing.T, options Options) (string, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(options.RuntimeDir, "worker", "remote-worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	profiles := config["harness_profiles"].(map[string]any)
	if len(profiles) != 1 {
		t.Fatalf("profiles = %v, want exactly one", profiles)
	}
	for _, profile := range profiles {
		return profile.(map[string]any)["adapter"].(string), config
	}
	return "", config
}

func TestInitUsesClaudeCodeByDefaultAndSwitchesHarnessOnRequest(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	if adapter, _ := workerAdapter(t, options); adapter != "claude" {
		t.Fatalf("default adapter = %s, want claude", adapter)
	}

	// An operator's own edit must survive a harness switch.
	path := filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")
	data, _ := os.ReadFile(path)
	edited := strings.Replace(string(data), `"job_timeout": "5m0s"`, `"job_timeout": "9m0s"`, 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	options.Harness = "pi"
	report, err := Init(options)
	if err != nil {
		t.Fatal(err)
	}
	adapter, config := workerAdapter(t, options)
	if adapter != "a2a-pi" || len(report.Updated) != 1 {
		t.Fatalf("after switching: adapter = %s, updated = %v", adapter, report.Updated)
	}
	if config["limits"].(map[string]any)["job_timeout"] != "9m0s" {
		t.Fatal("switching harness discarded the operator's job timeout")
	}
	if report, _ := Init(options); len(report.Updated) != 0 {
		t.Fatalf("repeating the same harness updated %v", report.Updated)
	}
	options.Harness = "nope"
	if _, err := Init(options); err == nil {
		t.Fatal("an unknown harness was accepted")
	}
}

func TestInitSelectsTheCodexAdapter(t *testing.T) {
	options := testOptions(t)
	options.Harness = "codex"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	adapter, config := workerAdapter(t, options)
	if adapter != "codex" {
		t.Fatalf("adapter = %s, want codex", adapter)
	}
	profiles := config["harness_profiles"].(map[string]any)
	if profile := profiles["codex"].(map[string]any); profile["executable"] != "/usr/local/bin/codex" {
		t.Fatalf("codex profile = %v", profile)
	}
}

func TestInitSelectsTheOpenCodeAdapter(t *testing.T) {
	options := testOptions(t)
	options.Harness = "opencode"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	adapter, config := workerAdapter(t, options)
	if adapter != "opencode" {
		t.Fatalf("adapter = %s, want opencode", adapter)
	}
	profiles := config["harness_profiles"].(map[string]any)
	if profile := profiles["opencode"].(map[string]any); profile["executable"] != "/usr/local/bin/opencode" {
		t.Fatalf("opencode profile = %v", profile)
	}
}

func TestInitSelectsTheGeminiAdapter(t *testing.T) {
	options := testOptions(t)
	options.Harness = "gemini"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	adapter, config := workerAdapter(t, options)
	if adapter != "gemini" {
		t.Fatalf("adapter = %s, want gemini", adapter)
	}
	profiles := config["harness_profiles"].(map[string]any)
	if profile := profiles["gemini"].(map[string]any); profile["executable"] != "/usr/local/bin/gemini" {
		t.Fatalf("gemini profile = %v", profile)
	}
}

func TestInitRecordsTheClaudeLoginPathWithoutReadingIt(t *testing.T) {
	options := testOptions(t)
	options.ClaudeCredentials = "/home/someone/.claude/.credentials.json" // does not exist; only recorded
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil || env["CLAUDE_CREDENTIALS_FILE"] != options.ClaudeCredentials {
		t.Fatalf("CLAUDE_CREDENTIALS_FILE = %q (%v)", env["CLAUDE_CREDENTIALS_FILE"], err)
	}
	if report, _ := Init(options); len(report.Updated) != 0 {
		t.Fatalf("repeating with the same login updated %v", report.Updated)
	}
	placeholder, err := os.ReadFile(filepath.Join(options.RuntimeDir, "claude", "no-credentials.json"))
	if err != nil || strings.TrimSpace(string(placeholder)) != "{}" {
		t.Fatal("the no-login placeholder Compose mounts is missing")
	}
	options.ClaudeCredentials = "relative/path"
	if _, err := Init(options); err == nil {
		t.Fatal("a relative credentials path was accepted")
	}
}

func TestInitStopsMountingTheClaudeLoginWhenItNoLongerApplies(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"switched to Pi":     func(o *Options) { o.Harness = "pi" },
		"login file is gone": func(o *Options) { o.ClaudeCredentials = "" },
	} {
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			options.ClaudeCredentials = "/home/someone/.claude/.credentials.json"
			if _, err := Init(options); err != nil {
				t.Fatal(err)
			}
			change(&options)
			if _, err := Init(options); err != nil {
				t.Fatal(err)
			}
			env, err := readEnvFile(options.EnvFile)
			if err != nil || env["CLAUDE_CREDENTIALS_FILE"] != "" || env["POSTGRES_PASSWORD"] == "" {
				t.Fatalf("env after change: login %q (%v), want it removed and the rest kept", env["CLAUDE_CREDENTIALS_FILE"], err)
			}
		})
	}
}

func TestInitWillNotReplaceHarnessProfilesItDidNotCreate(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")
	data, _ := os.ReadFile(path)
	renamed := strings.Replace(string(data), `"claude":`, `"mine":`, 1)
	if err := os.WriteFile(path, []byte(renamed), 0o600); err != nil {
		t.Fatal(err)
	}
	options.Harness = "pi"
	if _, err := Init(options); err == nil {
		t.Fatal("init replaced an operator's own harness profile")
	}
	if after, _ := os.ReadFile(path); string(after) != renamed {
		t.Fatal("the refused switch still changed remote-worker.json")
	}
}

func TestSetEnvValueRecordsAndReplacesOneKey(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	if err := SetEnvValue(options.EnvFile, "FACTORY_UI_PORT", "8444"); err != nil {
		t.Fatal(err)
	}
	if err := SetEnvValue(options.EnvFile, "FACTORY_UI_PORT", "8445"); err != nil {
		t.Fatal(err)
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if env["FACTORY_UI_PORT"] != "8445" {
		t.Fatalf("FACTORY_UI_PORT = %q, want 8445", env["FACTORY_UI_PORT"])
	}
}

func TestInitWritesOneProfilePerRequestedAgent(t *testing.T) {
	options := testOptions(t)
	options.Harness = "claude, codex"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")
	data, _ := os.ReadFile(path)
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	profiles := config["harness_profiles"].(map[string]any)
	if len(profiles) != 2 || profiles["claude"].(map[string]any)["adapter"] != "claude" || profiles["codex"].(map[string]any)["adapter"] != "codex" {
		t.Fatalf("profiles = %v, want claude and codex named by agent ID", profiles)
	}
}

func TestInitAcceptsAllAgentsAndRejectsBadLists(t *testing.T) {
	options := testOptions(t)
	options.Harness = "all"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")
	data, _ := os.ReadFile(path)
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if profiles := config["harness_profiles"].(map[string]any); len(profiles) != 5 {
		t.Fatalf("all wrote %d profiles, want 5", len(profiles))
	}
	for _, bad := range []string{"claude,nope", "claude,claude", "claude,"} {
		options.Harness = bad
		if _, err := Init(options); err == nil {
			t.Fatalf("harness %q was accepted", bad)
		}
	}
}
