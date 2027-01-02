package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/leehosanganson/factory/internal/server"
	serverruntime "github.com/leehosanganson/factory/internal/server/runtime"
	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
)

// The real server behind a proxy with its own certificate, and the real command with the line that the server gave.
func TestPostgresAComputerJoinsARealServerWithItsOwnCertificate(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run this test")
	}
	if os.Geteuid() == 0 {
		t.Skip("a Worker does not run as root")
	}
	admin, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*admin)
	t.Cleanup(func() { _ = db.Close() })
	schema := fmt.Sprintf("factory_join_%d", time.Now().UnixNano())
	if _, err := db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Nothing of the person who runs the test is read or written.
	tools := filepath.Join(root, "tools")
	for name, value := range map[string]string{"HOME": root, "XDG_CONFIG_HOME": filepath.Join(root, "config"), "XDG_STATE_HOME": filepath.Join(root, "state"), "PI_CODING_AGENT_DIR": "", "CLAUDE_CONFIG_DIR": ""} {
		t.Setenv(name, value)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("needs git")
	}
	workerFixtureWrite(t, filepath.Join(tools, "pi"), "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(filepath.Join(tools, "pi"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(tools, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools) // So that no other agent of this computer is found.

	repository := filepath.Join(root, "repository")
	if err := makeCheckout(repository); err != nil {
		t.Fatal(err)
	}
	const apiKey, shared = "join-test-api-key", "0123456789abcdef0123456789abcdef-shared"
	operator := fmt.Sprintf(`{"version":1,"principals":[{"id":"operator","token_sha256":"%x"}]}`, sha256.Sum256([]byte("join-test-operator-token")))
	for name, value := range map[string]string{"api-key": apiKey, "worker-secret": shared, "operator.json": operator} {
		workerFixtureWrite(t, filepath.Join(root, "server", name), value)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := free.Addr().String()
	_ = free.Close()
	front := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "http", listen, r.In.Host
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}}
	address, certificateFile, fingerprint := serveOwnCertificate(t, front)

	off := false
	config := restserver.DefaultConfig()
	config.ListenAddress = listen
	config.WorkersEnabled = &off
	config.Repositories = map[string]string{"local": repository}
	config.Harness = restserver.HarnessConfig{Executable: "pi", Args: []string{"{system_prompt}", "{task}"}}
	config.APIKeyFile = filepath.Join(root, "server", "api-key")
	config.Principals = []restserver.PrincipalConfig{{ID: "operator", Role: "operator", TokenFile: filepath.Join(root, "server", "operator.json"), Enabled: true}}
	config.Persistence = restserver.PersistenceConfig{Backend: restserver.PersistenceBackendPostgres, DSN: scoped.String()}
	config.RemoteWorkerAPI = &restserver.RemoteWorkerAPIConfig{Enabled: true, SecretFile: filepath.Join(root, "server", "worker-secret"), CertificateFile: certificateFile}
	serving, stopServer := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- serverruntime.Run(serving, config) }()
	t.Cleanup(func() {
		stopServer()
		if err := <-ended; err != nil {
			t.Errorf("server: %v", err)
		}
	})

	call := func(method, path, token string) (int, string) {
		t.Helper()
		request, _ := http.NewRequest(method, "http://"+listen+path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-Forwarded-Proto", "https")
		request.Host = strings.TrimPrefix(address, "https://")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			return 0, err.Error()
		}
		defer response.Body.Close()
		var body json.RawMessage
		_ = json.NewDecoder(response.Body).Decode(&body)
		return response.StatusCode, string(body)
	}
	until := func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(40 * time.Second); !done(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("waited too long for %s", what)
			}
			select {
			case err := <-ended:
				ended <- nil
				t.Fatalf("the server ended: %v", err)
			default:
			}
		}
	}
	until("the server", func() bool { code, _ := call("GET", "/readyz", ""); return code == http.StatusOK })

	code, body := call("POST", "/v1/worker-codes", apiKey)
	var made struct{ ID, Code, Address, Certificate, Command string }
	if code != http.StatusCreated || json.Unmarshal([]byte(body), &made) != nil || made.Address != address || made.Certificate != fingerprint {
		t.Fatalf("code: %d %s, want %s and %s", code, body, address, fingerprint)
	}

	line := append(strings.Fields(made.Command)[1:], "--no-sandbox")
	var said strings.Builder
	if err := run(line, strings.NewReader(made.Code+"\n"), &said, &said); err != nil {
		t.Fatalf("%v: %v\n%s", line[:2], err, said.String())
	}
	if !strings.Contains(said.String(), "Joined "+address) || !strings.Contains(said.String(), "Pi: needs a login") {
		t.Errorf("it says: %s", said.String())
	}
	service, err := newWorkerService(&said)
	if err != nil {
		t.Fatal(err)
	}
	joined, key, ok, err := service.joined()
	if err != nil || !ok {
		t.Fatalf("no setup: %v %v", ok, err)
	}
	if err := run(line, strings.NewReader(""), &said, &said); err != nil || !strings.Contains(said.String(), "Nothing was changed.") {
		t.Errorf("the second time: %v %s", err, said.String())
	}
	if code, body := call("GET", "/v1/worker-codes/"+made.ID, apiKey); code != http.StatusOK || !strings.Contains(body, `"used"`) || !strings.Contains(body, joined.WorkerID) {
		t.Errorf("the code afterwards: %d %s", code, body)
	}

	// The computer works with its key, and the admin sees it arrive.
	working, stopWorker := context.WithCancel(t.Context())
	worker := make(chan error, 1)
	go func() { worker <- workerruntime.RunRemoteWorker(working, joined) }()
	t.Cleanup(func() { stopWorker(); <-worker })
	until("the computer in the list", func() bool {
		_, body := call("GET", "/v1/joined-computers", apiKey)
		return strings.Contains(body, `"online":true`) && strings.Contains(body, joined.WorkerID) && !strings.Contains(body, string(key))
	})

	// The shared secret still works, and the key of a removed computer stops.
	probe := func(secret string) int { code, _ := call("POST", "/v1/worker/probe", secret); return code }
	if probe(shared) != http.StatusNoContent || probe(string(key)) != http.StatusNoContent {
		t.Error("one of the two kinds of computers is refused")
	}
	if code, body := call("DELETE", "/v1/joined-computers/"+joined.WorkerID, apiKey); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, body)
	}
	if probe(shared) != http.StatusNoContent || probe(string(key)) != http.StatusUnauthorized {
		t.Error("the removed computer still works, or the others do not")
	}
}
