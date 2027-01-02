// Package runtimetest holds what the tests of both internal/server/runtime and internal/worker/runtime need. Only tests
// import it.
package runtimetest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
)

// Executor runs a job with one function.
type Executor func(context.Context, restjobs.Snapshot) error

func (f Executor) Execute(ctx context.Context, request restjobs.Snapshot, _ restjobs.AttemptHandle) restworker.ExecutionResult {
	return restworker.ExecutionResult{Err: f(ctx, request)}
}

func (Executor) Complete(context.Context, restjobs.Snapshot, restjobs.AttemptHandle, restworker.ExecutionResult) error {
	return nil
}

// ErrorReader is a random source that fails.
type ErrorReader struct{}

func (ErrorReader) Read([]byte) (int, error) { return 0, errors.New("private entropy failure detail") }

// ServerWait bounds how long a test waits for a server to start or stop.
// http.Server.Shutdown may wait up to five seconds for a keep-alive
// connection that never sent a request, so the bound must exceed that.
const ServerWait = 15 * time.Second

// Fixture is the configuration of a server with one repository and one operator, and its API key.
func Fixture(t *testing.T) (restserver.Config, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "repo")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "REST server test"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "tracked"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "tracked"}, {"commit", "-q", "-m", "baseline"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	key := "runtime-test-key"
	keyPath := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyPath, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	config := restserver.DefaultConfig()
	config.Repositories = map[string]string{"trusted": root}
	config.Harness = restserver.HarnessConfig{Executable: "pi", Args: []string{"{system_prompt}", "{task}"}}
	config.APIKeyFile = keyPath
	const operatorToken = "runtime-named-operator-token"
	digest := sha256.Sum256([]byte(operatorToken))
	verifierPath := filepath.Join(t.TempDir(), "operator-verifier.json")
	verifier, err := json.Marshal(struct {
		Version    int `json:"version"`
		Principals []struct {
			ID          string `json:"id"`
			TokenSHA256 string `json:"token_sha256"`
		} `json:"principals"`
	}{Version: 1, Principals: []struct {
		ID          string `json:"id"`
		TokenSHA256 string `json:"token_sha256"`
	}{{ID: "runtime-operator", TokenSHA256: hex.EncodeToString(digest[:])}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(verifierPath, verifier, 0o600); err != nil {
		t.Fatal(err)
	}
	config.Principals = []restserver.PrincipalConfig{{ID: "runtime-operator", Role: "operator", TokenFile: verifierPath, Enabled: true}}
	return config, key
}

// InitRepository makes a Git repository with one commit in root.
func InitRepository(t *testing.T, root string) {
	t.Helper()
	// Without maintenance.auto Git tidies the repository in the background, while a test compares its files.
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "maintenance.auto", "false"}, {"config", "user.name", "E2E"}, {"config", "user.email", "e2e@localhost"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "README.md"}, {"commit", "-q", "-m", "baseline"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
}

// MustWrite writes a file and the folders above it.
func MustWrite(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// Certificate makes a certificate for localhost and returns it with the PEM text of its authority.
func Certificate(t *testing.T, name string, client bool) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{SerialNumber: big.NewInt(101), Subject: pkix.Name{CommonName: "test-ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	usage := x509.ExtKeyUsageServerAuth
	if client {
		usage = x509.ExtKeyUsageClientAuth
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(102), Subject: pkix.Name{CommonName: name}, DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	parsedKey, err := x509.ParsePKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der, caDER}, PrivateKey: parsedKey}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
}

// SkippedUnchanged is what a job says when it had nothing to check.
const SkippedUnchanged = "No project files changed. Checks skipped."

// ContainsLimitation reports whether want is one of the limitations.
func ContainsLimitation(limitations []string, want string) bool {
	for _, limitation := range limitations {
		if limitation == want {
			return true
		}
	}
	return false
}

// Untimed copies checks without how long they took, which no test can know.
func Untimed(checks []restjobs.VerificationCheck) []restjobs.VerificationCheck {
	checks = slices.Clone(checks)
	for i := range checks {
		checks[i].DurationMS = 0
	}
	return checks
}

// PostgresStore is a store in a schema of its own in the test database.
func PostgresStore(t *testing.T) *restjobs.PostgresStore {
	t.Helper()
	store, _ := PostgresStoreWithExpiry(t)
	return store
}

// PostgresStoreWithExpiry also returns a function that lets the claim of a job run out.
func PostgresStoreWithExpiry(t *testing.T) (*restjobs.PostgresStore, func(string)) {
	t.Helper()
	store, db := PostgresStoreWithDB(t)
	return store, func(id string) {
		t.Helper()
		if _, err := db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE job_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
}

// PostgresStoreWithDB also returns the database, for what a store cannot do.
func PostgresStoreWithDB(t *testing.T) (*restjobs.PostgresStore, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to let a real store decide")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	schema := fmt.Sprintf("factory_agent_git_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()
	store, err := restjobs.OpenPostgresStore(scoped.String(), restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 8, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	db, err := sql.Open("pgx", scoped.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return store, db
}

// WorkerStores returns a function that opens one more store on the same schema.
func WorkerStores(t *testing.T) func() *restjobs.PostgresStore {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL worker mapping integration tests")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		t.Fatal("worker mapping integration requires a PostgreSQL URL DSN")
	}
	adminConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	admin := stdlib.OpenDB(*adminConfig)
	t.Cleanup(func() { _ = admin.Close() })
	var version int
	if err := admin.QueryRow(`SHOW server_version_num`).Scan(&version); err != nil {
		t.Fatal("PostgreSQL test service is unavailable")
	}
	if version < 180000 || version >= 190000 {
		t.Fatalf("PostgreSQL version=%d, integration coverage requires PostgreSQL 18", version)
	}
	schema := fmt.Sprintf("factory_worker_mapping_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal("create PostgreSQL worker mapping test schema")
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop PostgreSQL worker mapping test schema: %v", err)
		}
	})
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	scopedDSN := parsed.String()
	newStore := func() *restjobs.PostgresStore {
		t.Helper()
		config, err := pgx.ParseConfig(scopedDSN)
		if err != nil {
			t.Fatal("invalid scoped PostgreSQL URL")
		}
		store, err := restjobs.NewPostgresStore(stdlib.OpenDB(*config), restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 10, MaxEventsPerJob: 10, MaxTaskBytes: 4096})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store
	}
	return newStore
}
