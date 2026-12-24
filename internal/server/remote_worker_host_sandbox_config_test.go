package restserver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteWorkerHostSandboxConfig(t *testing.T) {
	const valid = `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"adapter":"pi","executable":"/usr/bin/pi","repositories":["widget"]}},"limits":{"job_timeout":"2m","harness_output_bytes":4096}%s}`
	path := filepath.Join(t.TempDir(), "worker.json")
	for _, test := range []struct {
		name    string
		field   string
		enabled bool
		valid   bool
	}{
		{"absent is off", "", false, true},
		{"enabled", `,"host_sandbox":{"enabled":true}`, true, true},
		{"enabled with read-only folders", `,"host_sandbox":{"enabled":true,"read_only":["/opt/tools"]}`, true, true},
		{"disabled", `,"host_sandbox":{"enabled":false}`, false, true},
		{"unknown field is rejected", `,"host_sandbox":{"enabled":true,"mode":"fast"}`, false, false},
		{"string enabled is rejected", `,"host_sandbox":{"enabled":"true"}`, false, false},
		{"combined with the Docker sandbox is rejected", `,"host_sandbox":{"enabled":true},"sandbox":{"enabled":true}`, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(strings.Replace(valid, "%s", test.field, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			config, err := LoadRemoteWorkerConfig(path)
			if (err == nil) != test.valid {
				t.Fatalf("load error = %v, want valid=%t", err, test.valid)
			}
			if err == nil && (config.HostSandbox != nil && config.HostSandbox.Enabled) != test.enabled {
				t.Fatalf("host sandbox enabled = %+v, want %t", config.HostSandbox, test.enabled)
			}
		})
	}
}

// A profile without an adapter runs a plain program that the sandbox cannot confine, and Gemini CLI would lose its system
// settings.
func TestRemoteWorkerHostSandboxRefusesAgentsItCannotRun(t *testing.T) {
	for profile, want := range map[string]string{
		`"executable":"/usr/bin/agent","args":["{task}","{system_prompt}"]`: "without an adapter",
		`"adapter":"gemini","executable":"/usr/bin/gemini"`:                 "gemini adapter",
	} {
		for _, enabled := range []bool{false, true} {
			path := filepath.Join(t.TempDir(), "worker.json")
			config := fmt.Sprintf(`{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{%s,"repositories":["widget"]}},"limits":{"job_timeout":"2m","harness_output_bytes":4096},"host_sandbox":{"enabled":%t}}`, profile, enabled)
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadRemoteWorkerConfig(path)
			if (err != nil) != enabled || enabled && !strings.Contains(err.Error(), want) {
				t.Errorf("%s enabled=%t: load error = %v", want, enabled, err)
			}
		}
	}
}
