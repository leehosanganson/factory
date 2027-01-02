package runtime

import (
	"context"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestAWorkerTrustsOnlyTheCertificateThatItsConfigNames(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	status, asked := http.StatusNoContent, 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/worker/probe" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	own := filepath.Join(t.TempDir(), "server.crt")
	if err := os.WriteFile(own, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	other, _, _ := selfSignedClientFiles(t)

	config := restserver.RemoteWorkerConfig{ControllerBaseURL: server.URL, SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": "/srv/widget"},
		HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "a2a-pi", Executable: "/usr/bin/pi", Repositories: []string{"widget"}}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}}
	for name, file := range map[string]string{"another certificate": other, "no certificate": "", "no file": own + ".gone"} {
		config.ServerCertificateFile = file
		if got, err := ProbeWorker(t.Context(), config, []byte(secret)); err == nil || got != 0 {
			t.Errorf("%s: %d %v", name, got, err)
		}
	}
	if asked != 0 {
		t.Fatal("the secret was sent to a server that the Worker does not trust")
	}
	config.ServerCertificateFile = own
	for _, status = range []int{http.StatusNoContent, http.StatusUnauthorized, http.StatusServiceUnavailable} {
		if got, err := ProbeWorker(t.Context(), config, []byte(secret)); err != nil || got != status {
			t.Errorf("answer %d: %d %v", status, got, err)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := ProbeWorker(ended, config, []byte(secret)); err == nil || got != 0 {
		t.Errorf("no answer: %d %v", got, err)
	}
}
