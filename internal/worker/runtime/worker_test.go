package runtime

import (
	"bytes"
	"context"
	"encoding/hex"
	"path/filepath"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestProcessBootIDRequiresCryptographicEntropy(t *testing.T) {
	if _, err := ProcessBootIDWithReader(errorReader{}); err == nil || err.Error() != "generate worker boot ID: secure random source unavailable" {
		t.Fatalf("ProcessBootIDWithReader() error = %v, want sanitized entropy error", err)
	}

	reader := bytes.NewReader(append(bytes.Repeat([]byte{0x01}, 16), bytes.Repeat([]byte{0x02}, 16)...))
	first, err := ProcessBootIDWithReader(reader)
	if err != nil {
		t.Fatalf("first ProcessBootIDWithReader(): %v", err)
	}
	second, err := ProcessBootIDWithReader(reader)
	if err != nil {
		t.Fatalf("second ProcessBootIDWithReader(): %v", err)
	}
	if len(first) != 32 || len(second) != 32 || first == second {
		t.Fatalf("boot IDs = %q, %q; want distinct 32-character IDs", first, second)
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Fatalf("first boot ID is not hex: %q", first)
	}
}

func TestRunWorkerPreflightRequirements(t *testing.T) {
	for _, test := range []struct {
		name             string
		persistence      func(*testing.T) restserver.PersistenceConfig
		workerController *restserver.WorkerControllerConfig
		wantError        string
	}{
		{
			name: "memory requires PostgreSQL",
			persistence: func(*testing.T) restserver.PersistenceConfig {
				return restserver.PersistenceConfig{Backend: restserver.PersistenceBackendMemory}
			},
			workerController: &restserver.WorkerControllerConfig{
				BaseURL: "https://controller.example", ClientCertFile: "/worker/client.crt",
				ClientKeyFile: "/worker/client.key", ServerCAFile: "/worker/controller-ca.crt",
			},
			wantError: "factory worker requires PostgreSQL persistence",
		},
		{
			name: "SQLite requires PostgreSQL",
			persistence: func(t *testing.T) restserver.PersistenceConfig {
				return restserver.PersistenceConfig{Backend: restserver.PersistenceBackendSQLite, Path: filepath.Join(t.TempDir(), "jobs.db")}
			},
			workerController: &restserver.WorkerControllerConfig{
				BaseURL: "https://controller.example", ClientCertFile: "/worker/client.crt",
				ClientKeyFile: "/worker/client.key", ServerCAFile: "/worker/controller-ca.crt",
			},
			wantError: "factory worker requires PostgreSQL persistence",
		},
		{
			name: "PostgreSQL requires worker controller",
			persistence: func(*testing.T) restserver.PersistenceConfig {
				return restserver.PersistenceConfig{
					Backend: restserver.PersistenceBackendPostgres,
					DSN:     "postgres://worker:secret@127.0.0.1:1/factory?sslmode=disable",
				}
			},
			wantError: "factory worker requires worker_controller configuration",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			config, _ := runtimeFixture(t)
			config.Persistence = test.persistence(t)
			config.WorkerController = test.workerController
			if err := config.Validate(); err != nil {
				t.Fatalf("test config is invalid: %v", err)
			}
			if err := runWorker(context.Background(), config, errorReader{}); err == nil || err.Error() != test.wantError {
				t.Fatalf("runWorker() error = %v, want exactly %q", err, test.wantError)
			}
		})
	}
}

func TestRunWorkerBootIDEntropyFailureStopsBeforeControllerOrStore(t *testing.T) {
	config, _ := runtimeFixture(t)
	config.Persistence = restserver.PersistenceConfig{Backend: restserver.PersistenceBackendPostgres, DSN: "postgres://worker:secret@localhost/factory"}
	config.WorkerController = &restserver.WorkerControllerConfig{BaseURL: "https://controller.example", ClientCertFile: "/missing/client.crt", ClientKeyFile: "/missing/client.key", ServerCAFile: "/missing/controller-ca.crt"}
	if err := runWorker(context.Background(), config, errorReader{}); err == nil || err.Error() != "generate worker boot ID: secure random source unavailable" {
		t.Fatalf("runWorker() error = %v, want sanitized entropy failure before controller setup", err)
	}
}
