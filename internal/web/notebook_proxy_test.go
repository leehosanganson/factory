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
	const live = "/house/pages/plan.md/live"
	paths := []string{
		"", "/working", "/house/pages", "/house/pages/plan.md",
		history, history + "/v1", history + "/v1/restore",
		"/house/download", "/house/download/plan.docx", "/house/sources", result,
		"/unknown", "//pages", "/house/download/.docx", "/house/download/plan.md",
		history + "//restore", "/house/results//keep",
		live, live + "/events", live + "/steps", live + "/presence", live + "/save",
		live + "/suggestions/keep-all", live + "/suggestions/drop-all", live + "/suggestions/s-1/keep",
		live + "/suggestions/s-1/drop", live + "/suggestions/s-1/other", live + "/suggestions//keep", live + "/other",
		live + "/comments", live + "/comments/pc-1/replies", live + "/comments/pc-1/resolve", live + "/comments/pc-1/reopen",
		live + "/comments/pc-1/messages/cm-1", live + "/comments/pc-1", live + "/comments//resolve", live + "/comments/pc-1/messages/",
		"/house/delegations", "/house/delegations/d-1", "/house/delegations/d-1/cancel", "/house/delegations/d-1/other",
		"/house/delegations//cancel",
	}
	for _, action := range restapi.NotebookResultActions() {
		paths = append(paths, result+"/"+action)
	}
	for _, suffix := range paths {
		for _, extra := range []string{"", "/", "/junk"} {
			path := root + suffix + extra
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
				want := restapi.NotebookRouteAllowed(path, method)
				if got := dashboardProxyAllowed("/ui/api"+path, method); got != want {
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
		{"/ui/api/v1/folder/notebooks/search", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/search", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/search/pages/plan.md/links", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/search/pages/plan.md/links", http.MethodPut, false},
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
		{"/ui/api/v1/folder/notebooks/house/pictures", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pictures", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pictures/a.png", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pictures/a.png", http.MethodPut, false},
		{"/ui/api/v1/folder/notebooks/house/pictures/a.png", http.MethodDelete, false},
		{"/ui/api/v1/folder/notebooks/house/pictures/a/b.png", http.MethodGet, false},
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
		{"/ui/api/v1/folder/notebooks/house/results/job-1/pictures/before/plan.png", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/pictures/after/plan.png", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/pictures/after/plan.png", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/pictures/plan.png", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/decide", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/decide", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/decide/extra", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/combine", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/choose", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/keep", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/discard", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/restore-before", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/results/job-1/other", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/restore", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/history//restore", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/events", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/steps", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/steps", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/presence", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/save", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/suggestions/keep-all", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/suggestions/drop-all", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/suggestions/s-1/keep", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/suggestions/s-1/drop", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/suggestions/s-1/other", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments/pc-1", http.MethodDelete, false},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments/pc-1/replies", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments/pc-1/resolve", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments/pc-1/reopen", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments/pc-1/messages/cm-1", http.MethodDelete, true},
		{"/ui/api/v1/folder/notebooks/house/pages/plan.md/live/comments/pc-1/messages/cm-1", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/delegations", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/delegations", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/delegations/d-1", http.MethodGet, true},
		{"/ui/api/v1/folder/notebooks/house/delegations/d-1", http.MethodPost, false},
		{"/ui/api/v1/folder/notebooks/house/delegations/d-1/cancel", http.MethodPost, true},
		{"/ui/api/v1/folder/notebooks/house/delegations/d-1/cancel", http.MethodGet, false},
		{"/ui/api/v1/folder/notebooks/house/delegations/d-1/other", http.MethodPost, false},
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
	// The live stream takes its three query parameters through the proxy and no others: the API
	// answers the allowed ones in JSON, the proxy refuses the rest with a plain 404.
	events := "/ui/api/v1/folder/notebooks/house/pages/plan.md/live/events"
	for query, reachesAPI := range map[string]bool{
		"client_id=c-1&epoch=e1&from_seq=0":     true,
		"client_id=c-1":                         true,
		"client_id=c-1&epoch=e1&from_seq=0&x=1": false,
		"client_id=c-1&client_id=c-2":           false,
		"client_id=":                            false,
	} {
		response := send(http.MethodGet, events+"?"+query, "", "", "https://factory.example")
		gotAPI := response.Header().Get("Content-Type") == "application/json" && strings.Contains(response.Body.String(), `"error"`)
		if gotAPI != reachesAPI || (!reachesAPI && response.Code != http.StatusNotFound) {
			t.Fatalf("stream query %q: status=%d body=%s, want reaching the API %t", query, response.Code, response.Body.String(), reachesAPI)
		}
	}
	if response := send(http.MethodGet, "/ui/api/v1/folder/notebooks/house/pages/plan.md/live?client_id=c-1", "", "", "https://factory.example"); response.Code != http.StatusNotFound || response.Header().Get("Content-Type") == "application/json" {
		t.Fatalf("open with a query: status=%d body=%s", response.Code, response.Body.String())
	}
	// A page's name comes encoded in the address. Nothing else may.
	for path, reachesAPI := range map[string]bool{
		"house/pages/Opening%20hours.md": true, "house/pages/100%25%20%5Bdraft%5D%20%231.md/live": true, "house/pages/%E6%97%A5%E6%9C%AC%E8%AA%9E.md/history": true,
		"house/pages/a%2Fb.md": false, "house/pages/%2E%2E%2F..%2Fjobs.md": false, "ho%75se/pages/plan.md": false, "house/pages/Opening%20hours.md%2Flive": false,
	} {
		response := send(http.MethodGet, "/ui/api/v1/folder/notebooks/"+path, "", "", "https://factory.example")
		if gotAPI := strings.Contains(response.Body.String(), `"error"`); gotAPI != reachesAPI || (!reachesAPI && response.Code != http.StatusNotFound) {
			t.Fatalf("%s: status=%d body=%s, want reaching the API %t", path, response.Code, response.Body, reachesAPI)
		}
	}
	// Live writes need CSRF and the same origin; with them they reach the API, which answers in JSON.
	live := "/ui/api/v1/folder/notebooks/house/pages/plan.md/live"
	delegations := "/ui/api/v1/folder/notebooks/house/delegations"
	for _, path := range []string{live + "/steps", live + "/presence", live + "/save", live + "/suggestions/s-1/keep", live + "/suggestions/drop-all", live + "/comments", live + "/comments/pc-1/replies", live + "/comments/pc-1/resolve", live + "/comments/pc-1/reopen", delegations, delegations + "/d-1/cancel"} {
		if rejected := send(http.MethodPost, path, `{"epoch":"e1"}`, "", "https://factory.example"); rejected.Code != http.StatusForbidden {
			t.Fatalf("%s without CSRF status=%d; want 403", path, rejected.Code)
		}
		if rejected := send(http.MethodPost, path, `{"epoch":"e1"}`, sessionData.CSRF, "https://other.example"); rejected.Code != http.StatusForbidden {
			t.Fatalf("%s cross-origin status=%d; want 403", path, rejected.Code)
		}
		accepted := send(http.MethodPost, path, `{"epoch":"e1"}`, sessionData.CSRF, "https://factory.example")
		if accepted.Code == http.StatusForbidden || accepted.Header().Get("Content-Type") != "application/json" || !strings.Contains(accepted.Body.String(), `"error"`) {
			t.Fatalf("%s with CSRF was not passed to the API: status=%d body=%s", path, accepted.Code, accepted.Body.String())
		}
	}

	message := live + "/comments/pc-1/messages/cm-1"
	if rejected := send(http.MethodDelete, message, "", "", "https://factory.example"); rejected.Code != http.StatusForbidden {
		t.Fatalf("delete without CSRF status=%d; want 403", rejected.Code)
	}
	if accepted := send(http.MethodDelete, message, "", sessionData.CSRF, "https://factory.example"); accepted.Code != http.StatusServiceUnavailable || !strings.Contains(accepted.Body.String(), `"notebook_unavailable"`) {
		t.Fatalf("delete was not passed to the API: status=%d body=%s", accepted.Code, accepted.Body.String())
	}

	writes := []struct{ method, path, body string }{
		{http.MethodPut, "/ui/api/v1/folder/notebooks/house/pages/plan.md", `{"content":"# Plan\n","base_hash":""}`},
		{http.MethodPost, "/ui/api/v1/folder/notebooks/house/sources", `{"upload":"0123456789abcdef0123456789abcdef","file":"a.txt","offset":0,"data":"aGk=","done":true}`},
		{http.MethodPost, "/ui/api/v1/folder/notebooks/house/pictures", `{"upload":"0123456789abcdef0123456789abcdef","file":"a.png","offset":0,"data":"aGk=","done":true}`},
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
