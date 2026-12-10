package localstack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// An install from before the projects folder has a Worker config with no
// projects_folder. Starting it again must add the key and keep every other field.
func TestAddProjectsFolderUpgradesOldWorkerConfigAndKeepsOtherFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote-worker.json")
	old := `{"worker_id":"operator-worker","max_concurrent_jobs":3,"limits":{"job_timeout":"9m0s"}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := addProjectsFolder(path, &report); err != nil {
		t.Fatal(err)
	}
	config := readJSONObject(t, path)
	if got := string(config["projects_folder"]); got != `"`+workerProjectsFolder+`"` {
		t.Fatalf("projects_folder = %s, want the mounted folder", got)
	}
	if got := string(config["worker_id"]); got != `"operator-worker"` {
		t.Fatalf("worker_id changed to %s", got)
	}
	if got := string(config["max_concurrent_jobs"]); got != "3" {
		t.Fatalf("max_concurrent_jobs changed to %s", got)
	}
	if len(report.Updated) != 1 {
		t.Fatalf("report.Updated = %v, want the config", report.Updated)
	}
}

// A projects_folder the operator already set is never replaced.
func TestAddProjectsFolderKeepsExistingValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote-worker.json")
	if err := os.WriteFile(path, []byte(`{"projects_folder":"/data/mine"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := addProjectsFolder(path, &report); err != nil {
		t.Fatal(err)
	}
	if got := string(readJSONObject(t, path)["projects_folder"]); got != `"/data/mine"` {
		t.Fatalf("existing projects_folder replaced with %s", got)
	}
	if len(report.Updated) != 0 {
		t.Fatalf("an unchanged config was reported as updated: %v", report.Updated)
	}
}

func readJSONObject(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	return object
}
