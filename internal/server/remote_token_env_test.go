package restserver

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestRemoteWorkerTokenFileFallback(t *testing.T) {
	previous, present := os.LookupEnv("FACTORY_WORKER_API_TOKEN")
	if err := os.Unsetenv("FACTORY_WORKER_API_TOKEN"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if present {
			_ = os.Setenv("FACTORY_WORKER_API_TOKEN", previous)
		} else {
			_ = os.Unsetenv("FACTORY_WORKER_API_TOKEN")
		}
	})
	value := strings.Repeat("f", 32)
	secret, err := LoadRemoteWorkerSecret(writeSecret(t, value, 0o600))
	if err != nil || !secret.Authenticate(value) {
		t.Fatalf("file fallback failed: %v", err)
	}
}

func TestRemoteWorkerTokenEnvironment(t *testing.T) {
	for _, value := range []string{"", "short", strings.Repeat("x", 32) + "\n", strings.Repeat("x", 32) + "\v", strings.Repeat("x", 32) + "\f", strings.Repeat("x", 32) + "\x7f", strings.Repeat("x", apiKeyFileLimit+1), strings.Repeat("x", 32)} {
		t.Run(fmt.Sprint(len(value)), func(t *testing.T) {
			t.Setenv("FACTORY_WORKER_API_TOKEN", value)
			secret, err := LoadRemoteWorkerSecret("/nonexistent/secret")
			valid := value == strings.Repeat("x", 32)
			if (err == nil) != valid {
				t.Fatalf("unexpected token result: %v", err)
			}
			if valid {
				if !secret.Authenticate(value) || secret.Authenticate(value+"wrong") {
					t.Fatal("token authentication incorrect")
				}
				if strings.Contains(fmt.Sprint(secret), value) || strings.Contains(fmt.Sprintf("%#v", secret), value) {
					t.Fatal("token exposed")
				}
			}
		})
	}
}
