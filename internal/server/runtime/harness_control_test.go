package runtime

import (
	"context"
	"encoding/json"
	restserver "github.com/leehosanganson/factory/internal/server"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHarnessControlValidatesOnceAndReportsNoDiagnostics(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	marker := filepath.Join(dir, "calls")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n[ \"$1\" = --list-models ] && { echo 'provider  model'; echo 'local  safe'; exit 0; }\necho call >> '"+marker+"'\necho PRIVATE-PROVIDER-DIAGNOSTIC >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reports := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/worker/harness" {
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		var report map[string]any
		_ = json.NewDecoder(r.Body).Decode(&report)
		if report["result"] == "passed" {
			reports++
			if reports == 2 {
				cancel()
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"revision": 1, "validation": 1, "provider": "local", "model": "safe", "status": "pending", "confirmed": false})
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "worker", bootID: "boot", native: nativeHarness{adapter: "a2a-pi", executable: exe}}
	bounded, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	client.runHarnessControl(bounded, restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "a2a-pi", Executable: exe}}})
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "call\n" || reports != 2 {
		t.Fatalf("probe repeated or missing: %q reports=%d %v", data, reports, err)
	}
}
