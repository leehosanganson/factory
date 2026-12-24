package restserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteWorkerHostSandboxConfig(t *testing.T) {
	const valid = `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"executable":"pi","args":["{system_prompt}","{task}"],"repositories":["widget"]}},"limits":{"job_timeout":"2m","harness_output_bytes":4096}%s}`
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
