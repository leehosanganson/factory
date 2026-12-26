package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// olderWorker is a released or deployed version whose Worker must still work with today's server, because a server
// updates itself before the computers that work for it. Move it forward only when the server may drop older Workers.
const olderWorker = "c9bfff4fce7ec0dbde50a352f035315f3f0b76be"

func TestPostgresServerWorksWithAnOlderWorker(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run an older Worker against this server")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	command := func(environment []string, name string, args ...string) {
		t.Helper()
		run := exec.Command(name, args...)
		run.Env = append(os.Environ(), environment...)
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	newer, older := filepath.Join(root, "newer"), filepath.Join(root, "older")
	command(nil, "go", "build", "-o", newer+"/factory", "github.com/leehosanganson/factory/cmd/factory")
	command([]string{"GOBIN=" + older}, "go", "install", "github.com/leehosanganson/factory/cmd/factory@"+olderWorker)

	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	schema := fmt.Sprintf("factory_older_worker_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()

	write := func(name, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	writeJSON := func(name string, value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return write(name, string(data), 0o600)
	}
	folder := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	secret := write("worker-secret", strings.Repeat("5e", 32), 0o600)
	// Stands in for Claude Code.
	agent := write("claude", "#!/bin/sh\ncase \" $* \" in *' json '*) echo '{\"is_error\":false}'; exit ;; esac\ncat > task.txt\necho 'Created task.txt.'\n", 0o700)
	checkout := folder("checkout")
	command(nil, "git", "init", "-q", "-b", "main", checkout)
	command(nil, "git", "-C", checkout, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "start")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	origin := "http://" + address
	serverConfig := writeJSON("server.json", map[string]any{
		"mode": "local_process", "execution": map[string]any{"mode": "local"}, "listen_address": address,
		"repositories": map[string]string{"local": filepath.Join(root, "not-on-the-server")},
		"harness":      map[string]any{"executable": "/bin/false", "args": []string{"{system_prompt}", "{task}"}},
		"api_key_file": write("api-key", strings.Repeat("a1", 32), 0o600),
		"principals": []any{map[string]any{"id": "local-operator", "role": "operator", "enabled": true, "token_file": writeJSON("verifier.json", map[string]any{
			"version": 1, "principals": []any{map[string]string{"id": "local-operator", "token_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte("unused")))}},
		})}},
		"persistence":       map[string]any{"backend": "postgres", "dsn": scoped.String()},
		"workers_enabled":   false,
		"remote_worker_api": map[string]any{"enabled": true, "secret_file": secret},
		"web_ui": map[string]any{"enabled": true, "operator_id": "local-operator", "setup_directory": folder("setup"),
			"model_key_secret_file": write("model-key-secret", strings.Repeat("c3", 32), 0o600)},
	})
	workerConfig := writeJSON("worker.json", map[string]any{
		"controller_base_url": origin, "shared_secret_file": secret, "worker_id": "older-computer", "require_harness_credentials": true,
		"repositories": map[string]string{"local": checkout}, "projects_folder": folder("projects"),
		"harness_profiles": map[string]any{"claude": map[string]any{"adapter": "claude", "executable": agent, "repositories": []string{"local"}}},
		"limits":           map[string]any{"job_timeout": "1m", "harness_output_bytes": 65536},
	})
	start := func(name, binary string, environment []string, args ...string) {
		t.Helper()
		logs, err := os.Create(filepath.Join(root, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		process := exec.Command(binary, args...)
		process.Env = append(os.Environ(), append(environment, "HOME="+folder(name+"-home"), "XDG_STATE_HOME="+folder(name+"-state"))...)
		process.Stdout, process.Stderr = logs, logs
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = process.Process.Signal(syscall.SIGTERM)
			kill := time.AfterFunc(20*time.Second, func() { _ = process.Process.Kill() })
			_ = process.Wait()
			kill.Stop()
			_ = logs.Close()
			if t.Failed() {
				text, _ := os.ReadFile(logs.Name())
				t.Logf("%s:\n%s", name, text)
			}
		})
	}
	password := write("admin-password", "test-only-long-password", 0o600)
	start("server", newer+"/factory", []string{"FACTORY_ADMIN_USERNAME=admin", "FACTORY_ADMIN_PASSWORD_FILE=" + password}, "server", "--config", serverConfig)
	start("worker", older+"/factory", nil, "worker", "remote", "--config", workerConfig)

	client := &http.Client{Timeout: 10 * time.Second}
	var csrf string
	var cookies []*http.Cookie
	send := func(method, path, contentType, body string) (int, []byte) {
		t.Helper()
		request, err := http.NewRequest(method, origin+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		// The dashboard stands behind a proxy with HTTPS, so its cookies are for HTTPS only.
		request.Header.Set("Origin", "https://"+address)
		for _, cookie := range cookies {
			request.AddCookie(cookie)
		}
		request.Header.Set("X-CSRF-Token", csrf)
		request.Header.Set("Idempotency-Key", "older-worker")
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, []byte(err.Error())
		}
		defer response.Body.Close()
		if path == "/ui/login" {
			cookies = response.Cookies()
		}
		answer, err := io.ReadAll(response.Body)
		if err != nil {
			return 0, []byte(err.Error())
		}
		return response.StatusCode, answer
	}
	waitFor := func(what string, done func() (bool, []byte)) {
		t.Helper()
		var last []byte
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			ok, answer := done()
			if ok {
				return
			}
			last = answer
		}
		t.Fatalf("%s did not happen: %s", what, last)
	}
	waitFor("the sign-in", func() (bool, []byte) {
		status, answer := send(http.MethodPost, "/ui/login", "application/x-www-form-urlencoded", "username=admin&password=test-only-long-password")
		var session struct {
			CSRF string `json:"csrf"`
		}
		_ = json.Unmarshal(answer, &session)
		csrf = session.CSRF
		return status == http.StatusOK && csrf != "", answer
	})

	const harness = "/ui/api/v1/harness"
	waitForHarness := func(text string) {
		t.Helper()
		waitFor(text, func() (bool, []byte) {
			_, answer := send(http.MethodGet, harness, "", "")
			return bytes.Contains(answer, []byte(text)), answer
		})
	}
	waitForHarness(`"worker_online":true`)
	for _, action := range []string{"save", "validate", "confirm"} {
		_, answer := send(http.MethodGet, harness, "", "")
		var current struct {
			Settings struct {
				Revision   json.RawMessage `json:"revision"`
				Validation json.RawMessage `json:"validation"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(answer, &current); err != nil {
			t.Fatalf("%v: %s", err, answer)
		}
		change := map[string]any{"action": action, "revision": current.Settings.Revision, "validation": current.Settings.Validation}
		if action == "save" {
			change["provider"], change["model"], change["api_key"] = "anthropic", "sonnet", "fake-key"
		}
		body, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		if status, answer := send(http.MethodPost, harness, "application/json", string(body)); status >= 300 {
			t.Fatalf("%s: %d %s", action, status, answer)
		}
		if action == "validate" {
			waitForHarness(`"status":"passed"`)
		}
	}

	var ticket struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	// Refused until the Worker has reported that its agent is ready.
	waitFor("the ticket", func() (bool, []byte) {
		status, answer := send(http.MethodPost, "/ui/api/v1/threads", "application/json", `{"repository":"local","task":"write the opening hours"}`)
		return status < 300 && json.Unmarshal(answer, &ticket) == nil && ticket.Job.ID != "", answer
	})
	waitFor("the older Worker's result", func() (bool, []byte) {
		_, answer := send(http.MethodGet, "/ui/api/v1/jobs/"+ticket.Job.ID, "", "")
		if bytes.Contains(answer, []byte(`"status":"failed"`)) {
			t.Fatalf("the job failed: %s", answer)
		}
		return bytes.Contains(answer, []byte(`"status":"succeeded"`)), answer
	})
	files, err := filepath.Glob(filepath.Join(root, "worker-state", "factory", "rest-server", "*", "threads", ticket.Thread.ID, "worktree", "task.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("the agent's file: %v %v", files, err)
	}
	if text, err := os.ReadFile(files[0]); err != nil || !bytes.Contains(text, []byte("write the opening hours")) {
		t.Fatalf("the agent's file: %s %v", text, err)
	}
}
