package restserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkCopyDays(t *testing.T) {
	const raw = `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["-p","{system_prompt}","{task}"]},"api_key_file":"/run/secrets/api-key"`
	for _, tc := range []struct {
		extra string
		want  int
	}{{"", 7}, {`,"work_copy_days":1`, 1}, {`,"work_copy_days":0`, 0}, {`,"work_copy_days":366`, 0}} {
		c, err := LoadConfig(writeConfig(t, raw+tc.extra+"}"))
		if (err != nil) != (tc.want == 0) || c.WorkCopyDays != tc.want {
			t.Fatal(tc, err)
		}
	}
	for _, val := range []string{"365", "-1", "bad", "366", ""} {
		t.Setenv("FACTORY_WORK_COPY_DAYS", val)
		c, err := LoadConfig(writeConfig(t, raw+"}"))
		if val == "365" {
			if err != nil || c.WorkCopyDays != 365 {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "FACTORY_WORK_COPY_DAYS") {
			t.Fatal(val, err)
		}
	}
}
func TestLoadConfigAppliesConservativeDefaults(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["-p","{system_prompt}","{task}"]},"api_key_file":"/run/secrets/api-key"}`)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.ListenAddress != "127.0.0.1:8080" {
		t.Fatalf("default listener = %q, want loopback-only default", config.ListenAddress)
	}
	if len(config.VerificationChecks) != 0 {
		t.Fatalf("default verification checks = %#v, want none", config.VerificationChecks)
	}
	if config.Limits.RequestBodyBytes != 512<<10 || config.Limits.TaskBytes != 256<<10 || config.Limits.QueueCapacity != 32 || config.Limits.Workers != 2 || config.Limits.MaxRecords != 1000 || config.Limits.MaxEventsPerJob != 200 || config.Limits.RegistryBytes != 256<<20 || config.Limits.HarnessOutput != 1<<20 {
		t.Fatalf("unexpected defaults: %+v", config.Limits)
	}
	timeout, err := time.ParseDuration(config.Limits.JobTimeout)
	if err != nil || timeout != 30*time.Minute {
		t.Fatalf("default timeout = %q, %v", config.Limits.JobTimeout, err)
	}
	if config.Persistence.Backend != PersistenceBackendMemory {
		t.Fatalf("default persistence backend = %q, want %q", config.Persistence.Backend, PersistenceBackendMemory)
	}
	if config.Execution == nil || config.Execution.Mode != "local" {
		t.Fatalf("default execution = %+v, want local", config.Execution)
	}
}

func TestWebUIRequiresAnEnabledNamedOperatorAndCanBeDisabled(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"admin","role":"operator","token_file":"/run/admin.json","enabled":true}]`
	config, err := LoadConfig(writeConfig(t, `{`+base+`,"web_ui":{"enabled":true,"operator_id":"admin"}}`))
	if err != nil || !config.WebUI.Enabled || config.WebUI.OperatorID != "admin" {
		t.Fatalf("valid UI config=%+v err=%v", config.WebUI, err)
	}
	for _, document := range []string{
		`{"enabled":true,"operator_id":"missing"}`,
		`{"enabled":true}`,
		`{"enabled":false,"operator_id":"admin"}`,
		`{"enabled":"yes","operator_id":"admin"}`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+`,"web_ui":`+document+`}`)); err == nil {
			t.Errorf("LoadConfig accepted invalid web_ui %s", document)
		}
	}
	disabled, err := LoadConfig(writeConfig(t, `{`+base+`}`))
	if err != nil || disabled.WebUI.Enabled {
		t.Fatalf("omitted web_ui should stay disabled: %+v err=%v", disabled.WebUI, err)
	}
}

func TestLocalReadOnlyPreviewRequiresExplicitLoopbackAndWebUI(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"admin","role":"operator","token_file":"/run/admin.json","enabled":true}]`
	for _, tc := range []struct {
		address string
		ui      string
		ok      bool
	}{
		{"127.0.0.1:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":true}`, true},
		{"[::1]:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":true}`, true},
		{"0.0.0.0:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":true}`, false},
		{"[::]:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":true}`, false},
		{"localhost:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":true}`, false},
		{"127.0.0.1:8080", `{"enabled":false,"local_read_only_preview":true}`, false},
		{"127.0.0.1:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":null}`, false},
		{"0.0.0.0:8080", `{"enabled":true,"operator_id":"admin","local_read_only_preview":false}`, true},
	} {
		_, err := LoadConfig(writeConfig(t, `{`+base+`,"listen_address":"`+tc.address+`","web_ui":`+tc.ui+`}`))
		if (err == nil) != tc.ok {
			t.Errorf("listen_address=%s web_ui=%s: err=%v, want accepted=%t", tc.address, tc.ui, err, tc.ok)
		}
	}
}

func TestLoadConfigAcceptsOptInParallelSubtasks(t *testing.T) {
	for _, tc := range []struct {
		name            string
		parallel        string
		wantConcurrency int
	}{
		{"default concurrency", `{"enabled":true}`, 4},
		{"minimum concurrency", `{"enabled":true,"max_concurrency":1}`, 1},
		{"bounded concurrency", `{"enabled":true,"max_concurrency":2}`, 2},
		{"maximum concurrency", `{"enabled":true,"max_concurrency":8}`, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","parallel_subtasks":`+tc.parallel+`}`)
			config, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig() rejected parallel_subtasks: %v", err)
			}
			if config.ParallelSubtasks == nil || !config.ParallelSubtasks.Enabled {
				t.Fatalf("parallel subtasks = %+v, want enabled", config.ParallelSubtasks)
			}
			concurrency := 4
			if config.ParallelSubtasks.MaxConcurrency != nil {
				concurrency = *config.ParallelSubtasks.MaxConcurrency
			}
			if concurrency != tc.wantConcurrency {
				t.Fatalf("parallel concurrency = %d, want %d", concurrency, tc.wantConcurrency)
			}
		})
	}
}

func TestLoadConfigRejectsInvalidParallelSubtasksConfig(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key"`
	for _, parallel := range []string{
		`{"enabled":true,"max_concurrency":0}`,
		`{"enabled":true,"max_concurrency":9}`,
		`{"enabled":true,"max_concurrency":null}`,
		`{"enabled":true,"extra":true}`,
		`{"enabled":"yes"}`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+`,"parallel_subtasks":`+parallel+`}`)); err == nil {
			t.Errorf("LoadConfig() accepted parallel_subtasks %s", parallel)
		}
	}
}

func TestControlPlaneConfigRequiresPostgresAndDisabledWorkers(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","workers_enabled":false,"persistence":{"backend":"postgres","dsn":"postgres://factory:secret@localhost/factory"}`
	config, err := LoadControlPlaneConfig(writeConfig(t, `{`+base+`}`))
	if err != nil || config.Persistence.Backend != PersistenceBackendPostgres || config.WorkersEnabledValue() {
		t.Fatalf("LoadControlPlaneConfig()=(%+v,%v), want PostgreSQL with workers disabled", config.Persistence, err)
	}
	for _, document := range []string{
		strings.Replace(base, `"workers_enabled":false`, `"workers_enabled":true`, 1),
		strings.Replace(base, `"persistence":{"backend":"postgres","dsn":"postgres://factory:secret@localhost/factory"}`, `"persistence":{"backend":"sqlite","path":"/var/lib/factory/jobs.db"}`, 1),
	} {
		if _, err := LoadControlPlaneConfig(writeConfig(t, `{`+document+`}`)); err == nil {
			t.Errorf("LoadControlPlaneConfig accepted invalid control plane config %s", document)
		}
	}
}

func TestLoadConfigMapsNamedPrincipalConfiguration(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"submit-bot","role":"submitter","token_file":"/run/submit-verifier.json","enabled":true},{"id":"disabled-operator","role":"operator","token_file":"/run/disabled-verifier.json","enabled":false},{"id":"admin","role":"operator","token_file":"/run/admin-verifier.json","enabled":true}]}`)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Principals) != 3 || config.Principals[0] != (PrincipalConfig{ID: "submit-bot", Role: "submitter", TokenFile: "/run/submit-verifier.json", Enabled: true}) || config.Principals[1].Enabled || config.Principals[2].Role != "operator" {
		t.Fatalf("principals = %+v, want exact identity, role, path, enabled mapping", config.Principals)
	}
}

func TestLoadConfigRequiresNamedOperatorEvenWithLegacyKey(t *testing.T) {
	base := `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key"}`
	for _, document := range []string{
		strings.TrimSuffix(base, "}") + `,"principals":[]}`,
		strings.TrimSuffix(base, "}") + `,"principals":[{"id":"submitter","role":"submitter","token_file":"/run/token","enabled":true}]}`,
		strings.TrimSuffix(base, "}") + `,"principals":[{"id":"operator","role":"operator","token_file":"/run/token","enabled":false}]}`,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Errorf("LoadConfig accepted configuration without an enabled named operator")
		}
	}
}

func TestLoadConfigRejectsInvalidNamedPrincipals(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key"`
	for _, value := range []string{
		`[{"id":"same","role":"operator","token_file":"/run/a","enabled":true},{"id":"same","role":"submitter","token_file":"/run/b","enabled":true}]`,
		`[{"id":"bad id","role":"operator","token_file":"/run/a","enabled":true}]`,
		`[{"id":"admin","role":"owner","token_file":"/run/a","enabled":true}]`,
		`[{"id":"legacy-shared","role":"operator","token_file":"/run/a","enabled":true}]`,
		`[{"id":"admin","role":"operator","token_file":"relative","enabled":true}]`,
		`[{"id":"admin","role":"operator","token_file":"/run/a","enabled":false}]`,
		`[{"id":"submit","role":"submitter","token_file":"/run/a","enabled":true}]`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+`,"principals":`+value+`}`)); err == nil {
			t.Errorf("LoadConfig accepted principals %s", value)
		}
	}
}

func TestLoadControlPlaneConfigRequiresPostgresAndExplicitlyDisabledWorkers(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","workers_enabled":false`
	valid := writeConfig(t, `{`+base+`,"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}}`)
	config, err := LoadControlPlaneConfig(valid)
	if err != nil || config.Persistence.Backend != PersistenceBackendPostgres || config.WorkersEnabledValue() {
		t.Fatalf("LoadControlPlaneConfig() = (%+v, %v), want PostgreSQL with workers disabled", config, err)
	}

	for name, document := range map[string]string{
		"workers omitted defaults enabled": `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}}`,
		"workers enabled":                  `{` + strings.Replace(base, `"workers_enabled":false`, `"workers_enabled":true`, 1) + `,"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}}`,
		"memory persistence":               `{` + base + `,"persistence":{"backend":"memory"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if !json.Valid([]byte(document)) {
				t.Fatal("control-plane rejection fixture must be valid JSON")
			}
			if _, err := LoadControlPlaneConfig(writeConfig(t, document)); err == nil {
				t.Fatal("LoadControlPlaneConfig() accepted non-control-plane config")
			}
		})
	}
}

func TestWorkerControllerConfigIsWorkerOnlyAndRequiresHTTPSAndAbsoluteTLSPaths(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}`
	validController := `"worker_controller":{"base_url":"https://controller.example:8443","client_cert_file":"/run/worker.crt","client_key_file":"/run/worker.key","server_ca_file":"/run/controller-ca.crt"}`
	config, err := LoadWorkerConfig(writeConfig(t, `{`+base+`,`+validController+`}`))
	if err != nil || config.WorkerController == nil || config.WorkerController.BaseURL != "https://controller.example:8443" {
		t.Fatalf("LoadWorkerConfig()=(%+v,%v), want configured worker controller", config.WorkerController, err)
	}
	for _, controller := range []string{
		`{"base_url":"http://controller.example","client_cert_file":"/run/cert","client_key_file":"/run/key","server_ca_file":"/run/ca"}`,
		`{"base_url":"https://user:password@controller.example","client_cert_file":"/run/cert","client_key_file":"/run/key","server_ca_file":"/run/ca"}`,
		`{"base_url":"https://controller.example/path?token=x","client_cert_file":"/run/cert","client_key_file":"/run/key","server_ca_file":"/run/ca"}`,
		`{"base_url":"https://controller.example","client_cert_file":"relative","client_key_file":"/run/key","server_ca_file":"/run/ca"}`,
		`{"base_url":"https://controller.example","client_cert_file":"/run/cert","client_key_file":"/run/key"}`,
		`{"base_url":"https://controller.example","client_cert_file":"/run/cert","client_key_file":"/run/key","server_ca_file":"/run/ca","heartbeat_interval":"1s"}`,
	} {
		if _, err := LoadWorkerConfig(writeConfig(t, `{`+base+`,"worker_controller":`+controller+`}`)); err == nil {
			t.Errorf("LoadWorkerConfig() accepted worker_controller %s", controller)
		}
	}
	if _, err := LoadWorkerConfig(writeConfig(t, `{`+base+`}`)); err == nil {
		t.Fatal("worker config without worker_controller was accepted")
	}
	serverConfig := strings.Replace(base, `,"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}`, `,"api_key_file":"/run/key","principals":[{"id":"admin","role":"operator","token_file":"/run/admin.json","enabled":true}],"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}`, 1)
	if _, err := LoadConfig(writeConfig(t, `{`+serverConfig+`,`+validController+`}`)); err == nil {
		t.Fatal("factory server config accepted client-only worker_controller settings")
	}
}

func TestLoadWorkerConfigDoesNotRequireCallerCredentialsButKeepsStrictConfig(t *testing.T) {
	config, err := LoadWorkerConfig(writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/secret/api-key","principals":[{"id":"unused","role":"operator","token_file":"/secret/verifier","enabled":true}],"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"},"worker_controller":{"base_url":"https://controller.example","client_cert_file":"/secret/worker.crt","client_key_file":"/secret/worker.key","server_ca_file":"/secret/controller-ca.crt"}}`))
	if err != nil || config.APIKeyFile != "" || len(config.Principals) != 0 {
		t.Fatalf("worker-only config=(%+v,%v)", config, err)
	}
	if err := config.ValidateServerAuth(); err == nil {
		t.Fatal("worker-only config unexpectedly passed API auth validation")
	}
	if _, err := LoadConfig(writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"persistence":{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}}`)); err == nil {
		t.Fatal("server config accepted without caller authentication")
	}
}

func TestExecutionModeCompatibilityGate(t *testing.T) {
	base := `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key"}`
	for _, tc := range []struct {
		name          string
		execution     string
		persistence   string
		wantBackend   string
		wantExecution string
		wantError     string
	}{
		{"omitted mode defaults to local memory", "", `{"backend":"memory"}`, PersistenceBackendMemory, "local", ""},
		{"local memory", `,"execution":{"mode":"local"}`, `{"backend":"memory"}`, PersistenceBackendMemory, "local", ""},
		{"local SQLite", `,"execution":{"mode":"local"}`, `{"backend":"sqlite","path":"/var/lib/factory/jobs.db"}`, PersistenceBackendSQLite, "local", ""},
		{"local PostgreSQL", `,"execution":{"mode":"local"}`, `{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}`, PersistenceBackendPostgres, "local", ""},
		{"Kubernetes memory rejected", `,"execution":{"mode":"kubernetes"}`, `{"backend":"memory"}`, PersistenceBackendMemory, "kubernetes", "execution.mode kubernetes requires PostgreSQL persistence"},
		{"Kubernetes SQLite rejected", `,"execution":{"mode":"kubernetes"}`, `{"backend":"sqlite","path":"/var/lib/factory/jobs.db"}`, PersistenceBackendSQLite, "kubernetes", "execution.mode kubernetes requires PostgreSQL persistence"},
		{"Kubernetes PostgreSQL unavailable", `,"execution":{"mode":"kubernetes"}`, `{"backend":"postgres","dsn":"postgres://worker:secret@localhost/factory"}`, PersistenceBackendPostgres, "kubernetes", "Kubernetes execution is not implemented"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := strings.TrimSuffix(base, "}") + tc.execution + `,"persistence":` + tc.persistence + `}`
			config, err := LoadConfig(writeConfig(t, root))
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("LoadConfig() error = %v, want %q", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig() error = %v", err)
			}
			if config.Execution == nil || config.Execution.Mode != tc.wantExecution || config.Persistence.Backend != tc.wantBackend {
				t.Fatalf("execution=%+v persistence=%+v, want mode %q and backend %q", config.Execution, config.Persistence, tc.wantExecution, tc.wantBackend)
			}
		})
	}
}

func TestLoadConfigRejectsInvalidOrIncompleteExecutionSelector(t *testing.T) {
	base := `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key"}`
	for _, execution := range []string{
		`{}`, `{"mode":"docker"}`, `{"mode":"local","extra":true}`, `{"mode":"local","mode":"kubernetes"}`, `{"extra":"value"}`, `[]`, `null`,
	} {
		if _, err := LoadConfig(writeConfig(t, strings.TrimSuffix(base, "}")+`,"execution":`+execution+`}`)); err == nil {
			t.Errorf("LoadConfig() accepted execution selector %s", execution)
		}
	}
	for _, field := range []string{`"mode":"local","Mode":"kubernetes"`, `"mode":null`} {
		if _, err := LoadConfig(writeConfig(t, strings.TrimSuffix(base, "}")+`,"execution":{`+field+`}}`)); err == nil {
			t.Errorf("LoadConfig() accepted invalid execution object field %s", field)
		}
	}
}

func TestLoadConfigSelectsMemoryPersistenceExplicitly(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":{"backend":"memory"}}`)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.Persistence.Backend != PersistenceBackendMemory {
		t.Fatalf("persistence backend = %q, want %q", config.Persistence.Backend, PersistenceBackendMemory)
	}
}

func TestLoadConfigAcceptsSQLitePersistenceWithAbsoluteFilePath(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":{"backend":"sqlite","path":"/var/lib/factory/jobs.db"}}`)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.Persistence.Backend != PersistenceBackendSQLite || config.Persistence.Path != "/var/lib/factory/jobs.db" {
		t.Fatalf("persistence = %+v, want explicit SQLite path", config.Persistence)
	}
}

func TestLoadConfigRejectsSQLitePersistenceWithoutPath(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":{"backend":"sqlite"}}`)
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "persistence.path") {
		t.Fatalf("LoadConfig() error = %v, want persistence path error", err)
	}
}

func TestLoadConfigRejectsSQLiteRelativePathAndMismatchedPersistenceFields(t *testing.T) {
	for _, persistence := range []string{`{"backend":"sqlite","path":"jobs.db"}`, `{"backend":"memory","path":"/tmp/jobs.db"}`, `{"backend":"memory","dsn":"postgres://user:secret@localhost/jobs"}`, `{"backend":"sqlite","path":"/tmp/jobs.db","dsn":"postgres://user:secret@localhost/jobs"}`, `{"backend":"postgres","path":"/tmp/jobs.db","dsn":"postgres://user:secret@localhost/jobs"}`} {
		path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":`+persistence+`}`)
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "persistence") {
			t.Errorf("LoadConfig(%s) error = %v, want persistence validation error", persistence, err)
		}
	}
}

func TestLoadConfigAcceptsPostgresPersistenceAndSanitizesDSNErrors(t *testing.T) {
	validDSN := "postgres://factory:password-secret@localhost/factory?sslmode=disable"
	config, err := LoadConfig(writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":{"backend":"postgres","dsn":"`+validDSN+`"}}`))
	if err != nil {
		t.Fatalf("LoadConfig() rejected PostgreSQL persistence: %v", err)
	}
	if config.Persistence.Backend != PersistenceBackendPostgres || config.Persistence.DSN != validDSN || config.Persistence.Path != "" {
		t.Fatalf("persistence = %+v, want exact PostgreSQL DSN and no SQLite path", config.Persistence)
	}

	for _, persistence := range []string{
		`{"backend":"postgres"}`,
		`{"backend":"postgres","dsn":"not a valid connection string"}`,
		`{"backend":"postgres","dsn":"postgres://user:password-secret@localhost/%zz"}`,
		`{"backend":"postgres","dsn":"postgres://"}`,
		`{"backend":"postgres","dsn":"postgres://localhost"}`,
		`{"backend":"postgres","dsn":"postgresql://user:password-secret@localhost/factory?sslmode=%zz"}`,
	} {
		_, err := LoadConfig(writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":`+persistence+`}`))
		if err == nil || !strings.Contains(err.Error(), "persistence.dsn") {
			t.Errorf("LoadConfig(%s) error=%v, want sanitized DSN validation error", persistence, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("LoadConfig(%s) leaked DSN value: %v", persistence, err)
		}
	}
}

func TestLoadConfigReadsPostgresDSNFromPrivateFile(t *testing.T) {
	const dsn = "postgres://factory:dsn-file-secret@db.example/factory?sslmode=require"
	const base = `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":`
	dsnFile := filepath.Join(t.TempDir(), "postgres-dsn")
	if err := os.WriteFile(dsnFile, []byte(dsn+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadConfig(writeConfig(t, base+`{"backend":"postgres","dsn_file":"`+dsnFile+`"}}`))
	if err != nil {
		t.Fatalf("LoadConfig() rejected persistence.dsn_file: %v", err)
	}
	if config.Persistence.DSN != dsn || config.Persistence.DSNFile != "" {
		t.Fatalf("persistence = %+v, want the file's DSN without its trailing newline", config.Persistence)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("loaded config no longer validates: %v", err)
	}

	missing := filepath.Join(t.TempDir(), "absent-dsn")
	world := filepath.Join(t.TempDir(), "world-readable-dsn")
	if err := os.WriteFile(world, []byte(dsn), 0o644); err != nil {
		t.Fatal(err)
	}
	// WriteFile applies the umask; set the mode explicitly so the test does not depend on it.
	if err := os.Chmod(world, 0o644); err != nil {
		t.Fatal(err)
	}
	invalid := filepath.Join(t.TempDir(), "invalid-dsn")
	if err := os.WriteFile(invalid, []byte("mysql://user:dsn-file-secret@db/factory"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, persistence, want string }{
		{"both dsn and dsn_file", `{"backend":"postgres","dsn":"postgres://user:dsn-file-secret@localhost/factory","dsn_file":"` + dsnFile + `"}`, "set persistence.dsn or persistence.dsn_file, not both"},
		{"sqlite backend", `{"backend":"sqlite","path":"/var/lib/factory/jobs.db","dsn_file":"` + dsnFile + `"}`, "persistence.dsn and persistence.dsn_file are only valid with postgres backend"},
		{"memory backend", `{"backend":"memory","dsn_file":"` + dsnFile + `"}`, "persistence.dsn_file are only valid with their matching backend"},
		{"relative path", `{"backend":"postgres","dsn_file":"postgres-dsn"}`, "persistence.dsn_file must be an absolute path"},
		{"missing file", `{"backend":"postgres","dsn_file":"` + missing + `"}`, "persistence.dsn_file must be a private"},
		{"group or world readable file", `{"backend":"postgres","dsn_file":"` + world + `"}`, "persistence.dsn_file must be a private"},
		{"invalid DSN in file", `{"backend":"postgres","dsn_file":"` + invalid + `"}`, "persistence.dsn_file must be a PostgreSQL URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(writeConfig(t, base+tc.persistence+`}`))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadConfig() error = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "dsn-file-secret") || strings.Contains(err.Error(), filepath.Dir(missing)) || strings.Contains(err.Error(), filepath.Dir(dsnFile)) {
				t.Fatalf("error leaks the DSN or its path: %v", err)
			}
		})
	}
}

func TestLoadWorkerConfigReadsPostgresDSNFile(t *testing.T) {
	const dsn = "postgres://worker:dsn-file-secret@localhost/factory"
	dsnFile := filepath.Join(t.TempDir(), "postgres-dsn")
	if err := os.WriteFile(dsnFile, []byte(dsn), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadWorkerConfig(writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"persistence":{"backend":"postgres","dsn_file":"`+dsnFile+`"},"worker_controller":{"base_url":"https://controller.example","client_cert_file":"/secret/worker.crt","client_key_file":"/secret/worker.key","server_ca_file":"/secret/controller-ca.crt"}}`))
	if err != nil || config.Persistence.DSN != dsn {
		t.Fatalf("LoadWorkerConfig() = (%+v, %v), want the file's DSN", config.Persistence, err)
	}
}

func TestLoadConfigAcceptsGitHubProviderAndRejectsPartialProviderConfig(t *testing.T) {
	valid := `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","provider":{"backend":"github","token_file":"/run/secrets/provider","base_branch":"main","repositories":{"widget":"acme/widget"}}}`
	path := writeConfig(t, valid)
	config, err := LoadConfig(path)
	if err != nil || config.Provider.Backend != "github" || config.Provider.Repositories["widget"] != "acme/widget" {
		t.Fatalf("LoadConfig() = (%+v,%v)", config.Provider, err)
	}
	for _, provider := range []string{`{"backend":"github","token_file":"relative","base_branch":"main","repositories":{"widget":"acme/widget"}}`, `{"backend":"github","token_file":"/run/token","base_branch":"main","repositories":{"other":"acme/widget"}}`, `{"backend":"gitlab","token_file":"/run/token"}`} {
		bad := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","provider":`+provider+`}`)
		if _, err := LoadConfig(bad); err == nil {
			t.Errorf("provider config %s accepted", provider)
		}
	}
}

func TestRemoteWorkerAPIRequiresExplicitPostgresSecretConfiguration(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","persistence":{"backend":"postgres","dsn":"postgres://localhost/factory"}`
	valid, err := LoadConfig(writeConfig(t, `{`+base+`,"remote_worker_api":{"enabled":true,"secret_file":"/run/secrets/worker-api"}}`))
	if err != nil || valid.RemoteWorkerAPI == nil || !valid.RemoteWorkerAPI.Enabled || valid.RemoteWorkerAPI.SecretFile != "/run/secrets/worker-api" {
		t.Fatalf("valid remote worker config=(%+v,%v)", valid.RemoteWorkerAPI, err)
	}
	named, err := LoadConfig(writeConfig(t, `{`+base+`,"remote_worker_api":{"enabled":true,"secret_file":"/run/secrets/worker-api","certificate_file":"/run/server.crt"}}`))
	if err != nil || named.RemoteWorkerAPI.CertificateFile != "/run/server.crt" {
		t.Fatalf("remote worker config with a certificate=(%+v,%v)", named.RemoteWorkerAPI, err)
	}
	for _, document := range []string{
		`{"enabled":true}`,
		`{"enabled":true,"secret_file":"relative"}`,
		`{"enabled":true,"secret_file":"/run/secrets/worker-api","certificate_file":"relative"}`,
		`{"enabled":false,"certificate_file":"/run/server.crt"}`,
		`{"enabled":false,"secret_file":"/run/secrets/worker-api"}`,
		`{"enabled":true,"secret_file":"/run/secrets/worker-api","extra":true}`,
		`{"enabled":"yes","secret_file":"/run/secrets/worker-api"}`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+`,"remote_worker_api":`+document+`}`)); err == nil {
			t.Errorf("LoadConfig accepted remote_worker_api %s", document)
		}
	}
	if _, err := LoadConfig(writeConfig(t, `{`+base+`,"remote_worker_api":{"enabled":null}}`)); err == nil {
		t.Error("LoadConfig accepted null remote_worker_api.enabled")
	}
	for _, persistence := range []string{`"backend":"memory"`, `"backend":"sqlite","path":"/var/lib/factory/jobs.db"`} {
		config := strings.Replace(base, `"backend":"postgres","dsn":"postgres://localhost/factory"`, persistence, 1)
		if _, err := LoadConfig(writeConfig(t, `{`+config+`,"remote_worker_api":{"enabled":true,"secret_file":"/run/secrets/worker-api"}}`)); err == nil || !strings.Contains(err.Error(), "remote_worker_api requires PostgreSQL") {
			t.Errorf("non-PostgreSQL remote worker config error=%v", err)
		}
	}
}

func TestGitHubWebhookRequiresPostgresAndOwnerGenerations(t *testing.T) {
	base := `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"issue-owner","role":"submitter","token_file":"/run/owner-verifier","enabled":true},{"id":"admin","role":"operator","token_file":"/run/admin-verifier","enabled":true}],"persistence":{"backend":"sqlite","path":"/var/lib/factory/jobs.db"},"github_webhook":{"secret_file":"/run/secrets/github-webhook","trigger_label":"factory:ready","sources":{"acme/issues":"widget"},"owners":{"acme/issues":"issue-owner"},"owner_generations":{"acme/issues":1}}}`
	if _, err := LoadConfig(writeConfig(t, base)); err == nil || !strings.Contains(err.Error(), "github_webhook requires PostgreSQL persistence") {
		t.Fatalf("SQLite webhook config error=%v, want PostgreSQL requirement", err)
	}
	postgres := strings.Replace(base, `"backend":"sqlite","path":"/var/lib/factory/jobs.db"`, `"backend":"postgres","dsn":"postgres://localhost/factory"`, 1)
	missingGeneration := strings.Replace(postgres, `,"owner_generations":{"acme/issues":1}`, "", 1)
	if _, err := LoadConfig(writeConfig(t, missingGeneration)); err == nil || !strings.Contains(err.Error(), "owner_generations") {
		t.Fatalf("missing webhook generation error=%v", err)
	}
}

func TestLoadConfigValidatesGitHubIssueWebhookPrincipalMappingAndDurability(t *testing.T) {
	base := `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"issue-owner","role":"submitter","token_file":"/run/owner-verifier","enabled":true},{"id":"admin","role":"operator","token_file":"/run/admin-verifier","enabled":true}],"persistence":{"backend":"postgres","dsn":"postgres://localhost/factory"},"github_webhook":{"secret_file":"/run/secrets/github-webhook","trigger_label":"factory:ready","sources":{"acme/issues":"widget"},"owners":{"acme/issues":"issue-owner"},"owner_generations":{"acme/issues":1}}}`
	config, err := LoadConfig(writeConfig(t, base))
	mixed, mixedErr := LoadConfig(writeConfig(t, strings.Replace(base, `"sources":{"acme/issues"`, `"sources":{"Acme/Issues"`, 1)))
	if mixedErr != nil || mixed.GitHubWebhook.Owners["Acme/Issues"] != "issue-owner" || mixed.GitHubWebhook.Generations["Acme/Issues"] != 1 {
		t.Fatalf("mixed spelling: %v", mixedErr)
	}
	if err != nil || config.GitHubWebhook.Owners["acme/issues"] != "issue-owner" || config.GitHubWebhook.Sources["acme/issues"] != "widget" {
		t.Fatalf("valid GitHub webhook config=(%+v,%v)", config.GitHubWebhook, err)
	}
	for _, invalid := range []string{
		strings.Replace(base, `"backend":"postgres"`, `"backend":"memory"`, 1),
		strings.Replace(base, `"owners":{"acme/issues":"issue-owner"}`, `"owners":{"acme/issues":"missing"}`, 1),
		strings.Replace(base, `"sources":{"acme/issues":"widget"}`, `"sources":{"acme/unknown":"widget"}`, 1),
		strings.Replace(base, `"trigger_label":"factory:ready"`, `"trigger_label":" factory:ready"`, 1),
		strings.Replace(base, `"github_webhook":{"secret_file"`, `"github_webhook":{"unknown":true,"secret_file"`, 1),
	} {
		if _, err := LoadConfig(writeConfig(t, invalid)); err == nil {
			t.Errorf("invalid GitHub webhook config accepted: %s", invalid)
		}
	}
}

func TestLoadConfigParsesOperatorVerificationChecksWithoutShellParsing(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"verification_checks":[["go","test","./..."],["./scripts/check.sh","--strict mode"]],"api_key_file":"/run/secrets/key"}`)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"go", "test", "./..."}, {"./scripts/check.sh", "--strict mode"}}
	if len(config.VerificationChecks) != len(want) {
		t.Fatalf("verification checks = %#v, want %#v", config.VerificationChecks, want)
	}
	for i := range want {
		if strings.Join(config.VerificationChecks[i], "\x00") != strings.Join(want[i], "\x00") {
			t.Fatalf("verification check %d = %#v, want exact argv %#v", i, config.VerificationChecks[i], want[i])
		}
	}
}

func TestLoadConfigAcceptsBoundedOverrides(t *testing.T) {
	path := writeConfig(t, `{"mode":"local_process","listen_address":"0.0.0.0:65535","repositories":{"repo_1":"/tmp/checkout"},"harness":{"executable":"/usr/bin/pi","args":["{task}","{system_prompt}"]},"api_key_file":"/tmp/key","limits":{"request_body_bytes":2097152,"task_bytes":262144,"queue_capacity":1024,"workers":64,"max_records":1000,"max_events_per_job":200,"registry_bytes":268435456,"job_timeout":"24h","harness_output_bytes":16777216}}`)
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.ListenAddress != "0.0.0.0:65535" {
		t.Fatalf("explicit listener override = %q", config.ListenAddress)
	}
	if config.Limits.RequestBodyBytes != maxRequestBodyBytes || config.Limits.Workers != maxWorkers || config.Limits.TaskBytes != maxTaskBytes || config.Limits.MaxRecords != maxRecords || config.Limits.MaxEventsPerJob != maxEventsPerJob || config.Limits.RegistryBytes != maxRegistryBytes {
		t.Fatalf("configured upper-bound settings were not retained: %+v", config.Limits)
	}
}

func TestLoadConfigReportsSanitizedFieldForWrongTypes(t *testing.T) {
	valid := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"api_key_file":"/run/key"`
	cases := []struct {
		name, json, field, secret string
	}{
		{"root credential field", `{` + strings.Replace(valid, `"api_key_file":"/run/key"`, `"api_key_file":["api-secret-value"]`, 1) + `}`, "api_key_file", "api-secret-value"},
		{"provider credential field", `{` + valid + `,"provider":{"backend":"github","token_file":["provider-secret-value"],"base_branch":"main","repositories":{"widget":"acme/widget"}}}`, "provider.token_file", "provider-secret-value"},
		{"named verifier path", `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"api_key_file":"/run/key","principals":[{"id":"operator","role":"operator","token_file":["verifier-secret-path"],"enabled":true}]}`, "token_file", "verifier-secret-path"},
		{"SQLite field", `{` + valid + `,"persistence":{"backend":"sqlite","path":["database-path"]}}`, "persistence.path", "database-path"},
		{"PostgreSQL DSN field", `{` + valid + `,"persistence":{"backend":"postgres","dsn":["postgres://user:password-secret@host/db"]}}`, "persistence.dsn", "password-secret"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(writeConfig(t, tc.json))
			if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), "invalid type") {
				t.Fatalf("LoadConfig() error = %v, want sanitized invalid-type diagnostic for %s", err, tc.field)
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("LoadConfig() error exposed config value: %v", err)
			}
		})
	}
}

func TestLoadConfigRejectsStrictSchemaViolations(t *testing.T) {
	valid := `"mode":"local_process","listen_address":"127.0.0.1:8080","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{task}","{system_prompt}"]},"api_key_file":"/run/key"`
	cases := []struct {
		name string
		json string
	}{
		{"malformed", `{"mode":`},
		{"trailing value", `{` + valid + `} {}`},
		{"trailing garbage", `{` + valid + `} junk`},
		{"unknown root field", `{` + valid + `,"pat_file":"/secret"}`},
		{"unknown persistence field", `{` + valid + `,"persistence":{"backend":"postgres","dsn":"postgres://localhost/db","password":"secret"}}`},
		{"duplicate persistence field", `{` + valid + `,"persistence":{"backend":"postgres","dsn":"postgres://localhost/db","dsn":"postgres://localhost/db"}}`},
		{"unknown nested field", `{` + strings.Replace(valid, `"executable":"pi"`, `"executable":"pi","shell":true`, 1) + `}`},
		{"duplicate field", `{` + valid + `,"mode":"local_process"}`},
		{"case-variant field", `{` + valid + `,"Mode":"docker"}`},
		{"missing required field", `{"mode":"local_process"}`},
		{"null nested value", `{` + strings.Replace(valid, `"executable":"pi"`, `"executable":null`, 1) + `}`},
		{"invalid repository alias", `{` + strings.Replace(valid, `"widget":"/srv/widget"`, `"../widget":"/srv/widget"`, 1) + `}`},
		{"null optional limit", `{` + valid + `,"limits":{"workers":null}}`},
		{"unknown verification field", `{` + valid + `,"verification_checks":[["make","test"]],"verification_shell":"make test"}`},
		{"empty verification command", `{` + valid + `,"verification_checks":[[]]}`},
		{"non-string verification argument", `{` + valid + `,"verification_checks":[["make",1]]}`},
		{"null verification checks", `{` + valid + `,"verification_checks":null}`},
		{"duplicate verification checks", `{` + valid + `,"verification_checks":[],"verification_checks":[]}`},
		{"verification command count over limit", `{` + valid + `,"verification_checks":[["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"],["x"]]}`},
		{"verification argv count over limit", `{` + valid + `,"verification_checks":[["x","a","b","c","d","e","f","g","h","i","j","k","l","m","n","o","p","q","r","s","t","u","v","w","x","y","z","aa","ab","ac","ad","ae","af"]]}`},
		{"verification argument with nul", `{` + valid + `,"verification_checks":[["make","bad\u0000arg"]]}`},
		{"verification blank argument", `{` + valid + `,"verification_checks":[["make"," "]]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadConfig(writeConfig(t, tc.json)); err == nil {
				t.Fatal("invalid config was accepted")
			}
		})
	}
}

func TestConfigValidateRejectsUnsupportedAuthorityAndUnsafeValues(t *testing.T) {
	base := validConfig()
	cases := []struct {
		name   string
		change func(*Config)
	}{
		{"docker mode", func(c *Config) { c.Mode = "docker" }},
		{"postgres backend without DSN", func(c *Config) { c.Persistence = PersistenceConfig{Backend: PersistenceBackendPostgres} }},
		{"postgres backend with SQLite path", func(c *Config) {
			c.Persistence = PersistenceConfig{Backend: PersistenceBackendPostgres, DSN: "postgres://localhost/factory", Path: "/tmp/jobs.db"}
		}},
		{"memory backend with DSN", func(c *Config) {
			c.Persistence = PersistenceConfig{Backend: PersistenceBackendMemory, DSN: "postgres://localhost/factory"}
		}},
		{"SQLite backend with DSN", func(c *Config) {
			c.Persistence = PersistenceConfig{Backend: PersistenceBackendSQLite, Path: "/tmp/jobs.db", DSN: "postgres://localhost/factory"}
		}},
		{"postgres malformed DSN", func(c *Config) {
			c.Persistence = PersistenceConfig{Backend: PersistenceBackendPostgres, DSN: "postgres://user:secret@host/%zz"}
		}},

		{"missing listener", func(c *Config) { c.ListenAddress = "" }},
		{"invalid listener port", func(c *Config) { c.ListenAddress = "localhost:65536" }},
		{"missing repositories", func(c *Config) { c.Repositories = nil }},
		{"invalid alias", func(c *Config) { c.Repositories = map[string]string{"../repo": "/srv/repo"} }},
		{"relative checkout", func(c *Config) { c.Repositories["widget"] = "relative/repo" }},
		{"missing harness", func(c *Config) { c.Harness.Executable = " " }},
		{"placeholder in executable", func(c *Config) { c.Harness.Executable = "pi {task}" }},
		{"missing task placeholder", func(c *Config) { c.Harness.Args = []string{"{system_prompt}"} }},
		{"duplicate task placeholder", func(c *Config) { c.Harness.Args = []string{"{task}", "{task}", "{system_prompt}"} }},
		{"unknown placeholder", func(c *Config) { c.Harness.Args = []string{"{task}", "{system_prompt}", "{workspace}"} }},
		{"nul argument", func(c *Config) { c.Harness.Args = []string{"{task}\x00", "{system_prompt}"} }},
		{"relative key file", func(c *Config) { c.APIKeyFile = "key" }},
		{"body limit below range", func(c *Config) { c.Limits.RequestBodyBytes = 0 }},
		{"body limit over ceiling", func(c *Config) { c.Limits.RequestBodyBytes = maxRequestBodyBytes + 1 }},
		{"task limit below range", func(c *Config) { c.Limits.TaskBytes = 0 }},
		{"task larger than body", func(c *Config) { c.Limits.TaskBytes = c.Limits.RequestBodyBytes + 1 }},
		{"task limit over ceiling", func(c *Config) { c.Limits.TaskBytes = maxTaskBytes + 1 }},
		{"queue limit below range", func(c *Config) { c.Limits.QueueCapacity = 0 }},
		{"queue limit over ceiling", func(c *Config) { c.Limits.QueueCapacity = maxQueueCapacity + 1 }},
		{"zero worker count", func(c *Config) { c.Limits.Workers = 0 }},
		{"worker count over ceiling", func(c *Config) { c.Limits.Workers = maxWorkers + 1 }},
		{"invalid timeout", func(c *Config) { c.Limits.JobTimeout = "not-a-duration" }},
		{"zero timeout", func(c *Config) { c.Limits.JobTimeout = "0s" }},
		{"timeout over ceiling", func(c *Config) { c.Limits.JobTimeout = (maxJobTimeout + time.Second).String() }},
		{"record limit below range", func(c *Config) { c.Limits.MaxRecords = 0 }},
		{"record limit over ceiling", func(c *Config) { c.Limits.MaxRecords = maxRecords + 1 }},
		{"event limit below range", func(c *Config) { c.Limits.MaxEventsPerJob = 0 }},
		{"event limit over ceiling", func(c *Config) { c.Limits.MaxEventsPerJob = maxEventsPerJob + 1 }},
		{"registry budget below range", func(c *Config) { c.Limits.RegistryBytes = 0 }},
		{"registry budget over ceiling", func(c *Config) { c.Limits.RegistryBytes = maxRegistryBytes + 1 }},
		{"output limit below range", func(c *Config) { c.Limits.HarnessOutput = 0 }},
		{"output over ceiling", func(c *Config) { c.Limits.HarnessOutput = maxHarnessOutput + 1 }},
		{"nul checkout path", func(c *Config) { c.Repositories["widget"] = "/srv/widget\x00" }},
		{"nul key path", func(c *Config) { c.APIKeyFile = "/run/key\x00" }},
		{"host with whitespace", func(c *Config) { c.ListenAddress = "bad host:8080" }},
		{"empty harness arguments", func(c *Config) { c.Harness.Args = nil }},
		{"empty verification executable", func(c *Config) { c.VerificationChecks = [][]string{{" "}} }},
		{"empty verification arg", func(c *Config) { c.VerificationChecks = [][]string{{"go", ""}} }},
		{"nul verification arg", func(c *Config) { c.VerificationChecks = [][]string{{"go", "bad\x00arg"}} }},
		{"verification command count over limit", func(c *Config) { c.VerificationChecks = make([][]string, maxVerificationChecks+1) }},
		{"verification argv count over limit", func(c *Config) {
			c.VerificationChecks = [][]string{append([]string{"go"}, make([]string, maxVerificationArgs)...)}
		}},
		{"verification total bytes over limit", func(c *Config) { c.VerificationChecks = [][]string{{"go", strings.Repeat("x", maxVerificationBytes)}} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			config.Repositories = map[string]string{"widget": "/srv/widget"}
			tc.change(&config)
			if err := config.Validate(); err == nil {
				t.Fatal("invalid config was accepted")
			}
		})
	}
}

func TestDisabledGitHubWebhookConfigRoundTripsThroughStrictParser(t *testing.T) {
	config := validConfig()
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("strict parser rejected serialized config with disabled webhook: %v\n%s", err, encoded)
	}
	if loaded.GitHubWebhook.Enabled() {
		t.Fatalf("round-tripped webhook unexpectedly enabled: %+v", loaded.GitHubWebhook)
	}
}

func TestConfigJSONRoundTripDoesNotExposeSecretMaterial(t *testing.T) {
	config := validConfig()
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "api-key-value") {
		t.Fatalf("config JSON exposed secret value: %s", encoded)
	}
}

func validConfig() Config {
	config := DefaultConfig()
	config.ListenAddress = "127.0.0.1:8080"
	config.Repositories = map[string]string{"widget": "/srv/widget"}
	config.Harness = HarnessConfig{Executable: "pi", Args: []string{"-p", "{system_prompt}", "{task}"}}
	config.APIKeyFile = "/run/secrets/api-key"
	config.Principals = []PrincipalConfig{{ID: "test-operator", Role: "operator", TokenFile: "/run/test-token", Enabled: true}}
	return config
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	if !strings.Contains(content, `"principals"`) && !strings.Contains(content, `"api_key_file":""`) {
		content = strings.TrimSuffix(strings.TrimSpace(content), "}") + `,"principals":[{"id":"test-operator","role":"operator","token_file":"/run/test-token","enabled":true}]}`
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrincipalDisplayNameIsOptionalAndValidated(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key"`
	principal := func(name string) string {
		return `,"principals":[{"id":"admin","role":"operator","token_file":"/run/admin.json","enabled":true` + name + `}]`
	}
	config, err := LoadConfig(writeConfig(t, `{`+base+principal("")+`}`))
	if err != nil || config.Principals[0].DisplayName != "" {
		t.Fatalf("omitted display_name should load empty: %+v err=%v", config.Principals, err)
	}
	config, err = LoadConfig(writeConfig(t, `{`+base+principal(`,"display_name":"Ms. Éloïse Müller"`)+`}`))
	if err != nil || config.Principals[0].DisplayName != "Ms. Éloïse Müller" {
		t.Fatalf("valid display_name=%+v err=%v", config.Principals, err)
	}
	eighty := strings.Repeat("é", 80)
	if _, err := LoadConfig(writeConfig(t, `{`+base+principal(`,"display_name":"`+eighty+`"`)+`}`)); err != nil {
		t.Fatalf("80-rune display_name rejected: %v", err)
	}
	for _, name := range []string{
		`""`,
		`"   "`,
		`" Alice"`,
		`"Alice "`,
		`"` + strings.Repeat("a", 81) + `"`,
		`"Ali\u0000ce"`,
		`"Ali\nce"`,
		`"Ali\u007fce"`,
		`1`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+principal(`,"display_name":`+name)+`}`)); err == nil {
			t.Errorf("LoadConfig accepted display_name %s", name)
		}
	}
}

func TestLoadConfigReadsAutoChecks(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"admin","role":"operator","token_file":"/run/admin-verifier.json","enabled":true}]`
	for document, want := range map[string]bool{`{` + base + `}`: true, `{` + base + `,"auto_checks":true}`: true, `{` + base + `,"auto_checks":false}`: false} {
		config, err := LoadConfig(writeConfig(t, document))
		if err != nil || config.AutoChecksEnabled() != want {
			t.Errorf("LoadConfig(%s) auto checks=%v err=%v, want %v", document, config.AutoChecksEnabled(), err, want)
		}
	}
	if _, err := LoadConfig(writeConfig(t, `{`+base+`,"auto_checks":"no"}`)); err == nil {
		t.Error("LoadConfig accepted a non-boolean auto_checks")
	}
}

func TestLoadConfigReadsWebResearch(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"admin","role":"operator","token_file":"/run/admin-verifier.json","enabled":true}]`
	config, err := LoadConfig(writeConfig(t, `{`+base+`}`))
	if err != nil || config.WebResearch.On() {
		t.Fatalf("absent web_research: on=%t err=%v, want off", config.WebResearch.On(), err)
	}
	config, err = LoadConfig(writeConfig(t, `{`+base+`,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://127.0.0.1:8888/search","max_pages":3}}`))
	if err != nil || !config.WebResearch.On() || config.WebResearch.MaxPages != 3 || config.WebResearch.MaxSearches != 5 {
		t.Fatalf("enabled web_research = %+v, err = %v", config.WebResearch, err)
	}
	config, err = LoadConfig(writeConfig(t, `{`+base+`,"web_research":{"enabled":false}}`))
	if err != nil || config.WebResearch.On() {
		t.Fatalf("disabled web_research: on=%t err=%v, want off", config.WebResearch.On(), err)
	}
	for _, block := range []string{
		`{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","api_key_file":"/run/key"}`,
		`{"kind":"searxng","search_url":"http://searxng/search"}`,
		`{"enabled":true,"kind":"brave","search_url":"http://searxng/search"}`,
		`{"enabled":true,"kind":"searxng","search_url":"http://user:pw@searxng/search"}`,
		`{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_pages":0}`,
		`{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_searches":6}`,
		`{"enabled":true,"kind":"searxng","search_url":null}`,
		`{"enabled":"yes"}`,
		`true`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+`,"web_research":`+block+`}`)); err == nil {
			t.Errorf("LoadConfig accepted web_research %s", block)
		}
	}
}

func TestSignInProvidersAreStrictAndNeedTheSetupDirectory(t *testing.T) {
	base := `"mode":"local_process","repositories":{"widget":"/srv/widget","github":"/srv/github"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","principals":[{"id":"admin","role":"operator","token_file":"/run/admin.json","enabled":true}]`
	setup := `"enabled":true,"operator_id":"admin","setup_directory":"/srv/factory-setup"`
	config, err := LoadConfig(writeConfig(t, `{`+base+`,"web_ui":{`+setup+`,"sign_in_providers":{"google":{"client_id":"123.apps.googleusercontent.com","client_secret_file":"/run/google-secret"},"github":{"client_id":"Iv1.abc","client_secret_file":"/run/github-secret"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	providers := config.WebUI.SignInProviders
	if providers == nil || providers.Google == nil || providers.Google.ClientID != "123.apps.googleusercontent.com" || providers.Google.ClientSecretFile != "/run/google-secret" || providers.GitHub == nil || providers.GitHub.ClientID != "Iv1.abc" {
		t.Fatalf("sign-in providers = %+v", providers)
	}
	_, err = LoadConfig(writeConfig(t, `{`+base+`,"web_ui":{`+setup+`,"sign_in_providers":{"oidc":{"name":"Team","issuer":"https://team.example/","client_id":"factory","client_secret_file":"/run/team"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	only, err := LoadConfig(writeConfig(t, `{`+base+`,"web_ui":{`+setup+`,"sign_in_providers":{"github":{"client_id":"Iv1.abc","client_secret_file":"/run/github-secret"}}}}`))
	if err != nil || only.WebUI.SignInProviders.Google != nil || only.WebUI.SignInProviders.GitHub == nil {
		t.Fatalf("GitHub alone: %+v %v", only.WebUI.SignInProviders, err)
	}
	none, err := LoadConfig(writeConfig(t, `{`+base+`,"web_ui":{`+setup+`}}`))
	if err != nil || none.WebUI.SignInProviders != nil {
		t.Fatalf("no providers: %+v %v", none.WebUI.SignInProviders, err)
	}
	google := `"google":{"client_id":"123.apps.googleusercontent.com","client_secret_file":"/run/google-secret"}`
	for name, webUI := range map[string]string{
		"long issuer":               `{` + setup + `,"sign_in_providers":{"oidc":{"name":"Team","issuer":"https://` + strings.Repeat("a", 505) + `","client_id":"factory","client_secret_file":"/run/team"}}}`,
		"unknown provider":          `{` + setup + `,"sign_in_providers":{"gitlab":{"client_id":"x","client_secret_file":"/run/x"}}}`,
		"unknown provider field":    `{` + setup + `,"sign_in_providers":{"google":{"client_id":"x","client_secret_file":"/run/x","client_secret":"plain"}}}`,
		"missing client id":         `{` + setup + `,"sign_in_providers":{"google":{"client_secret_file":"/run/x"}}}`,
		"missing secret file":       `{` + setup + `,"sign_in_providers":{"google":{"client_id":"x"}}}`,
		"relative secret file":      `{` + setup + `,"sign_in_providers":{"google":{"client_id":"x","client_secret_file":"secret"}}}`,
		"secret in setup directory": `{` + setup + `,"sign_in_providers":{"google":{"client_id":"x","client_secret_file":"/srv/factory-setup/google"}}}`,
		"client id with a space":    `{` + setup + `,"sign_in_providers":{"google":{"client_id":"x y","client_secret_file":"/run/x"}}}`,
		"empty providers":           `{` + setup + `,"sign_in_providers":{}}`,
		"null provider":             `{` + setup + `,"sign_in_providers":{"google":null}}`,
		"duplicate provider":        `{` + setup + `,"sign_in_providers":{` + google + `,` + google + `}}`,
		"strict password file":      `{"enabled":true,"operator_id":"admin","password_file":"/run/passwords.json","sign_in_providers":{` + google + `}}`,
	} {
		if _, err := LoadConfig(writeConfig(t, `{`+base+`,"web_ui":`+webUI+`}`)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
