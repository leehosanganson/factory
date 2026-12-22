package localstack

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAdoptRestoredGivesASandboxedCopyItsOwnNames(t *testing.T) {
	options := sandboxOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	before, oldEnv := loadSandboxStack(t, options)
	if err := AdoptRestored(Restored{EnvFile: options.EnvFile, RuntimeDir: options.RuntimeDir, FinalRuntimeDir: options.RuntimeDir, Project: "copy", UID: 1234, GID: 1235}); err != nil {
		t.Fatal(err)
	}
	// make up runs init again, which must accept the renamed sandbox block.
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	after, env := loadSandboxStack(t, options)
	if after.WorkerID == before.WorkerID {
		t.Error("two stacks would share a worker ID, and sweep each other's sandboxes")
	}
	for _, key := range []string{envGatewayContainer, envSandboxSubnet} {
		if env[key] == "" || env[key] == oldEnv[key] {
			t.Errorf("%s = %q, was %q", key, env[key], oldEnv[key])
		}
	}
	if env["COMPOSE_PROJECT_NAME"] != "copy" || env["FACTORY_UID"] != "1234" || env["FACTORY_GID"] != "1235" || env["POSTGRES_PASSWORD"] != oldEnv["POSTGRES_PASSWORD"] {
		t.Error("the settings were not fitted to the new computer")
	}
	if _, err := os.Stat(filepath.Join(options.RuntimeDir, "gateway", "gateway.json")); err != nil {
		t.Error(err)
	}
}
