package localstack

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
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
	if want := []string{defaultWorkerID, before.WorkerID}; !slices.Equal(after.FormerWorkerIDs, want) {
		t.Errorf("former IDs = %v, want %v: the tickets of the old Worker would wait forever", after.FormerWorkerIDs, want)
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

func TestManyRestoresKeepTheNewestFormerIDs(t *testing.T) {
	options := sandboxOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	var had []string
	for range restserver.MaxFormerWorkerIDs + 2 {
		worker, _ := loadSandboxStack(t, options)
		had = append(had, worker.WorkerID)
		if err := AdoptRestored(Restored{EnvFile: options.EnvFile, RuntimeDir: options.RuntimeDir, FinalRuntimeDir: options.RuntimeDir, Project: "copy", UID: 1234, GID: 1235}); err != nil {
			t.Fatal(err)
		}
		if _, err := Init(options); err != nil {
			t.Fatal(err)
		}
	}
	worker, _ := loadSandboxStack(t, options)
	// The ID from before the sandbox stays in the list. The other places go to the newest ones.
	former := slices.DeleteFunc(slices.Clone(worker.FormerWorkerIDs), func(id string) bool { return id == defaultWorkerID })
	if want := had[len(had)-restserver.MaxFormerWorkerIDs+1:]; !slices.Equal(former, want) || len(worker.FormerWorkerIDs) != restserver.MaxFormerWorkerIDs {
		t.Fatalf("former IDs = %v, want %s and the newest %v", worker.FormerWorkerIDs, defaultWorkerID, want)
	}
}
