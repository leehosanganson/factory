package runtime

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestGitLinkProjectValidationRefusesUnsafeClaims(t *testing.T) {
	for _, project := range []remoteWorkerGitLinkProject{
		{Alias: "site", URL: "https://gitlab.com/group/site"},
		{Alias: "site", URL: "https://gitlab.com/group/site.git"},
	} {
		if !validRemoteWorkerGitLinkProject(project) {
			t.Errorf("valid project refused: %+v", project)
		}
	}
	for _, project := range []remoteWorkerGitLinkProject{
		{Alias: "Site", URL: "https://gitlab.com/group/site"},
		{Alias: "site", URL: "http://gitlab.com/group/site"},
		{Alias: "site", URL: "https://gitlab.com/group/site?x=1"},
		{Alias: "site", URL: "https://127.0.0.1/group/site"},
		{Alias: "site", URL: "https://169.254.169.254/latest/meta-data"},
		{Alias: "site", URL: "https://intranet/group/site"},
		{Alias: "site", URL: "ext::sh -c id"},
		{Alias: "site", URL: "https://gitlab.com/group/site/"},
		{Alias: "site", URL: "-https://gitlab.com/group/site"},
	} {
		if validRemoteWorkerGitLinkProject(project) {
			t.Errorf("unsafe project accepted: %+v", project)
		}
	}
}

func TestGitLinkRefusedCopyLeavesNoProjectBehind(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
	root := projectsRootForTest(t)
	stale := filepath.Join(root, "site")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	// The .invalid name never resolves, so the copy is refused before git runs
	// and the test needs no network.
	_, err := prepareGitLinkProject(context.Background(), remoteWorkerGitLinkProject{Alias: "site", URL: "https://site.invalid/group/site"})
	if err == nil || strings.Contains(err.Error(), "invalid") {
		t.Fatalf("refused copy error = %v", err)
	}
	if _, statErr := os.Stat(stale); statErr == nil {
		t.Fatal("stale copy survived a new attempt")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".clone-") {
			t.Fatalf("staging directory left behind: %s", entry.Name())
		}
	}
}

// gitLinkFakeController answers one claim with a link project, or none when
// project is empty.
type gitLinkFakeController struct {
	mu      sync.Mutex
	project string
	policy  string
	secret  string
	body    string
	claimed bool
}

func (f *gitLinkFakeController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+f.secret {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	f.body = string(body)
	if f.claimed {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	f.claimed = true
	w.Header().Set("Content-Type", "application/json")
	prefix := f.project + f.policy
	if prefix != "" {
		prefix += ","
	}
	_, _ = fmt.Fprintf(w, `{%s"job":{"id":%q,"request":{"repository":"site","task":"add a note"}},"attempt":{"job_id":%q,"generation":1,"owner_token":%q,"worker_id":"git-worker","boot_id":"git-boot"}}`,
		prefix, projectTestJobID, projectTestJobID, strings.Repeat("ab", 32))
}

func gitLinkClaimClient(t *testing.T, controller *gitLinkFakeController, gitProjects bool) *remoteWorkerClient {
	t.Helper()
	server := httptest.NewServer(controller)
	t.Cleanup(server.Close)
	secretFile := filepath.Join(t.TempDir(), "secret")
	client, err := newRemoteWorkerClient(restserver.RemoteWorkerConfig{ControllerBaseURL: server.URL, AllowInsecureHTTP: true, SharedSecretFile: secretFile, WorkerID: "git-worker", Repositories: map[string]string{"widget": t.TempDir()}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"agent": {Adapter: "pi", Executable: "/bin/true", Repositories: []string{"widget"}}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096}}, []byte(controller.secret))
	if err != nil {
		t.Fatal(err)
	}
	client.bootID = "git-boot"
	client.gitProjects = gitProjects
	return client
}

func TestWorkerAcceptsOnlyWellFormedLinkProjectClaims(t *testing.T) {
	const secret = "git-link-worker-secret-0123456789abcdef"
	valid := `"git_project":{"alias":"site","url":"https://gitlab.com/group/site"}`
	claim, err := gitLinkClaimClient(t, &gitLinkFakeController{secret: secret, project: valid}, true).claim(context.Background(), "git-claim-1")
	if err != nil || claim == nil || claim.GitProject == nil || claim.GitProject.URL != "https://gitlab.com/group/site" {
		t.Fatalf("valid link claim: %+v %v", claim, err)
	}
	cases := map[string]struct {
		project, policy string
		capability      bool
	}{
		"without capability": {project: valid, capability: false},
		"with a publication": {project: valid, policy: `,"publication":{"provider":"github","repository":"octo/site","base_branch":"main"}`, capability: true},
		"with a bad url":     {project: `"git_project":{"alias":"site","url":"http://gitlab.com/group/site"}`, capability: true},
		"alias mismatch":     {project: `"git_project":{"alias":"other","url":"https://gitlab.com/group/site"}`, capability: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			controller := &gitLinkFakeController{secret: secret, project: tc.project, policy: tc.policy}
			if _, err := gitLinkClaimClient(t, controller, tc.capability).claim(context.Background(), "git-claim-2"); err == nil {
				t.Fatal("unsafe link claim accepted")
			}
		})
	}
}

func TestWorkerLinkClaimRequestAdvertisesCapability(t *testing.T) {
	const secret = "git-link-worker-secret-0123456789abcdef"
	controller := &gitLinkFakeController{secret: secret}
	if _, err := gitLinkClaimClient(t, controller, true).claim(context.Background(), "git-claim-3"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(controller.body, `"git_projects":true`) {
		t.Fatalf("claim request lacks git_projects: %s", controller.body)
	}
}
