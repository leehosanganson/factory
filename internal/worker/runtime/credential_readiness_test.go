package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerCredentialGateRejectsAbsentMalformedAndPublicFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	c := &remoteWorkerClient{requireCredentials: true, harnessRuns: newHarnessRuns(nil)}
	if *c.credentialReadiness() {
		t.Fatal("missing credentials marked ready")
	}
	path := filepath.Join(dir, "auth.json")
	for _, data := range []string{"{}", "not-json", `{"provider":{"type":"api_key","key":"fixture-only"}}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		want := data[0] == '{' && data != "{}"
		if *c.credentialReadiness() != want {
			t.Fatalf("credential shape readiness mismatch for fixture")
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if *c.credentialReadiness() {
		t.Fatal("public credentials marked ready")
	}
}

func TestSavedAPIKeyMakesTheWorkerReady(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	c := &remoteWorkerClient{requireCredentials: true, harnessRuns: newHarnessRuns(nil)}
	c.harnessRuns[""].key = "saved-key"
	if !*c.credentialReadiness() {
		t.Fatal("a Worker with a saved API key is not ready")
	}
}
