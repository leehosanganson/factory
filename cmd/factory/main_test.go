package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestImageRoleCommandAndConfigRestrictions(t *testing.T) {
	tests := []struct {
		name string
		role string
		args []string
		want string
	}{
		{name: "controller allows server with designated config", role: "controller", args: []string{"server", "--config", "/etc/factory/server.json"}},
		{name: "controller rejects worker", role: "controller", args: []string{"worker", "--config", "/etc/factory/worker.json"}, want: "controller image only supports the REST control plane"},
		{name: "controller rejects alternate config", role: "controller", args: []string{"server", "--config", "/tmp/server.json"}, want: "controller image requires config /etc/factory/server.json"},
		{name: "controller rejects server utilities", role: "controller", args: []string{"server", "backup", "--config", "/etc/factory/server.json", "--destination", "/tmp/backup"}, want: "controller image only supports the REST control plane"},
		{name: "controller allows probe", role: "controller", args: []string{"probe", "--url", "http://localhost/readyz"}},
		{name: "controller allows the model gateway with its designated config", role: "controller", args: []string{"gateway", "--config", "/etc/factory/gateway.json"}},
		{name: "controller rejects an alternate gateway config", role: "controller", args: []string{"gateway", "--config", "/tmp/gateway.json"}, want: "controller image only supports the REST control plane"},
		{name: "worker allows worker with designated config", role: "worker", args: []string{"worker", "--config", "/etc/factory/worker.json"}},
		{name: "worker rejects server", role: "worker", args: []string{"server", "--config", "/etc/factory/server.json"}, want: "worker image only supports the PostgreSQL job worker"},
		{name: "worker rejects alternate config", role: "worker", args: []string{"worker", "--config", "/tmp/worker.json"}, want: "worker image requires config /etc/factory/worker.json"},
		{name: "remote worker prepares the image-only Compose stack", role: "remote-worker", args: []string{"compose", "prepare"}},
		{name: "remote worker starts in the image-only Compose stack", role: "remote-worker", args: []string{"compose", "worker"}},
		{name: "remote worker checks itself", role: "remote-worker", args: []string{"worker", "check"}},
		{name: "remote worker checks itself as JSON", role: "remote-worker", args: []string{"worker", "check", "--config", "/etc/factory/remote-worker.json", "--json"}},
		{name: "remote worker rejects a check of another config", role: "remote-worker", args: []string{"worker", "check", "--config", "/tmp/worker.json"}, want: "remote worker image only supports the configured HTTP Worker"},
		{name: "remote worker rejects compose init", role: "remote-worker", args: []string{"compose", "init"}, want: "remote worker image only supports the configured HTTP Worker"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateImageRoleArgs(tc.role, tc.args); tc.want == "" && err != nil {
				t.Fatalf("validateImageRoleArgs(%q, %v): %v", tc.role, tc.args, err)
			} else if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("validateImageRoleArgs(%q, %v) error = %v, want containing %q", tc.role, tc.args, err, tc.want)
			}
		})
	}
}

func TestImageRoleGuardAndUnrestrictedCLI(t *testing.T) {
	t.Setenv("FACTORY_IMAGE_ROLE", "controller")
	if err := run([]string{"worker", "--config", "/etc/factory/worker.json"}, strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("controller role accepted worker command")
	}
	if err := run([]string{"server", "--config", "/tmp/server.json"}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "/etc/factory/server.json") {
		t.Fatalf("controller role accepted alternate server config path: %v", err)
	}

	t.Setenv("FACTORY_IMAGE_ROLE", "worker")
	if err := run([]string{"server", "--config", "/etc/factory/server.json"}, strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("worker role accepted server command")
	}
	if err := run([]string{"worker", "--config", "/tmp/worker.json"}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "/etc/factory/worker.json") {
		t.Fatalf("worker role accepted alternate worker config path: %v", err)
	}

	t.Setenv("FACTORY_IMAGE_ROLE", "")
	if err := run([]string{"version"}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatalf("unroled CLI version: %v", err)
	}
	if err := run([]string{"worker", "--config", "/tmp/config.json"}, strings.NewReader(""), io.Discard); err == nil || strings.Contains(err.Error(), "image") {
		t.Fatalf("unroled CLI unexpectedly applied an image role restriction: %v", err)
	}
}

func TestRESTClientCommandHelp(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"rest", "--help"}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("rest help: %v", err)
	}
	if !strings.Contains(out.String(), "factory rest") {
		t.Errorf("REST client help does not name the command: %s", out.String())
	}
}

func TestVersionCommandReportsLinkedVersion(t *testing.T) {
	originalVersion := version
	t.Cleanup(func() { version = originalVersion })

	for _, tc := range []struct {
		name    string
		version string
	}{
		{name: "development default", version: "dev"},
		{name: "release linker value", version: "v1.2.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version = tc.version
			var out bytes.Buffer
			if err := run([]string{"version"}, strings.NewReader(""), &out); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.version+"\n" {
				t.Fatalf("version output = %q, want %q", out.String(), tc.version+"\n")
			}
		})
	}
}

func TestRootHelpSmoke(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
		out.Reset()
		if err := run(args, strings.NewReader(""), &out); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
		if !strings.Contains(strings.ToLower(out.String()), "usage:") {
			t.Errorf("root help %v has no usage line: %s", args, out.String())
		}
		if strings.Contains(out.String(), "full command overview") {
			t.Errorf("root help %v printed the full overview: %s", args, out.String())
		}
	}
}

func TestRemovedCommandsSayWhatToUse(t *testing.T) {
	t.Setenv("FACTORY_IMAGE_ROLE", "")
	const ticket = "work starts from a ticket in the web app"
	const oldJobs = "this version cannot show or stop old local jobs, and new work starts from a ticket in the web app"
	for command, instead := range map[string]string{
		"implement": ticket, "tidy": ticket, "work": ticket, "--gate": ticket, "--detach": ticket,
		"job": oldJobs, "run": oldJobs, "monitor": oldJobs,
		"doctor": "use factory server doctor for a server, or factory worker check for compute",
	} {
		want := "factory " + command + " was removed: " + instead
		for _, rest := range [][]string{nil, {"--help"}, {"--gate", "--detach", "fix the form"}} {
			args := append([]string{command}, rest...)
			var out bytes.Buffer
			if err := run(args, strings.NewReader(""), &out); err == nil || err.Error() != want {
				t.Errorf("run(%v) = %v, want %q", args, err, want)
			}
			if out.Len() != 0 {
				t.Errorf("run(%v) printed %q", args, out.String())
			}
		}
	}
}

func TestNoArgumentsPrintTheHelp(t *testing.T) {
	t.Setenv("FACTORY_IMAGE_ROLE", "")
	var out bytes.Buffer
	if err := run(nil, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "Usage: factory <command>") {
		t.Fatalf("run() = %v, printed %q", err, out.String())
	}
}

func TestCommandHelpNamesTheCommand(t *testing.T) {
	for _, tc := range []struct {
		args []string
		name string
	}{
		{args: []string{"server", "--help"}, name: "server"},
		{args: []string{"server", "doctor", "--help"}, name: "doctor"},
		{args: []string{"worker", "--help"}, name: "worker"},
		{args: []string{"server", "backup", "--help"}, name: "backup"},
		{args: []string{"server", "bundle", "create", "--help"}, name: "bundle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(tc.args, strings.NewReader(""), &out); err != nil {
				t.Fatalf("help: %v", err)
			}
			if !strings.Contains(strings.ToLower(out.String()), tc.name) {
				t.Errorf("help does not name %q: %s", tc.name, out.String())
			}
		})
	}
}

func TestServerBundleCommandsRequireExactSyntax(t *testing.T) {
	for _, args := range [][]string{
		{"server", "bundle"},
		{"server", "bundle", "create"},
		{"server", "bundle", "create", "--config", "relative.json", "--destination", "/tmp/bundle.tar.gz"},
		{"server", "bundle", "create", "--config", "/tmp/server.json", "--destination", "/tmp/bundle.tar.gz", "extra"},
		{"server", "bundle", "verify", "--source", "relative.tar.gz"},
		{"server", "bundle", "verify", "--source", "/tmp/bundle.tar.gz", "extra"},
		{"server", "bundle", "restore", "--source", "/tmp/bundle.tar.gz", "--destination", "relative"},
		{"server", "bundle", "restore", "--source", "/tmp/bundle.tar.gz", "--destination", "/tmp/destination", "extra"},
		{"server", "bundle", "create", "--config", "/tmp/server.json", "--destination", "/tmp/bundle.tar.gz", "extra"},
	} {
		var out bytes.Buffer
		err := run(args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), "usage: factory server bundle") {
			t.Errorf("run(%v) error=%v, want strict bundle syntax error", args, err)
		}
	}
}

func TestIssuePollerHelpSmoke(t *testing.T) {
	var output strings.Builder
	if err := run([]string{"issue-poller", "--help"}, strings.NewReader(""), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "factory issue-poller") {
		t.Fatalf("issue-poller help does not name the command: %q", output.String())
	}
}

func TestUnknownNestedCommandsAreDiagnosedBeforeOptionValidation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing-config-home"))
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown server subcommand", args: []string{"server", "nope"}, want: `unknown server subcommand "nope" (try factory server help)`},
		{name: "unknown REST command before invalid options", args: []string{"rest", "nonsense", "--badflag"}, want: `unknown REST client command "nonsense" (try factory rest help)`},
		{name: "known server subcommand keeps option validation", args: []string{"server", "doctor", "--badflag"}, want: "usage: factory server doctor --config <absolute-path>"},
		{name: "server keeps required config validation", args: []string{"server"}, want: "usage: factory server --config <absolute-path>"},
		{name: "issue-poller keeps required config validation", args: []string{"issue-poller", "--config"}, want: "usage: factory issue-poller --config <absolute-path>"},
		{name: "known REST command keeps option validation", args: []string{"rest", "operations", "--badflag"}, want: "invalid REST client options (try factory rest help)"},
		{name: "known REST command keeps required config validation", args: []string{"rest", "operations"}, want: "REST client config is unavailable or not private"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(tc.args, strings.NewReader(""), &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run(%v) error=%v, want %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestIssuePollerUnknownCommandIsDiagnosedBeforeConfigValidation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "missing-config-home"))
	var out bytes.Buffer
	err := run([]string{"issue-poller", "unknown"}, strings.NewReader(""), &out)
	if err == nil || err.Error() != `unknown issue-poller command "unknown" (try factory issue-poller help)` {
		t.Fatalf("unknown issue-poller command error = %v", err)
	}
}

func TestVersionRejectsExtraArguments(t *testing.T) {
	var out bytes.Buffer
	err := run([]string{"version", "extra"}, strings.NewReader(""), &out)
	if err == nil || err.Error() != "version does not accept extra arguments" {
		t.Fatalf("run(version extra) error = %v, want version extra-argument diagnostic", err)
	}
}

func TestIssuePollerCommandRequiresAbsoluteStrictConfigPath(t *testing.T) {
	for _, args := range [][]string{{"relative.json"}, {"--config", "relative.json"}, {"--config", "/etc/factory/poller.json", "extra"}} {
		if _, err := parseIssuePollerOptions(args); err == nil {
			t.Errorf("parseIssuePollerOptions(%v) unexpectedly succeeded", args)
		}
	}
	if got, err := parseIssuePollerOptions([]string{"--config", "/etc/factory/poller.json"}); err != nil || got != "/etc/factory/poller.json" {
		t.Fatalf("parseIssuePollerOptions=(%q,%v)", got, err)
	}
}

func TestInstalledServerBackupCommands(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	for _, tc := range []struct{ args, want string }{
		{"backup", "no server here"}, {"backup --wait 0s --destination backups", "no server here"}, {"backup --wait -1s", "usage: factory server backup"}, {"restore --recover", "no server here"}, {"restore --replace --recover", "usage: factory server restore"}, {"restore --replace missing", "open backup file"}, {"restore --help", "factory server restore --recover"}, {"backup --help", "factory server backup [--destination"},
	} {
		var out bytes.Buffer
		err := run(strings.Fields("server "+tc.args), strings.NewReader(""), &out)
		if err != nil {
			out.WriteString(err.Error())
		}
		if !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "make ") {
			t.Errorf("%s: %s", tc.args, out.String())
		}
	}
}

func TestServerBackupCommandRequiresExactConfigAndDestinationSyntax(t *testing.T) {
	for _, args := range [][]string{
		{"server", "backup", "--config"},
		{"server", "backup", "--config", "relative.json", "--destination", "/tmp/backup.db"},
		{"server", "backup", "--config", "/tmp/server.json", "--destination", "relative.db"},
		{"server", "backup", "--destination", "/tmp/backup.db", "--config", "/tmp/server.json"},
		{"server", "backup", "--config", "/tmp/server.json", "--destination", "/tmp/backup.db", "extra"},
	} {
		var out bytes.Buffer
		err := run(args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), "usage: factory server backup --config <absolute-path> --destination <absolute-path>") {
			t.Errorf("run(%v) error=%v, want strict syntax error", args, err)
		}
	}
}

func TestServerBackupAndBundleRejectPostgresConfiguration(t *testing.T) {
	root := t.TempDir()
	config := `{"mode":"local_process","repositories":{"trusted":"/srv/trusted"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"api_key_file":"/run/key","principals":[{"id":"operator","role":"operator","token_file":"/run/verifier","enabled":true}],"persistence":{"backend":"postgres","dsn":"postgres://factory:secret@localhost/factory"}}`
	configPath := filepath.Join(root, "server.json")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"server", "backup", "--config", configPath, "--destination", filepath.Join(root, "backup.db")},
		{"server", "bundle", "create", "--config", configPath, "--destination", filepath.Join(root, "bundle.tar.gz")},
	} {
		var out bytes.Buffer
		err := run(args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), "configured SQLite persistence") {
			t.Errorf("run(%v) error=%v, want explicit SQLite-only rejection", args, err)
		}
		if strings.Contains(fmt.Sprint(err), "secret") {
			t.Errorf("run(%v) leaked PostgreSQL DSN credentials", args)
		}
	}
}

func TestServerBackupCommandCreatesSQLiteBackupWithoutLaunchingServer(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(dir, "repo")
	if err := os.Mkdir(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "Test"}} {
		command := exec.Command("git", append([]string{"-C", repository}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	config := restserver.DefaultConfig()
	config.Harness = restserver.HarnessConfig{Executable: "pi", Args: []string{"{task}", "{system_prompt}"}}
	config.Repositories = map[string]string{"trusted": repository}
	config.APIKeyFile = filepath.Join(dir, "api-key")
	config.Principals = []restserver.PrincipalConfig{{ID: "backup-operator", Role: "operator", TokenFile: filepath.Join(dir, "backup-verifier.json"), Enabled: true}}
	config.Persistence = restserver.PersistenceConfig{Backend: restserver.PersistenceBackendSQLite, Path: filepath.Join(dir, "jobs.db")}
	configPath := filepath.Join(dir, "server.json")
	configData, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, configData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Persistence.Path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(config.Persistence.Path, restjobs.Config{QueueCapacity: config.Limits.QueueCapacity, MaxConcurrentJobs: config.Limits.Workers, MaxRecords: config.Limits.MaxRecords, MaxEventsPerJob: config.Limits.MaxEventsPerJob, MaxTaskBytes: config.Limits.TaskBytes, RegistryBytes: config.Limits.RegistryBytes})
	if err != nil {
		t.Fatal(err)
	}
	job, _, err := store.Admit("queued", restjobs.Request{Repository: "trusted", Task: "must remain queued"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		_ = store.CloseStore()
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "backup.db")
	var out bytes.Buffer
	args := []string{"server", "backup", "--config", configPath, "--destination", destination}
	if err := run(args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("run(%v): %v", args, err)
	}
	restored, err := restjobs.OpenSQLiteStore(destination, restjobs.Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 4})
	if err != nil {
		t.Fatalf("open created backup: %v", err)
	}
	defer restored.CloseStore()
	got, err := restored.Get(job.ID)
	if err != nil || got.Status != restjobs.StatusRunning {
		t.Fatalf("backup changed running job state: (%+v, %v); want running state preserved", got, err)
	}
}

func TestServerDoctorProcessIsLocalOnlyAndReadOnly(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "factory")
	build := exec.Command("go", "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build factory CLI: %v\n%s", err, output)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	repository := filepath.Join(root, "repo")
	if err := os.Mkdir(repository, 0o700); err != nil {
		t.Fatal(err)
	}
	repository, err := filepath.EvalSymlinks(repository)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "Test"}} {
		command := exec.Command("git", append([]string{"-C", repository}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	apiKey := filepath.Join(root, "api-key")
	providerToken := filepath.Join(root, "provider-token")
	for _, path := range []string{apiKey, providerToken} {
		if err := os.WriteFile(path, []byte("preflight-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	harness := filepath.Join(root, "harness")
	if err := os.WriteFile(harness, []byte("do not execute"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := restserver.DefaultConfig()
	config.Repositories = map[string]string{"private-alias": repository}
	config.Harness = restserver.HarnessConfig{Executable: harness, Args: []string{"{system_prompt}", "{task}"}}
	config.APIKeyFile = apiKey
	verifierPath := filepath.Join(root, "operator-verifier.json")
	verifierToken := []byte("doctor-operator-token")
	digest := sha256.Sum256(verifierToken)
	verifierData, err := json.Marshal(struct {
		Version    int `json:"version"`
		Principals []struct {
			ID          string `json:"id"`
			TokenSHA256 string `json:"token_sha256"`
		} `json:"principals"`
	}{Version: 1, Principals: []struct {
		ID          string `json:"id"`
		TokenSHA256 string `json:"token_sha256"`
	}{{ID: "doctor-operator", TokenSHA256: hex.EncodeToString(digest[:])}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(verifierPath, verifierData, 0o600); err != nil {
		t.Fatal(err)
	}
	config.Principals = []restserver.PrincipalConfig{{ID: "doctor-operator", Role: "operator", TokenFile: verifierPath, Enabled: true}}
	config.Provider = restserver.ProviderConfig{Backend: "github", TokenFile: providerToken, BaseBranch: "main", Repositories: map[string]string{"private-alias": "acme/private-repo"}}
	config.Persistence = restserver.PersistenceConfig{Backend: restserver.PersistenceBackendSQLite, Path: filepath.Join(root, "sqlite", "jobs.db")}
	if err := os.Mkdir(filepath.Dir(config.Persistence.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "server.json")
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(repository, "sentinel")
	if err := os.WriteFile(sentinel, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		configPath  string
		want        []string
		omit        []string
		wantFailure bool
	}{
		{name: "valid", configPath: configPath, want: []string{"config: valid", "local prerequisites: available", "provider reachability: not tested", "database, listener, and workflow: not started"}, omit: []string{root, "preflight-secret", "private-repo"}},
		{name: "missing config", configPath: filepath.Join(root, "missing-secret-config-path.json"), want: []string{"config: invalid"}, omit: []string{root, "missing-secret-config-path"}, wantFailure: true},
		{name: "malformed config", configPath: filepath.Join(root, "malformed.json"), want: []string{"config: invalid"}, omit: []string{root}, wantFailure: true},
		{name: "unreadable config target", configPath: filepath.Join(root, "config-directory"), want: []string{"config: invalid"}, omit: []string{root}, wantFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "malformed config" {
				if err := os.WriteFile(tc.configPath, []byte(`{"api_key_file":"secret-config-value"`), 0o600); err != nil {
					t.Fatal(err)
				}
				tc.omit = append(tc.omit, "secret-config-value")
			}
			if tc.name == "unreadable config target" {
				if err := os.Mkdir(tc.configPath, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.Command(binary, "server", "doctor", "--config", tc.configPath)
			command.Env = append(os.Environ(), "XDG_CONFIG_HOME="+filepath.Join(root, "xdg-config"), "XDG_STATE_HOME="+filepath.Join(root, "xdg-state"))
			output, err := command.CombinedOutput()
			if (err != nil) != tc.wantFailure {
				t.Fatalf("doctor error = %v; output=%s", err, output)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(output), want) {
					t.Errorf("output missing %q: %s", want, output)
				}
			}
			for _, omitted := range tc.omit {
				if strings.Contains(string(output), omitted) {
					t.Errorf("output leaked %q: %s", omitted, output)
				}
			}
		})
	}
	missingConfig := config
	missingConfig.APIKeyFile = filepath.Join(root, "missing-api-key-secret-path")
	missingConfig.Provider.TokenFile = filepath.Join(root, "missing-provider-token-secret-path")
	missingConfig.Persistence.Path = filepath.Join(root, "missing-sqlite-parent-secret-path", "jobs.db")
	missingConfigPath := filepath.Join(root, "missing-targets.json")
	missingData, err := json.Marshal(missingConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(missingConfigPath, missingData, 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(binary, "server", "doctor", "--config", missingConfigPath)
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("preflight with missing local targets succeeded: %s", output)
	}
	for _, want := range []string{"api_key_file: unavailable or invalid", "provider.token_file: unavailable or invalid", "persistence.path: unavailable or unsafe", "provider reachability: not tested"} {
		if !strings.Contains(string(output), want) {
			t.Errorf("missing-target output missing %q: %s", want, output)
		}
	}
	for _, secretPath := range []string{missingConfig.APIKeyFile, missingConfig.Provider.TokenFile, filepath.Dir(missingConfig.Persistence.Path)} {
		if strings.Contains(string(output), secretPath) {
			t.Errorf("preflight output exposed configured path %q: %s", secretPath, output)
		}
	}
	dsnConfig := config
	dsnConfig.Persistence = restserver.PersistenceConfig{Backend: restserver.PersistenceBackendPostgres, DSNFile: filepath.Join(root, "missing-dsn-secret-path")}
	dsnConfigPath := filepath.Join(root, "missing-dsn.json")
	dsnData, err := json.Marshal(dsnConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dsnConfigPath, dsnData, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err = exec.Command(binary, "server", "doctor", "--config", dsnConfigPath).CombinedOutput()
	if err == nil {
		t.Fatalf("preflight with a missing dsn_file succeeded: %s", output)
	}
	if !strings.Contains(string(output), "local prerequisite: persistence.dsn_file: unavailable or invalid") || strings.Contains(string(output), "missing-dsn-secret-path") || strings.Contains(string(output), root) {
		t.Errorf("missing dsn_file output must name the field only: %s", output)
	}
	if err := os.WriteFile(dsnConfig.Persistence.DSNFile, []byte("postgres://factory:dsn-file-secret@localhost/factory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err = exec.Command(binary, "server", "doctor", "--config", dsnConfigPath).CombinedOutput()
	if err != nil || strings.Contains(string(output), "persistence.dsn_file") || strings.Contains(string(output), "dsn-file-secret") {
		t.Errorf("preflight with a readable dsn_file: err=%v output=%s", err, output)
	}
	if _, err := os.Stat(missingConfig.Persistence.Path); !os.IsNotExist(err) {
		t.Fatalf("preflight created SQLite file: stat error=%v", err)
	}
	if entries, err := os.ReadDir(filepath.Dir(config.Persistence.Path)); err != nil || len(entries) != 0 {
		t.Fatalf("preflight changed configured SQLite directory: entries=%v err=%v", entries, err)
	}
	if _, err := os.Stat(filepath.Dir(missingConfig.Persistence.Path)); !os.IsNotExist(err) {
		t.Fatalf("preflight created SQLite parent: stat error=%v", err)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "unchanged" {
		t.Fatalf("preflight changed repository sentinel: data=%q err=%v", data, err)
	}
	if err := os.Chmod(apiKey, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(providerToken, 0o644); err != nil {
		t.Fatal(err)
	}
	insecureConfig := filepath.Join(root, "insecure-targets.json")
	if err := os.WriteFile(insecureConfig, data, 0o600); err != nil {
		t.Fatal(err)
	}
	command = exec.Command(binary, "server", "doctor", "--config", insecureConfig)
	output, err = command.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "api_key_file: unavailable or invalid") || !strings.Contains(string(output), "provider.token_file: unavailable or invalid") {
		t.Fatalf("preflight did not reject broadly readable secrets: err=%v output=%s", err, output)
	}
	for _, path := range []string{filepath.Join(root, "xdg-config"), filepath.Join(root, "xdg-state"), filepath.Join(root, "tool-invoked")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("preflight created or executed into %q: stat error=%v", path, err)
		}
	}
}

func TestWorkerCommandRequiresExactAbsoluteConfigSyntax(t *testing.T) {
	for _, args := range [][]string{{"worker"}, {"worker", "--config", "relative.json"}, {"worker", "--config", "/tmp/config.json", "extra"}} {
		if err := run(args, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "factory worker --config") {
			t.Errorf("run(%v) error=%v, want worker usage", args, err)
		}
	}
}

func TestWorkerCommandRejectsInvalidWorkerConfigBeforeRuntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.json")
	config := `{"mode":"local_process","repositories":{"trusted":"/srv/trusted"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"persistence":{"backend":"sqlite","path":"/tmp/jobs.db"}}`
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"worker", "--config", path}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "worker mode requires PostgreSQL persistence") {
		t.Fatalf("worker with SQLite config error=%v, want PostgreSQL-only validation before runtime", err)
	}

	path = filepath.Join(t.TempDir(), "missing-controller.json")
	config = `{"mode":"local_process","repositories":{"trusted":"/srv/trusted"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}}`
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"worker", "--config", path}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "worker mode requires worker_controller configuration") {
		t.Fatalf("worker without controller config error=%v", err)
	}
}

func TestServerCommandRequiresExactAbsoluteConfigSyntax(t *testing.T) {
	for _, args := range [][]string{
		{"server"},
		{"server", "--config"},
		{"server", "--config", "relative.json"},
		{"server", "relative.json", "--config"},
		{"server", "--config=/tmp/server.json"},
		{"server", "--config", "/tmp/server.json", "extra"},
	} {
		var out bytes.Buffer
		err := run(args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), "usage: factory server --config <absolute-path>") {
			t.Errorf("run(%v) error=%v, want strict syntax error", args, err)
		}
	}
}

func TestRootCommandArgumentErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown", args: []string{"bogus"}, want: `unknown command "bogus" (try factory help)`},
		{name: "unknown with args", args: []string{"bogus", "arg"}, want: `unknown command "bogus" (try factory help)`},
		{name: "version extra", args: []string{"version", "extra"}, want: "version does not accept extra arguments"},
		{name: "help extra", args: []string{"help", "extra"}, want: "help does not accept extra arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(tc.args, strings.NewReader(""), &out)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("run(%v) error = %v, want %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestHelpStylingRequiresTTYColorAndWideEnoughTerminal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		width    int
		terminal bool
		noColor  bool
		wantANSI bool
	}{
		{name: "wide tty", width: 80, terminal: true, wantANSI: true},
		{name: "buffer", width: 80, wantANSI: false},
		{name: "pipe", width: 80, terminal: false, wantANSI: false},
		{name: "color disabled", width: 80, terminal: true, noColor: true, wantANSI: false},
		{name: "narrow tty", width: 39, terminal: true, wantANSI: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			printRootHelpWithOptions(&out, tc.width, tc.terminal, tc.noColor)
			got := strings.Contains(out.String(), "\033[")
			if got != tc.wantANSI {
				t.Fatalf("ANSI present=%t, want %t", got, tc.wantANSI)
			}
		})
	}
}

func TestForegroundContextStopsOnInterruptAndCanBeReleased(t *testing.T) {
	ctx, stop := foregroundContext()
	// Canceling the context releases signal.NotifyContext's signal resources.
	stop()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("stopped foreground context error = %v, want canceled", ctx.Err())
	}
}

func TestGatewayCommandRequiresAbsoluteConfigAndRefusesInvalidConfig(t *testing.T) {
	for _, args := range [][]string{{"gateway"}, {"gateway", "--config", "relative.json"}, {"gateway", "--config", "/tmp/gateway.json", "extra"}} {
		if err := run(args, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "factory gateway --config") {
			t.Errorf("run(%v) error=%v, want gateway usage", args, err)
		}
	}
	path := filepath.Join(t.TempDir(), "gateway.json")
	if err := os.WriteFile(path, []byte(`{"listen":":8080","admin_listen":":9090","admin_secret_file":"/missing","upstreams":{"anthropic":{}},"extra":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"gateway", "--config", path}, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "gateway config") {
		t.Fatalf("run(gateway) with an invalid config error=%v", err)
	}
	var out bytes.Buffer
	if err := run([]string{"gateway", "--help"}, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "factory gateway --config") {
		t.Fatalf("gateway help = %q, %v", out.String(), err)
	}
}
