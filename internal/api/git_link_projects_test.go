package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func gitLinkCall(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	h.ServeAsDashboardOperator(response, request)
	return response
}

func addGitLink(h *Handler, link string) *httptest.ResponseRecorder {
	return gitLinkCall(h, http.MethodPost, "/v1/git/projects", fmt.Sprintf(`{"url":%q}`, link))
}

func gitLinkStatusOf(t *testing.T, h *Handler) GitLinkStatus {
	t.Helper()
	response := gitLinkCall(h, http.MethodGet, "/v1/git/projects", "")
	if response.Code != http.StatusOK {
		t.Fatalf("list: %d %s", response.Code, response.Body.String())
	}
	var status GitLinkStatus
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestGitLinkProjectsGetPlainAliasesAndAvoidOtherProjects(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	cases := []struct{ link, alias string }{
		{"https://gitlab.com/group/website.git", "website"},
		{"https://code.example.org/team/widget", "widget-2"},
		{"https://code.example.org/team/local", "local-2"},
		{"https://code.example.org/team/website", "website-2"},
	}
	for _, c := range cases {
		response := addGitLink(h, c.link)
		if response.Code != http.StatusCreated {
			t.Fatalf("add %s: %d %s", c.link, response.Code, response.Body.String())
		}
		var project GitLinkProject
		if err := json.Unmarshal(response.Body.Bytes(), &project); err != nil {
			t.Fatal(err)
		}
		if project.Alias != c.alias || project.URL != c.link {
			t.Fatalf("add %s = %+v; want alias %s", c.link, project, c.alias)
		}
	}
	if response := addGitLink(h, "https://gitlab.com/group/website"); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "project_exists") {
		t.Fatalf("duplicate link: %d %s", response.Code, response.Body.String())
	}
}

func TestGitLinkProjectsRefuseUnsafeLinksWithPlainMessage(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	for _, link := range []string{
		"http://gitlab.com/group/project",
		"ssh://git@gitlab.com/group/project",
		"file:///etc/passwd",
		"https://user:secret@gitlab.com/group/project",
		"https://127.0.0.1/group/project",
		"https://localhost/group/project",
		"https://intranet/group/project",
		"https://gitlab.com/-upload-pack=x",
	} {
		response := addGitLink(h, link)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Paste a public https link") {
			t.Fatalf("link %q: %d %s", link, response.Code, response.Body.String())
		}
	}
	if status := gitLinkStatusOf(t, h); len(status.Projects) != 0 {
		t.Fatalf("refused links were stored: %+v", status.Projects)
	}
}

func TestGitLinkProjectsAreOperatorOnlyPersistAndRemove(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	submitter := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(submitter, httptest.NewRequest(http.MethodGet, "/v1/git/projects", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if submitter.Code != http.StatusNotFound {
		t.Fatalf("submitter reached link projects: %d", submitter.Code)
	}
	if response := request(h, http.MethodGet, "/v1/git/projects", "", true); response.Code != http.StatusNotFound {
		t.Fatalf("API caller reached link projects: %d", response.Code)
	}
	if response := addGitLink(h, "https://gitlab.com/group/site"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	info, err := os.Stat(h.gitLinks.path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("projects file mode: %v %v", info, err)
	}
	reloaded, err := newGitLinks(h.gitLinks.path)
	if err != nil || len(reloaded.list()) != 1 || reloaded.list()[0].Alias != "site" {
		t.Fatalf("reload: %+v %v", reloaded, err)
	}
	if response := gitLinkCall(h, http.MethodDelete, "/v1/git/projects/site", ""); response.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", response.Code, response.Body.String())
	}
	if response := gitLinkCall(h, http.MethodDelete, "/v1/git/projects/site", ""); response.Code != http.StatusNotFound {
		t.Fatalf("second remove: %d", response.Code)
	}
	if _, ok := h.gitLinks.project("site"); ok {
		t.Fatal("removed link still reachable")
	}
}

func TestGitLinkProjectsCapAtTwentyLinks(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	h.gitLinks.mu.Lock()
	for i := range maxGitLinkProjects {
		h.gitLinks.projects = append(h.gitLinks.projects, GitLinkProject{Alias: fmt.Sprintf("filler-%d", i), URL: fmt.Sprintf("https://gitlab.com/filler/r%d", i)})
	}
	h.gitLinks.mu.Unlock()
	if response := addGitLink(h, "https://gitlab.com/group/extra"); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "project_limit") {
		t.Fatalf("cap: %d %s", response.Code, response.Body.String())
	}
}

func TestGitLinkRegistryFailsClosedOnCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "git-projects.json")
	for _, body := range []string{
		`{"version":1,"projects":[{"alias":"local","url":"https://gitlab.com/a/b","added_at":"2026-12-10T00:00:00Z"}]}`,
		`{"version":1,"projects":[{"alias":"b","url":"https://gitlab.com/a/b","added_at":"2026-12-10T00:00:00Z"},{"alias":"c","url":"https://gitlab.com/a/b","added_at":"2026-12-10T00:00:00Z"}]}`,
		`{"version":1,"projects":[{"alias":"b","url":"http://gitlab.com/a/b","added_at":"2026-12-10T00:00:00Z"}]}`,
		`not json`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newGitLinks(path); err == nil {
			t.Fatalf("corrupt registry accepted: %s", body)
		}
	}
}

// An operator's GitHub project and a link project may not share an alias, in
// either order.
func TestGitLinkAndGitHubProjectsShareOneAliasSpace(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if response := addGitLink(h, "https://gitlab.com/group/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("link add: %d %s", response.Code, response.Body.String())
	}
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"alias":"gadgets-2"`) {
		t.Fatalf("GitHub add after link: %d %s", response.Code, response.Body.String())
	}
	if response := addGitLink(h, "https://gitlab.com/other/gadgets-2"); response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"alias":"gadgets-2-2"`) {
		t.Fatalf("link add after GitHub: %d %s", response.Code, response.Body.String())
	}
}

func TestGitLinkProjectsAreOfferedOnlyWithRemoteWorkers(t *testing.T) {
	h := newGitHubTestHandlerWith(t, "", nil, false)
	if response := addGitLink(h, "https://gitlab.com/group/site"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("link add without remote Worker: %d %s", response.Code, response.Body.String())
	}
	if status := gitLinkStatusOf(t, h); status.Available {
		t.Fatal("link projects reported available without a remote Worker")
	}
}

func gitLinkClaimBody(gitProjects bool) string {
	return fmt.Sprintf(`{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"git_projects":%t}`, gitProjects)
}

func TestGitLinkClaimCarriesNoCredentialAndNoPolicy(t *testing.T) {
	store := &githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: projectClaimFor("site")}}
	h := newGitHubTestHandlerWith(t, "", &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	if response := addGitLink(h, "https://gitlab.com/group/site"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	response := remoteRequest(h, "/v1/worker/claims", gitLinkClaimBody(true), remoteTestSecret)
	if response.Code != http.StatusOK {
		t.Fatalf("link claim: %d %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, want := range []string{`"git_project":{"alias":"site","url":"https://gitlab.com/group/site"}`} {
		if !strings.Contains(body, want) {
			t.Fatalf("link claim lacks %s: %s", want, body)
		}
	}
	if strings.Contains(body, `"github_project"`) || strings.Contains(body, `"token"`) {
		t.Fatalf("link claim carried a credential or GitHub project: %s", body)
	}
	if store.bound.Provider != "" {
		t.Fatalf("link project bound a publication policy: %+v", store.bound)
	}
}

func TestGitLinkProjectsAreNotOfferedToWorkersWithoutTheCapability(t *testing.T) {
	store := &githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: projectClaimFor("widget")}}
	h := newGitHubTestHandlerWith(t, "", &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	if response := addGitLink(h, "https://gitlab.com/group/site"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := remoteRequest(h, "/v1/worker/claims", gitLinkClaimBody(false), remoteTestSecret); response.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", response.Code, response.Body.String())
	}
	if slices.Contains(store.claimRepositories, "site") {
		t.Fatalf("Worker without git_projects was offered a link project: %v", store.claimRepositories)
	}
}

func TestGitLinkProjectsAreNotReachableBySubmittersOrTeammates(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	if response := addGitLink(h, "https://gitlab.com/group/site"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	calls := []struct{ method, path, body string }{
		{http.MethodGet, "/v1/git/projects", ""},
		{http.MethodPost, "/v1/git/projects", `{"url":"https://gitlab.com/group/other"}`},
		{http.MethodDelete, "/v1/git/projects/site", ""},
	}
	for _, principal := range []restserver.Principal{{ID: "alice", Role: "submitter"}, {ID: "bob", Role: "submitter"}} {
		for _, call := range calls {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(call.method, call.path, strings.NewReader(call.body))
			request.Header.Set("Content-Type", "application/json")
			h.ServeAsDashboardSubmitter(response, request, principal)
			if response.Code != http.StatusNotFound {
				t.Fatalf("%s %s as %s: %d %s; want 404", call.method, call.path, principal.ID, response.Code, response.Body.String())
			}
		}
	}
	if projects := h.gitLinks.list(); len(projects) != 1 || projects[0].Alias != "site" {
		t.Fatalf("non-operator calls changed the link list: %+v", projects)
	}
}

func TestRemovingGitLinkCancelsItsQueuedJobsOnly(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	if response := addGitLink(h, "https://gitlab.com/group/site"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	submit := func(repository, key string) string {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(fmt.Sprintf(`{"repository":%q,"task":"make a change"}`, repository)))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		h.ServeAsDashboardOperator(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("submit %s: %d %s", repository, response.Code, response.Body.String())
		}
		var created struct {
			Job struct {
				ID string `json:"id"`
			} `json:"job"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.Job.ID == "" {
			t.Fatalf("submit response: %s", response.Body.String())
		}
		return created.Job.ID
	}
	linkJob := submit("site", "key-link-project")
	otherJob := submit("widget", "key-link-widget")
	if response := gitLinkCall(h, http.MethodDelete, "/v1/git/projects/site", ""); response.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", response.Code, response.Body.String())
	}
	job, err := h.manager.Get(linkJob)
	if err != nil || job.Status != restjobs.StatusCanceled {
		t.Fatalf("queued link job status = %v, %v; want canceled", job.Status, err)
	}
	other, err := h.manager.Get(otherJob)
	if err != nil || other.Status != restjobs.StatusQueued {
		t.Fatalf("other job status = %v, %v; want queued", other.Status, err)
	}
}
