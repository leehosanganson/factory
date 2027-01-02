package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/leehosanganson/factory/internal/postgrestest"
)

// workerPrograms is today's server as a real program, and one computer on which different Worker programs run one after
// another. Like a real computer, it keeps the same configuration and state folder.
type workerPrograms struct {
	t                      *testing.T
	root, factory, config  string
	address, origin, csrf  string
	cookies                []*http.Cookie
	workerStarts, requests int
}

func newWorkerPrograms(t *testing.T) *workerPrograms {
	t.Helper()
	dsn := postgrestest.URL(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &workerPrograms{t: t, root: root, factory: filepath.Join(root, "today", "factory")}
	f.command(nil, "go", "build", "-o", f.factory, "github.com/leehosanganson/factory/cmd/factory")

	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	schema := fmt.Sprintf("factory_worker_versions_%d", time.Now().UnixNano())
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

	secret := f.write("worker-secret", strings.Repeat("5e", 32), 0o600)
	checkout := f.folder("checkout")
	f.command(nil, "git", "init", "-q", "-b", "main", checkout)
	f.command(nil, "git", "-C", checkout, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "start")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.address = listener.Addr().String()
	_ = listener.Close()
	f.origin = "http://" + f.address
	serverConfig := f.writeJSON("server.json", map[string]any{
		"mode": "local_process", "execution": map[string]any{"mode": "local"}, "listen_address": f.address,
		"repositories": map[string]string{"local": filepath.Join(root, "not-on-the-server")},
		"harness":      map[string]any{"executable": "/bin/false", "args": []string{"{system_prompt}", "{task}"}},
		"api_key_file": f.write("api-key", strings.Repeat("a1", 32), 0o600),
		"principals": []any{map[string]any{"id": "local-operator", "role": "operator", "enabled": true, "token_file": f.writeJSON("verifier.json", map[string]any{
			"version": 1, "principals": []any{map[string]string{"id": "local-operator", "token_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte("unused")))}},
		})}},
		"persistence":       map[string]any{"backend": "postgres", "dsn": scoped.String()},
		"workers_enabled":   false,
		"remote_worker_api": map[string]any{"enabled": true, "secret_file": secret},
		"web_ui": map[string]any{"enabled": true, "operator_id": "local-operator", "setup_directory": f.folder("setup"),
			"model_key_secret_file": f.write("model-key-secret", strings.Repeat("c3", 32), 0o600)},
	})
	f.config = f.writeJSON("worker.json", map[string]any{
		"controller_base_url": f.origin, "shared_secret_file": secret, "worker_id": "test-computer", "require_harness_credentials": true,
		"repositories": map[string]string{"local": checkout}, "projects_folder": f.folder("projects"),
		"harness_profiles": map[string]any{"claude": map[string]any{"adapter": "claude", "executable": filepath.Join(root, "claude"), "repositories": []string{"local"}}},
		"limits":           map[string]any{"job_timeout": "1m", "harness_output_bytes": 65536},
	})
	password := f.write("admin-password", "test-only-long-password", 0o600)
	f.start("server", f.factory, []string{"FACTORY_ADMIN_USERNAME=admin", "FACTORY_ADMIN_PASSWORD_FILE=" + password}, "server", "--config", serverConfig)
	f.waitFor("the sign-in", func() (bool, []byte) {
		status, answer := f.send(http.MethodPost, "/ui/login", "application/x-www-form-urlencoded", "username=admin&password=test-only-long-password")
		var session struct {
			CSRF string `json:"csrf"`
		}
		_ = json.Unmarshal(answer, &session)
		f.csrf = session.CSRF
		return status == http.StatusOK && f.csrf != "", answer
	})
	return f
}

func (f *workerPrograms) command(environment []string, name string, args ...string) {
	f.t.Helper()
	run := exec.Command(name, args...)
	run.Env = append(os.Environ(), environment...)
	if out, err := run.CombinedOutput(); err != nil {
		f.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

func (f *workerPrograms) write(name, content string, mode os.FileMode) string {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *workerPrograms) writeJSON(name string, value any) string {
	f.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.write(name, string(data), 0o600)
}

func (f *workerPrograms) folder(name string) string {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	if err := os.MkdirAll(path, 0o700); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// older builds the program of an earlier commit.
func (f *workerPrograms) older(commit string) string {
	f.t.Helper()
	folder := filepath.Join(f.root, "older")
	f.command([]string{"GOBIN=" + folder}, "go", "install", "github.com/leehosanganson/factory/cmd/factory@"+commit)
	return filepath.Join(folder, "factory")
}

// agent installs a program that stands in for Claude Code, where npm puts it. Each run keeps its task in its own file.
func (f *workerPrograms) agent(version string) {
	f.t.Helper()
	path, link, node := filepath.Join(f.folder("claude-"+version+"/lib/node_modules/claude"), "cli.js"), filepath.Join(f.root, "claude"), filepath.Join(f.root, "node")
	script := "#!" + node + "\ncase \" $* \" in\n*' --version '*) echo '" + version + " (Claude Code)'; echo > '" + f.root + "/asked'; exit ;;\n" +
		"*' json '*) echo '{\"is_error\":false}'; exit ;;\nesac\n" +
		"n=1; while [ -e run-$n.txt ]; do n=$((n+1)); done\ncat > run-$n.txt\necho \"Created run-$n.txt.\"\n"
	if err := errors.Join(os.RemoveAll(node), os.Symlink("/bin/sh", node), os.WriteFile(path, []byte(script), 0o700), os.RemoveAll(link), os.Symlink(path, link)); err != nil {
		f.t.Fatal(err)
	}
}

// startWorker runs a Worker program until the returned function or the end of the test stops it.
func (f *workerPrograms) startWorker(program string) func() {
	f.t.Helper()
	f.workerStarts++
	_ = os.Remove(filepath.Join(f.root, "asked"))
	return f.start(fmt.Sprintf("worker-%d", f.workerStarts), program, nil, "worker", "remote", "--config", f.config)
}

func (f *workerPrograms) start(name, program string, environment []string, args ...string) func() {
	f.t.Helper()
	logs, err := os.Create(filepath.Join(f.root, name+".log"))
	if err != nil {
		f.t.Fatal(err)
	}
	computer, _, _ := strings.Cut(name, "-")
	process := exec.Command(program, args...)
	process.Env = append(os.Environ(), append(environment, "HOME="+f.folder(computer+"-home"), "XDG_STATE_HOME="+f.folder(computer+"-state"))...)
	process.Stdout, process.Stderr = logs, logs
	if err := process.Start(); err != nil {
		f.t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		_ = process.Process.Signal(syscall.SIGTERM)
		kill := time.AfterFunc(20*time.Second, func() { _ = process.Process.Kill() })
		_ = process.Wait()
		kill.Stop()
		_ = logs.Close()
	})
	f.t.Cleanup(func() {
		stop()
		if f.t.Failed() {
			text, _ := os.ReadFile(logs.Name())
			f.t.Logf("%s:\n%s", name, text)
		}
	})
	return stop
}

func (f *workerPrograms) send(method, path, contentType, body string) (int, []byte) {
	f.t.Helper()
	request, err := http.NewRequest(method, f.origin+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	// The dashboard stands behind a proxy with HTTPS, so its cookies are for HTTPS only.
	request.Header.Set("Origin", "https://"+f.address)
	for _, cookie := range f.cookies {
		request.AddCookie(cookie)
	}
	request.Header.Set("X-CSRF-Token", f.csrf)
	request.Header.Set("Idempotency-Key", fmt.Sprintf("request-%d", f.requests))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer response.Body.Close()
	if path == "/ui/login" {
		f.cookies = response.Cookies()
	}
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, []byte(err.Error())
	}
	return response.StatusCode, answer
}

func (f *workerPrograms) waitFor(what string, done func() (bool, []byte)) {
	f.t.Helper()
	var last []byte
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		ok, answer := done()
		if ok {
			return
		}
		last = answer
	}
	f.t.Fatalf("%s did not happen: %s", what, last)
}

// chooseModel makes the agent ready with a key that nothing uses. It needs a running Worker.
func (f *workerPrograms) chooseModel() {
	f.t.Helper()
	const harness = "/ui/api/v1/harness"
	waitForHarness := func(text string) {
		f.t.Helper()
		f.waitFor(text, func() (bool, []byte) {
			_, answer := f.send(http.MethodGet, harness, "", "")
			return bytes.Contains(answer, []byte(text)), answer
		})
	}
	waitForHarness(`"worker_online":true`)
	for _, action := range []string{"save", "validate", "confirm"} {
		_, answer := f.send(http.MethodGet, harness, "", "")
		var current struct {
			Settings struct {
				Revision   json.RawMessage `json:"revision"`
				Validation json.RawMessage `json:"validation"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(answer, &current); err != nil {
			f.t.Fatalf("%v: %s", err, answer)
		}
		change := map[string]any{"action": action, "revision": current.Settings.Revision, "validation": current.Settings.Validation}
		if action == "save" {
			change["provider"], change["model"], change["api_key"] = "anthropic", "sonnet", "fake-key"
		}
		body, err := json.Marshal(change)
		if err != nil {
			f.t.Fatal(err)
		}
		if status, answer := f.send(http.MethodPost, harness, "application/json", string(body)); status >= 300 {
			f.t.Fatalf("%s: %d %s", action, status, answer)
		}
		if action == "validate" {
			waitForHarness(`"status":"passed"`)
		}
	}
}

type programRun struct {
	Status  string `json:"status"`
	Profile string `json:"worker_profile_version"`
	Agent   string `json:"program_version"`
}

// work starts a run on the ticket, or on a new one without a ticket, and returns its IDs when it is done.
func (f *workerPrograms) work(ticket, task string) (string, string) {
	f.t.Helper()
	path := "/ui/api/v1/threads"
	if ticket != "" {
		path += "/" + ticket + "/jobs"
	}
	var answer struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	body, err := json.Marshal(map[string]string{"repository": "local", "task": task})
	if err != nil {
		f.t.Fatal(err)
	}
	f.requests++
	// Refused until the Worker has reported that its agent is ready.
	f.waitFor("the start of "+task, func() (bool, []byte) {
		status, text := f.send(http.MethodPost, path, "application/json", string(body))
		return status < 300 && json.Unmarshal(text, &answer) == nil && answer.Job.ID != "", text
	})
	if ticket == "" {
		ticket = answer.Thread.ID
	}
	f.waitFor("the result of "+task, func() (bool, []byte) {
		run, text := f.run(ticket, answer.Job.ID)
		if run.Status == "failed" {
			f.t.Fatalf("the job failed: %s", text)
		}
		return run.Status == "succeeded", text
	})
	return ticket, answer.Job.ID
}

// run is what the ticket says today about one of its runs.
func (f *workerPrograms) run(ticket, job string) (programRun, []byte) {
	f.t.Helper()
	_, text := f.send(http.MethodGet, "/ui/api/v1/threads/"+ticket, "", "")
	var answer struct {
		Jobs []struct {
			ID     string     `json:"id"`
			Status string     `json:"status"`
			Run    programRun `json:"run"`
		} `json:"jobs"`
	}
	_ = json.Unmarshal(text, &answer)
	for _, found := range answer.Jobs {
		if found.ID == job {
			found.Run.Status = found.Status
			return found.Run, text
		}
	}
	return programRun{}, text
}

// wantFiles fails unless the ticket's only work folder holds one file for each task, in this order.
func (f *workerPrograms) wantFiles(ticket string, tasks ...string) {
	f.t.Helper()
	folder := filepath.Join(f.root, "worker-state", "factory", "rest-server", "*", "threads", ticket, "worktree")
	if files, err := filepath.Glob(filepath.Join(folder, "run-*.txt")); err != nil || len(files) != len(tasks) {
		f.t.Fatalf("files of the ticket: %v %v, want %d", files, err, len(tasks))
	}
	for i, task := range tasks {
		files, _ := filepath.Glob(filepath.Join(folder, fmt.Sprintf("run-%d.txt", i+1)))
		if len(files) != 1 {
			f.t.Fatalf("file %d of the ticket: %v", i+1, files)
		}
		if text, err := os.ReadFile(files[0]); err != nil || !bytes.Contains(text, []byte(task)) {
			f.t.Fatalf("%s does not hold %q: %s %v", files[0], task, text, err)
		}
	}
}
