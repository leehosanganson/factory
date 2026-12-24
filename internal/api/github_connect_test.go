package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	githubTestToken     = "github_pat_SENTINEL_0123456789abcdef"
	githubOtherToken    = "github_pat_WRONG_0123456789abcdef"
	githubTokenLastFour = "cdef"
)

// newFakeGitHub answers the two GitHub calls Factory makes. Repositories whose
// name ends in /missing, /moved, or /readonly exercise the refusal paths.
func newFakeGitHub(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+githubTestToken || r.Header.Get("Accept") != "application/vnd.github+json" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Bad credentials")
			return
		}
		switch {
		case r.URL.Path == "/user":
			writeJSON(w, http.StatusOK, map[string]any{"login": "octo-user", "id": 4242, "name": "Octo User"})
		case strings.HasSuffix(r.URL.Path, "/missing"):
			writeError(w, http.StatusNotFound, "not_found", "Not Found")
		case strings.HasSuffix(r.URL.Path, "/moved"):
			http.Redirect(w, r, "/repos/octo/elsewhere", http.StatusMovedPermanently)
		case strings.HasSuffix(r.URL.Path, "/readonly"):
			writeJSON(w, http.StatusOK, map[string]any{"default_branch": "main", "permissions": map[string]bool{"push": false, "pull": true}})
		case strings.HasPrefix(r.URL.Path, "/repos/"):
			branch := "main"
			if strings.HasSuffix(r.URL.Path, "/trunked") {
				branch = "trunk"
			}
			writeJSON(w, http.StatusOK, map[string]any{"default_branch": branch, "permissions": map[string]bool{"push": true, "pull": true}})
		default:
			writeError(w, http.StatusNotFound, "not_found", "Not Found")
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func newGitHubTestHandler(t *testing.T, apiBase string) *Handler {
	return newGitHubTestHandlerWith(t, apiBase, nil, true)
}

// newGitHubTestHandlerWith builds the GitHub test handler with an optional remote
// Worker API and the projects-remote gate set as given.
func newGitHubTestHandlerWith(t *testing.T, apiBase string, remote *RemoteWorkerAPIConfig, projectsRemote bool) *Handler {
	t.Helper()
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "model-key-secret")
	if err := os.WriteFile(secretPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret, err := restserver.LoadModelKeySecret(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(newTestManager(t, managerConfig(4, 8, 8)), key, Config{
		MaxRequestBodyBytes:  4096,
		MaxTaskBytes:         128,
		RepositoryAliases:    map[string]struct{}{"widget": {}},
		DashboardOperatorID:  "admin",
		ModelKeySecret:       secret,
		GitHubTokenFile:      filepath.Join(dir, "github-token.json"),
		GitHubProjectsFile:   filepath.Join(dir, "projects.json"),
		GitLinkProjectsFile:  filepath.Join(dir, "git-projects.json"),
		GitHubProjectsRemote: projectsRemote,
		RemoteWorkerAPI:      remote,
		Ready:                func() bool { return true },
		ReadyError:           func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.github.apiBase = apiBase
	h.github.client = &http.Client{Timeout: time.Second, CheckRedirect: h.github.client.CheckRedirect}
	return h
}

func githubCall(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	h.ServeAsDashboardOperator(response, request)
	return response
}

func connectGitHub(t *testing.T, h *Handler, token string) {
	t.Helper()
	if response := githubCall(h, http.MethodPost, "/v1/github/token", fmt.Sprintf(`{"token":%q}`, token)); response.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", response.Code, response.Body.String())
	}
}

func addGitHubProject(h *Handler, repository string) *httptest.ResponseRecorder {
	return githubCall(h, http.MethodPost, "/v1/github/projects", fmt.Sprintf(`{"repository":%q}`, repository))
}

func TestGitHubConnectionValidationMessages(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	cases := []struct {
		name, token string
		status      int
		message     string
	}{
		{"rejected token", githubOtherToken, http.StatusUnprocessableEntity, "GitHub did not accept that token."},
		{"token with a space", "github_pat with space", http.StatusBadRequest, "Paste the token GitHub gave you. It should have no spaces."},
	}
	for _, c := range cases {
		response := githubCall(h, http.MethodPost, "/v1/github/token", fmt.Sprintf(`{"token":%q}`, c.token))
		if response.Code != c.status || !strings.Contains(response.Body.String(), c.message) {
			t.Fatalf("%s: %d %s", c.name, response.Code, response.Body.String())
		}
	}
	connectGitHub(t, h, githubTestToken)

	for _, c := range []struct {
		repository string
		status     int
		message    string
	}{
		{"octo/missing", http.StatusUnprocessableEntity, "That repository was not found, or this token cannot see it. Check the name, and that the token includes this repository."},
		{"octo/readonly", http.StatusUnprocessableEntity, "This token can read the repository but not change it. Give it Contents and Pull requests: Read and write."},
		{"octo/moved", http.StatusUnprocessableEntity, "That repository was not found, or this token cannot see it. Check the name, and that the token includes this repository."},
		{"not a repository", http.StatusBadRequest, "Enter the repository as owner/repo, such as octo-org/widgets."},
	} {
		if response := addGitHubProject(h, c.repository); response.Code != c.status || !strings.Contains(response.Body.String(), c.message) {
			t.Fatalf("%s: %d %s", c.repository, response.Code, response.Body.String())
		}
	}

	h.github.apiBase = "http://127.0.0.1:1"
	if response := githubCall(h, http.MethodPost, "/v1/github/token", fmt.Sprintf(`{"token":%q}`, githubTestToken)); response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "Factory could not reach GitHub. Try again.") {
		t.Fatalf("unreachable GitHub: %d %s", response.Code, response.Body.String())
	}
}

func TestGitHubRepositoryInputIsNormalizedAndBounded(t *testing.T) {
	for input, want := range map[string]string{
		"octo/widgets":                        "octo/widgets",
		"  octo/widgets  ":                    "octo/widgets",
		"https://github.com/octo/widgets":     "octo/widgets",
		"https://github.com/octo/widgets.git": "octo/widgets",
		"octo/widgets/":                       "octo/widgets",
	} {
		if got, ok := normalizeGitHubRepository(input); !ok || got != want {
			t.Fatalf("%q normalized to %q %v", input, got, ok)
		}
	}
	for _, input := range []string{"", "octo", "octo/widgets/extra", "octo/..", "octo/.hidden", "octo/widgets.git.git", "octo/wid gets", "https://example.com/octo/widgets", "octo/" + strings.Repeat("a", 101)} {
		if got, ok := normalizeGitHubRepository(input); ok {
			t.Fatalf("%q accepted as %q", input, got)
		}
	}
}

func TestGitHubAliasDerivationAndCollisions(t *testing.T) {
	for name, want := range map[string]string{
		"Widgets.IO": "widgets-io",
		"__x__":      "x",
		"---":        "project",
		"Café Tools": "caf--tools",
		"Plain":      "plain",
		"a-b_c.d":    "a-b-c-d",
	} {
		if got := deriveGitHubAlias(name); got != want {
			t.Fatalf("%q derived %q, want %q", name, got, want)
		}
	}
	if got := deriveGitHubAlias(strings.Repeat("a", 60)); len(got) != 39 {
		t.Fatalf("long name derived %d characters", len(got))
	}

	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	want := [][2]string{{"octo/widget", "widget-2"}, {"octo/local", "local-2"}, {"other/widget", "widget-3"}, {"octo/trunked", "trunked"}}
	for _, pair := range want {
		repository, alias := pair[0], pair[1]
		response := addGitHubProject(h, repository)
		if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"alias":"`+alias+`"`) {
			t.Fatalf("%s: %d %s", repository, response.Code, response.Body.String())
		}
	}
	if status := githubCall(h, http.MethodGet, "/v1/github", "").Body.String(); !strings.Contains(status, `"base_branch":"trunk"`) {
		t.Fatalf("base branch not taken from GitHub: %s", status)
	}
	if response := addGitHubProject(h, "octo/widget"); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "already connected") {
		t.Fatalf("duplicate repository: %d %s", response.Code, response.Body.String())
	}
}

func TestGitHubProjectRegistryIsBoundedAndAccessorNeedsAToken(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	if _, _, ok := h.githubProject("widget-2"); ok {
		t.Fatal("project reachable before connecting")
	}
	connectGitHub(t, h, githubTestToken)
	h.github.mu.Lock()
	for i := range maxGitHubProjects {
		h.github.projects = append(h.github.projects, GitHubProject{Alias: fmt.Sprintf("filler-%d", i), Repository: fmt.Sprintf("filler/r%d", i), BaseBranch: "main"})
	}
	h.github.mu.Unlock()
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "project_limit") {
		t.Fatalf("project cap: %d %s", response.Code, response.Body.String())
	}
	h.github.mu.Lock()
	h.github.projects = h.github.projects[:0]
	h.github.mu.Unlock()

	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	project, token, ok := h.githubProject("gadgets")
	if !ok || token != githubTestToken || project.Repository != "octo/gadgets" {
		t.Fatalf("accessor: %+v %q %v", project, token, ok)
	}
	if response := githubCall(h, http.MethodDelete, "/v1/github", ""); response.Code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", response.Code, response.Body.String())
	}
	if _, _, ok := h.githubProject("gadgets"); ok {
		t.Fatal("project reachable after disconnecting")
	}
}

func TestGitHubRoutesAreOperatorOnlyAndTokenNeverLeaves(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	submitter := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(submitter, httptest.NewRequest(http.MethodGet, "/v1/github", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if submitter.Code != http.StatusNotFound {
		t.Fatalf("submitter reached GitHub settings: %d", submitter.Code)
	}
	if response := request(h, http.MethodGet, "/v1/github", "", true); response.Code != http.StatusNotFound {
		t.Fatalf("API caller reached GitHub settings: %d", response.Code)
	}

	bodies := []string{}
	record := func(response *httptest.ResponseRecorder) { bodies = append(bodies, response.Body.String()) }
	record(githubCall(h, http.MethodGet, "/v1/github", ""))
	record(githubCall(h, http.MethodPost, "/v1/github/token", fmt.Sprintf(`{"token":%q}`, githubTestToken)))
	record(addGitHubProject(h, "octo/gadgets"))
	record(githubCall(h, http.MethodGet, "/v1/github", ""))
	record(githubCall(h, http.MethodPost, "/v1/github/token", fmt.Sprintf(`{"token":%q}`, githubOtherToken)))
	record(githubCall(h, http.MethodGet, "/v1/github", ""))
	record(githubCall(h, http.MethodGet, "/v1/operations", ""))
	for _, body := range bodies {
		if strings.Contains(body, githubTestToken) || strings.Contains(body, "SENTINEL") {
			t.Fatalf("token leaked in response: %s", body)
		}
	}
	status := githubCall(h, http.MethodGet, "/v1/github", "")
	var got GitHubStatus
	if err := json.Unmarshal(status.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Available || !got.Connected || got.Login != "octo-user" || got.TokenLastFour != githubTokenLastFour || len(got.Projects) != 1 || got.Projects[0].Alias != "gadgets" {
		t.Fatalf("status %+v", got)
	}
	data, err := os.ReadFile(h.github.tokenPath)
	if err != nil || strings.Contains(string(data), "SENTINEL") {
		t.Fatalf("sealed file missing or holds the token in clear: %v", err)
	}
	if info, err := os.Stat(h.github.tokenPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode: %v %v", info, err)
	}
	if info, err := os.Stat(h.github.projectsPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("projects file mode: %v %v", info, err)
	}
}

func TestGitHubProjectsAreAcceptedWithoutRestartAndRevokedOnDelete(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	submit := func(repository string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(fmt.Sprintf(`{"repository":%q,"task":"make a change"}`, repository)))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "key-"+repository)
		h.ServeAsDashboardOperator(response, request)
		return response
	}
	if response := submit("gadgets"); response.Code != http.StatusBadRequest {
		t.Fatalf("unconnected project admitted: %d %s", response.Code, response.Body.String())
	}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if got, _, _, err := h.ProjectNames(restserver.Principal{ID: "admin", Role: "operator"}); err != nil || !slices.Equal(got, []string{"gadgets", "widget"}) {
		t.Fatalf("Repositories() = %v", got)
	}
	if response := submit("gadgets"); response.Code >= 300 || response.Code < 200 {
		t.Fatalf("project submission: %d %s", response.Code, response.Body.String())
	}
	if response := githubCall(h, http.MethodDelete, "/v1/github/projects/gadgets", ""); response.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", response.Code, response.Body.String())
	}
	if response := submit("gadgets"); response.Code != http.StatusBadRequest {
		t.Fatalf("removed project admitted: %d %s", response.Code, response.Body.String())
	}
	if got, _, _, err := h.ProjectNames(restserver.Principal{ID: "admin", Role: "operator"}); err != nil || !slices.Equal(got, []string{"widget"}) {
		t.Fatalf("Repositories() after removal = %v", got)
	}
	if response := githubCall(h, http.MethodDelete, "/v1/github/projects/missing", ""); response.Code != http.StatusNotFound {
		t.Fatalf("removing unknown project: %d", response.Code)
	}
}

func TestGitHubStoreReloadsAndFailsClosed(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	secret, _ := h.config.ModelKeySecret.Key()
	aliases := map[string]struct{}{"widget": {}}

	reloaded, err := newGitHubConnect(h.github.tokenPath, h.github.projectsPath, secret, aliases)
	if err != nil {
		t.Fatal(err)
	}
	if project, token, ok := (&Handler{github: reloaded}).githubProject("gadgets"); !ok || project.Repository != "octo/gadgets" || token != githubTestToken {
		t.Fatalf("reloaded project %+v %v", project, ok)
	}
	if _, err := newGitHubConnect(h.github.tokenPath, h.github.projectsPath, [32]byte{9}, aliases); err == nil || strings.Contains(err.Error(), "SENTINEL") {
		t.Fatalf("foreign secret opened the token: %v", err)
	}

	corrupt := filepath.Join(t.TempDir(), "projects.json")
	if err := os.WriteFile(corrupt, []byte(`{"version":1,"projects":[{"alias":"widget","repository":"octo/widget","base_branch":"main"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newGitHubConnect(filepath.Join(t.TempDir(), "absent.json"), corrupt, secret, aliases); err == nil {
		t.Fatal("project alias colliding with a configured repository loaded")
	}
	if err := os.WriteFile(corrupt, []byte(`{"version":1,"projects":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newGitHubConnect(filepath.Join(t.TempDir(), "absent.json"), corrupt, secret, aliases); err == nil {
		t.Fatal("corrupt projects file loaded")
	}
	if err := os.WriteFile(h.github.tokenPath, []byte(`{"version":1,"nonce":[1],"sealed":[2]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newGitHubConnect(h.github.tokenPath, "", secret, aliases); err == nil {
		t.Fatal("corrupt token file loaded")
	}
}

func TestGitHubTokenFileWithoutSecretFailsStartup(t *testing.T) {
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := New(newTestManager(t, managerConfig(4, 8, 8)), key, Config{MaxRequestBodyBytes: 256, MaxTaskBytes: 128, RepositoryAliases: map[string]struct{}{"widget": {}}, GitHubTokenFile: filepath.Join(dir, "t.json"), GitHubProjectsFile: filepath.Join(dir, "p.json")}); err == nil {
		t.Fatal("GitHub connection started without a model key secret")
	}
	if _, err := New(newTestManager(t, managerConfig(4, 8, 8)), key, Config{MaxRequestBodyBytes: 256, MaxTaskBytes: 128, RepositoryAliases: map[string]struct{}{"widget": {}}, GitHubTokenFile: filepath.Join(dir, "t.json")}); err == nil {
		t.Fatal("token file without projects file started")
	}
}

func TestGitHubProjectsAreRejectedWhenTheRemoteWorkerAPIIsOff(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	h.config.GitHubProjectsRemote = false
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if got, _, _, err := h.ProjectNames(restserver.Principal{ID: "admin", Role: "operator"}); err != nil || !slices.Equal(got, []string{"widget"}) {
		t.Fatalf("Repositories() = %v", got)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(`{"repository":"gadgets","task":"make a change"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "key-gadgets-off")
	h.ServeAsDashboardOperator(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("project admitted without the remote Worker API: %d %s", response.Code, response.Body.String())
	}
}

func TestGitHubCommitIdentityComesFromTheSavedAccount(t *testing.T) {
	cases := []struct {
		name string
		user gitHubAccount
		want gitHubIdentity
	}{
		{"display name", gitHubAccount{ID: 4242, Login: "octo-user", Name: "  Octo User "}, gitHubIdentity{Name: "Octo User", Email: "4242+octo-user@users.noreply.github.com"}},
		{"no display name", gitHubAccount{ID: 7, Login: "octo-user"}, gitHubIdentity{Name: "octo-user", Email: "7+octo-user@users.noreply.github.com"}},
		{"unsafe display name", gitHubAccount{ID: 7, Login: "octo-user", Name: "Octo <evil>\nX"}, gitHubIdentity{Name: "octo-user", Email: "7+octo-user@users.noreply.github.com"}},
		{"overlong display name", gitHubAccount{ID: 7, Login: "octo-user", Name: strings.Repeat("n", 101)}, gitHubIdentity{Name: "octo-user", Email: "7+octo-user@users.noreply.github.com"}},
	}
	for _, tc := range cases {
		if got := identityForAccount(tc.user); got != tc.want {
			t.Fatalf("%s: identity = %+v, want %+v", tc.name, got, tc.want)
		}
		if !validGitHubIdentity(tc.want) {
			t.Fatalf("%s: identity rejected", tc.name)
		}
	}
	if validGitHubIdentity(gitHubIdentity{Name: "a\nb", Email: "x@users.noreply.github.com"}) {
		t.Fatal("identity with a newline was accepted")
	}

	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if got := h.github.identityLocked(); got != (gitHubIdentity{Name: "Octo User", Email: "4242+octo-user@users.noreply.github.com"}) {
		t.Fatalf("saved identity = %+v", got)
	}
	reloaded := &githubConnect{aead: h.github.aead, tokenPath: h.github.tokenPath, projectsPath: h.github.projectsPath}
	if err := reloaded.loadToken(); err != nil {
		t.Fatal(err)
	}
	if reloaded.identity != h.github.identity || reloaded.token == "" {
		t.Fatalf("reloaded identity = %+v, token set = %v", reloaded.identity, reloaded.token != "")
	}
}
