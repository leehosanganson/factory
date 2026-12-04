package runtime

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProcessURLWaitsForAdmissionReadiness(t *testing.T) {
	for _, backup := range []bool{false, true} {
		t.Run(map[bool]string{false: "process", true: "backup"}[backup], func(t *testing.T) {
			var probes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/readyz" {
					t.Errorf("unexpected readiness path %s", r.URL.Path)
				}
				if probes.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()
			address := filepath.Join(t.TempDir(), "address")
			if err := os.WriteFile(address, []byte(strings.TrimPrefix(server.URL, "http://")), 0o600); err != nil {
				t.Fatal(err)
			}
			var got string
			if backup {
				got = waitForBackupServerURL(t, nil, make(chan error), address, "")
			} else {
				got = waitForProcessURL(t, make(chan error), address, "")
			}
			if got != server.URL || probes.Load() < 2 {
				t.Fatalf("URL=%q probes=%d; must wait through not_ready before returning", got, probes.Load())
			}
		})
	}
}

// The listener address is published before runtime admission becomes ready.
func readyProcessURL(path string) string {
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		return ""
	}
	baseURL := "http://" + strings.TrimSpace(string(data))
	client := &http.Client{Timeout: 250 * time.Millisecond}
	response, err := client.Get(baseURL + "/readyz")
	if err != nil {
		return ""
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	return baseURL
}
