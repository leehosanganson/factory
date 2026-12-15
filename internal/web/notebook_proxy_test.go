package restweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestNotebookProxyMatchesAPI(t *testing.T) {
	const root = "/v1/folder/notebooks"
	const history = "/house/pages/plan.md/history"
	const result = "/house/results/job-1"
	paths := []string{
		"", "/working", "/house/pages", "/house/pages/plan.md",
		history, history + "/v1", history + "/v1/restore",
		"/house/download", "/house/download/plan.docx", "/house/sources", result,
		"/unknown", "//pages", "/house/download/.docx", "/house/download/plan.md",
		history + "//restore", "/house/results//keep",
	}
	for _, action := range restapi.NotebookResultActions() {
		paths = append(paths, result+"/"+action)
	}
	for _, suffix := range paths {
		for _, extra := range []string{"", "/", "/junk"} {
			path := root + suffix + extra
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
				want := restapi.NotebookRouteAllowed(path, method)
				if got := notebookProxyAllowed("/ui/api"+path, method); got != want {
					t.Errorf("%s %s: proxy allowed = %t, API allowed = %t", method, path, got, want)
				}
			}
		}
	}
}

func TestNotebookProxyAllowsOnlyNotebookRouteShapes(t *testing.T) {
	cases := []struct {
		path, method string
		want         bool
	}{
		{"/ui/api/v1/folder/notebooks", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks", http.MethodDelete, false},
		{"/ui/api/v1/folder/notebooks/working", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/working", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooksX", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pages", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pages", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/download", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/download", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/sources", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/sources", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/sources", http.MethodPut, false},
		{"/ui/api/v1/folder/notebooks/house/sources", http.MethodDelete, false},
		{"/ui/api/v1/folder/notebooks/house/sources/paper.pdf", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks//sources", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/download", http.MethodPut, false},
		{"/ui/api/v1/folder/notebooks/house/download/extra", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks//download", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/download/plan.docx", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/download/plan.docx", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/download/plan.docx", http.MethodPut, false},
		{"/ui/api/v1/folder/notebooks/house/download/.docx", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/download/plan.md", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/download/plan.docx/extra", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks//download/plan.docx", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md", http.MethodPut, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md", http.MethodDelete, false},
		{"/ui/api/v1/folder/notebooks/house/pages/a/b.md", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks//pages/plan.md", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history/" + strings.Repeat("a", 40), http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history/" + strings.Repeat("a", 40), http.MethodPut, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history/" + strings.Repeat("a", 40) + "/restore", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history/" + strings.Repeat("a", 40) + "/restore", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history/" + strings.Repeat("a", 40) + "/other", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history/" + strings.Repeat("a", 40) + "/restore/x", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/combine", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/combine", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/choose", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/choose", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/choose/extra", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/other", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/restore", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history//restore", http.MethodPost, false},
	}
	for _, tc := range cases {
		if got := dashboardProxyAllowed(tc.path, tc.method); got != tc.want {
			t.Fatalf("dashboardProxyAllowed(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
		if got := submitterProxyAllowed(tc.path, tc.method); got != tc.want {
			t.Fatalf("submitterProxyAllowed(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestNotebookWritesThroughProxyNeedCSRFAndSameOrigin(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "notebook-proxy.db"), restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	handler := testWebHandlerWithManager(t, store)

	for _, token := range []string{"web-test-token", "submitter-test-token"} {
		testNotebookProxyWrites(t, handler, token)
	}
}

func testNotebookProxyWrites(t *testing.T, handler http.Handler, token string) {
	t.Helper()
	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {token}}.Encode()))
	login.Host = "factory.example"
	login.Header.Set("Origin", "https://factory.example")
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResponse := httptest.NewRecorder()
	handler.ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loginResponse.Code, loginResponse.Body.String())
	}
	cookie := loginResponse.Result().Cookies()[0]
	var sessionData struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(loginResponse.Body.Bytes(), &sessionData); err != nil || sessionData.CSRF == "" {
		t.Fatalf("login response=%s err=%v", loginResponse.Body.String(), err)
	}

	send := func(method, path, body, csrf, origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Host = "factory.example"
		request.Header.Set("Origin", origin)
		request.Header.Set("Content-Type", "application/json")
		if csrf != "" {
			request.Header.Set("X-CSRF-Token", csrf)
		}
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	writes := []struct{ method, path, body string }{
		{http.MethodPut, "/ui/api/v1/folder/notebooks/house/pages/plan.md", `{"content":"# Plan\n","base_hash":""}`},
		{http.MethodPost, "/ui/api/v1/folder/notebooks/house/sources", `{"upload":"0123456789abcdef0123456789abcdef","file":"a.txt","offset":0,"data":"aGk=","done":true}`},
	}
	for _, write := range writes {
		if rejected := send(write.method, write.path, write.body, "", "https://factory.example"); rejected.Code != http.StatusForbidden {
			t.Fatalf("%s %s without CSRF status=%d body=%s; want 403", write.method, write.path, rejected.Code, rejected.Body.String())
		}
		if rejected := send(write.method, write.path, write.body, sessionData.CSRF, "https://other.example"); rejected.Code != http.StatusForbidden {
			t.Fatalf("%s %s cross-origin status=%d; want 403", write.method, write.path, rejected.Code)
		}
		// With CSRF the request reaches the API, where no Worker is connected.
		accepted := send(write.method, write.path, write.body, sessionData.CSRF, "https://factory.example")
		if accepted.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s with CSRF was not passed to the API: status=%d body=%s", write.method, write.path, accepted.Code, accepted.Body.String())
		}
	}
}
