package runtime

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
)

const (
	runtimeGitLabToken   = "glpat-runtime-test-token"
	runtimeGitLabProject = "group/sub/project"
)

// runtimeFakeGitLab is one HTTPS origin with a private CA that serves the
// GitLab API calls Factory makes and git smart HTTP for one bare project.
type runtimeFakeGitLab struct {
	server  *httptest.Server
	caFile  string
	bare    string
	mu      sync.Mutex
	created []map[string]string
	mrs     []map[string]any
}

func newRuntimeFakeGitLab(t *testing.T) *runtimeFakeGitLab {
	t.Helper()
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git exec path unavailable")
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend unavailable")
	}
	root := t.TempDir()
	fake := &runtimeFakeGitLab{bare: filepath.Join(root, runtimeGitLabProject+".git")}
	if output, err := exec.Command("git", "init", "-q", "--bare", fake.bare).CombinedOutput(); err != nil {
		t.Fatalf("init bare project: %v: %s", err, output)
	}
	git := &cgi.Handler{Path: backend, Root: "/", Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=oauth2"}}
	const projectAPI = "/api/v4/projects/group%2Fsub%2Fproject/merge_requests"
	fake.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v4/") {
			if user, password, ok := r.BasicAuth(); !ok || user != "oauth2" || password != runtimeGitLabToken {
				w.Header().Set("WWW-Authenticate", `Basic realm="GitLab"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			git.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("PRIVATE-TOKEN") != runtimeGitLabToken {
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/user":
			_, _ = io.WriteString(w, `{"id":1,"username":"factory-bot"}`)
		case r.Method == http.MethodGet && r.URL.EscapedPath() == projectAPI:
			listed := []map[string]any{}
			for _, mr := range fake.mrs {
				if mr["source_branch"] == r.URL.Query().Get("source_branch") {
					listed = append(listed, mr)
				}
			}
			_ = json.NewEncoder(w).Encode(listed)
		case r.Method == http.MethodPost && r.URL.EscapedPath() == projectAPI:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, `{"message":"bad request"}`, http.StatusBadRequest)
				return
			}
			sha, err := exec.Command("git", "--git-dir", fake.bare, "rev-parse", "--verify", "-q", "refs/heads/"+body["source_branch"]).Output()
			if err != nil {
				http.Error(w, `{"message":"source branch missing"}`, http.StatusUnprocessableEntity)
				return
			}
			fake.created = append(fake.created, body)
			iid := len(fake.mrs) + 1
			mr := map[string]any{
				"iid": iid, "project_id": 42, "source_project_id": 42, "target_project_id": 42, "state": "opened",
				"source_branch": body["source_branch"], "target_branch": body["target_branch"], "title": body["title"], "description": body["description"],
				"sha": strings.TrimSpace(string(sha)), "web_url": fmt.Sprintf("%s/%s/-/merge_requests/%d", fake.server.URL, runtimeGitLabProject, iid),
			}
			fake.mrs = append(fake.mrs, mr)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(mr)
		default:
			http.Error(w, `{"message":"404 Not Found"}`, http.StatusNotFound)
		}
	}))
	fake.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	fake.server.StartTLS()
	t.Cleanup(fake.server.Close)
	fake.caFile = filepath.Join(t.TempDir(), "gitlab-ca.pem")
	if err := os.WriteFile(fake.caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fake.server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return fake
}

// A server with backend gitlab builds the real GitLab publisher from its
// config, pushes the job branch over HTTPS trusted through ca_file, opens a
// merge request, and stores a GitLab outcome in SQLite.
func TestRESTServerProcessPublishesToGitLabThroughConfiguredProvider(t *testing.T) {
	if testing.Short() {
		t.Skip("process-level REST E2E")
	}
	if goruntime.GOOS != "linux" && goruntime.GOOS != "darwin" {
		t.Skip("process-level REST E2E requires supported local process signal semantics")
	}
	fake := newRuntimeFakeGitLab(t)
	config, apiKey := runtimeFixture(t)
	// The project already has the base branch, as on a real server; job
	// workspaces are shallow, so a push needs the base commit to exist there.
	if output, err := exec.Command("git", "-C", config.Repositories["trusted"], "push", "-q", fake.bare, "main").CombinedOutput(); err != nil {
		t.Fatalf("seed project: %v: %s", err, output)
	}
	stateDir := testResultsBase(t)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config.Persistence = restserver.PersistenceConfig{Backend: restserver.PersistenceBackendSQLite, Path: filepath.Join(stateDir, "jobs.db")}
	tokenFile := filepath.Join(t.TempDir(), "gitlab-token")
	if err := os.WriteFile(tokenFile, []byte(runtimeGitLabToken), 0o600); err != nil {
		t.Fatal(err)
	}
	config.Provider = restserver.ProviderConfig{Backend: "gitlab", TokenFile: tokenFile, BaseURL: fake.server.URL, CAFile: fake.caFile, BaseBranch: "main", Repositories: map[string]string{"trusted": runtimeGitLabProject}}
	harness := filepath.Join(t.TempDir(), "harness.sh")
	if err := os.WriteFile(harness, []byte("#!/bin/sh\nprintf 'implemented\\n' >> \"$PWD/result.txt\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config.Harness = restserver.HarnessConfig{Executable: harness, Args: []string{"{task}", "{system_prompt}"}}
	configData, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(configPath, configData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := restserver.LoadConfig(configPath); err != nil {
		t.Fatalf("GitLab server config rejected: %v", err)
	}
	readyPath := filepath.Join(t.TempDir(), "listener")
	logPath := filepath.Join(t.TempDir(), "server.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	child := exec.Command(os.Args[0], "-test.run=^TestRESTServerProcessHelper$")
	child.Env = append(os.Environ(), "XDG_STATE_HOME="+filepath.Dir(filepath.Dir(stateDir)), "FACTORY_E2E_HELPER=1", "FACTORY_E2E_NO_PROVIDER=1", "FACTORY_E2E_REPORT_RUNTIME_ERRORS=1", "FACTORY_E2E_CONFIG="+configPath, "FACTORY_E2E_READY="+readyPath)
	child.Stdout, child.Stderr = logFile, logFile
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	childDone := make(chan error, 1)
	go func() {
		defer close(childDone)
		childDone <- child.Wait()
	}()
	defer func() {
		_ = child.Process.Signal(syscall.SIGTERM)
		select {
		case <-childDone:
		case <-time.After(5 * time.Second):
			_ = child.Process.Kill()
			<-childDone
		}
	}()
	baseURL := waitForProcessURL(t, childDone, readyPath, logPath)
	client := &http.Client{Timeout: 5 * time.Second}
	submitted, err := submitProcessJob(client, baseURL, apiKey, "trusted", "add a result file", "gitlab-key")
	if err != nil || submitted.StatusCode != http.StatusAccepted || submitted.ID == "" {
		t.Fatalf("admission: %+v %v", submitted, err)
	}
	waitForProcessJob(t, client, baseURL, submitted.ID, apiKey)
	job, body := getProcessJobResponse(t, client, baseURL, submitted.ID, apiKey)
	branch := "factory/job/" + submitted.ID
	want := restjobs.ProviderOutcome{Provider: "gitlab", Repository: runtimeGitLabProject, Number: 1, URL: fake.server.URL + "/group/sub/project/-/merge_requests/1", Branch: branch, Commit: job.Provider.Commit, State: "open"}
	if !job.Provider.Equal(want) {
		t.Fatalf("stored provider outcome = %+v, want %+v", *job.Provider, want)
	}
	pushed, err := exec.Command("git", "--git-dir", fake.bare, "rev-parse", "refs/heads/"+branch).Output()
	if err != nil || strings.TrimSpace(string(pushed)) != job.Provider.Commit {
		t.Fatalf("pushed branch = %q %v, want %s", pushed, err, job.Provider.Commit)
	}
	fake.mu.Lock()
	created := append([]map[string]string(nil), fake.created...)
	fake.mu.Unlock()
	if len(created) != 1 || created[0]["source_branch"] != branch || created[0]["target_branch"] != "main" || !strings.Contains(created[0]["description"], "<!-- factory-job:"+submitted.ID+" -->") {
		t.Fatalf("merge request requests = %+v", created)
	}
	logData, _ := os.ReadFile(logPath)
	for _, text := range []string{body, string(logData)} {
		if strings.Contains(text, runtimeGitLabToken) {
			t.Fatal("GitLab token appeared in job output or server log")
		}
	}
}

func TestNewProviderPublisherBuildsTheConfiguredBackend(t *testing.T) {
	if publisher, err := workerruntime.NewProviderPublisher(restserver.ProviderConfig{}); publisher != nil || err != nil {
		t.Fatalf("no backend = (%v, %v), want no publisher", publisher, err)
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(runtimeGitLabToken), 0o600); err != nil {
		t.Fatal(err)
	}
	github, err := workerruntime.NewProviderPublisher(restserver.ProviderConfig{Backend: "github", TokenFile: tokenFile})
	if _, ok := github.(*restprovider.GitHubPublisher); err != nil || !ok {
		t.Fatalf("github backend = (%T, %v)", github, err)
	}
	fake := newRuntimeFakeGitLab(t)
	gitlab, err := workerruntime.NewProviderPublisher(restserver.ProviderConfig{Backend: "gitlab", TokenFile: tokenFile, BaseURL: fake.server.URL + "/", CAFile: fake.caFile})
	if _, ok := gitlab.(*restprovider.GitLabPublisher); err != nil || !ok {
		t.Fatalf("gitlab backend = (%T, %v)", gitlab, err)
	}
	if err := gitlab.Ping(context.Background()); err != nil {
		t.Fatalf("GitLab publisher with ca_file Ping() = %v", err)
	}
	untrusted, err := workerruntime.NewProviderPublisher(restserver.ProviderConfig{Backend: "gitlab", TokenFile: tokenFile, BaseURL: fake.server.URL})
	if err != nil || untrusted.Ping(context.Background()) == nil {
		t.Fatalf("GitLab publisher without ca_file trusted a private CA: %v", err)
	}
	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, config := range map[string]restserver.ProviderConfig{
		"missing token": {Backend: "gitlab", TokenFile: filepath.Join(t.TempDir(), "missing")},
		"bad CA file":   {Backend: "gitlab", TokenFile: tokenFile, CAFile: notPEM},
		"missing CA":    {Backend: "gitlab", TokenFile: tokenFile, CAFile: filepath.Join(t.TempDir(), "missing.pem")},
		"unknown":       {Backend: "bitbucket", TokenFile: tokenFile},
	} {
		if publisher, err := workerruntime.NewProviderPublisher(config); err == nil || publisher != nil {
			t.Errorf("%s: workerruntime.NewProviderPublisher() = (%v, %v)", name, publisher, err)
		} else if strings.Contains(err.Error(), runtimeGitLabToken) {
			t.Errorf("%s: error leaked the token", name)
		}
	}
	if !strings.Contains(workerruntime.ProviderUnavailable("gitlab").Error(), "GitLab") || !strings.Contains(workerruntime.ProviderUnavailable("github").Error(), "GitHub") {
		t.Fatal("provider startup error does not name the backend")
	}
}
