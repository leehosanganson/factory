package restweb

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
)

func testWebHandler(t *testing.T) http.Handler {
	t.Helper()
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 4, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	return testWebHandlerWithManager(t, manager)
}

func testWebHandlerWithManager(t *testing.T, manager restjobs.Manager) http.Handler {
	t.Helper()
	return testWebHandlerWithProvider(t, manager, "")
}

func testWebHandlerWithProvider(t *testing.T, manager restjobs.Manager, provider string, configure ...func(*restapi.Config)) http.Handler {
	t.Helper()
	keyPath := t.TempDir() + "/key"
	if err := os.WriteFile(keyPath, []byte("legacy-web-test-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("web-test-token"))
	submitterDigest := sha256.Sum256([]byte("submitter-test-token"))
	verifierPath := t.TempDir() + "/principals.json"
	verifier, _ := json.Marshal(map[string]any{"version": 1, "principals": []any{
		map[string]string{"id": "admin", "token_sha256": hex.EncodeToString(digest[:])},
		map[string]string{"id": "alice", "token_sha256": hex.EncodeToString(submitterDigest[:])},
	}})
	if err := os.WriteFile(verifierPath, verifier, 0o600); err != nil {
		t.Fatal(err)
	}
	resolver, err := restserver.LoadPrincipalResolver(restserver.Config{APIKeyFile: keyPath, Principals: []restserver.PrincipalConfig{{ID: "admin", Role: "operator", TokenFile: verifierPath, Enabled: true}, {ID: "alice", Role: "submitter", TokenFile: verifierPath, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	key := resolver.APIKey()
	config := restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, DashboardOperatorID: "admin", ProviderBackend: provider, Ready: func() bool { return true }}
	for _, change := range configure {
		change(&config)
	}
	api, err := restapi.New(manager, key, config)
	if err != nil {
		t.Fatal(err)
	}
	return New(api, "admin")
}

func TestSubmitterLoginUsesNamedTokenButNotLegacyKey(t *testing.T) {
	handler := testWebHandler(t)
	for _, tc := range []struct {
		token  string
		status int
		role   string
	}{
		{"submitter-test-token", http.StatusOK, `"role":"submitter"`},
		{"legacy-web-test-token", http.StatusUnauthorized, ""},
	} {
		request := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {tc.token}}.Encode()))
		request.Host = "factory.example"
		request.Header.Set("Origin", "https://factory.example")
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.status || tc.role != "" && !strings.Contains(response.Body.String(), tc.role) {
			t.Errorf("login token %q status=%d body=%s", tc.token, response.Code, response.Body.String())
		}
	}
}

func TestSubmitterProxyAllowsOnlyUserWorkAndChecksCSRFAndOrigin(t *testing.T) {
	handler := testWebHandler(t)
	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader("token=submitter-test-token"))
	login.Host = "factory.example"
	login.Header.Set("Origin", "https://factory.example")
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loggedIn := httptest.NewRecorder()
	handler.ServeHTTP(loggedIn, login)
	if loggedIn.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loggedIn.Code, loggedIn.Body.String())
	}
	cookie := loggedIn.Result().Cookies()[0]
	var sessionData struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(loggedIn.Body.Bytes(), &sessionData); err != nil || sessionData.CSRF == "" {
		t.Fatalf("login body=%s err=%v", loggedIn.Body.String(), err)
	}

	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/ui/api/v1/schedules", http.StatusNotFound},
		{"/ui/api/v1/phone-alerts", http.StatusNotFound},
		{"/ui/api/v1/browser-push", http.StatusOK},
		{"/ui/api/v1/intake", http.StatusNotFound},
		{"/ui/api/v1/worker-sessions", http.StatusNotFound},
		{"/ui/api/v1/operations", http.StatusNotFound},
		{"/ui/api/v1/jobs/job-id/history", http.StatusNotFound},
		{"/ui/api/v1/jobs/job-id/download", http.StatusNotFound},
		{"/ui/api/v1/jobs/job-id/download/extra", http.StatusNotFound},
		{"/ui/api/v1/threads", http.StatusOK},
		{"/ui/api/v1/threads?limit=50&cursor=unknown", http.StatusBadRequest},
		{"/ui/api/v1/threads?cursor=", http.StatusNotFound},
		{"/ui/api/v1/threads?cursor=one&cursor=two", http.StatusNotFound},
		{"/ui/api/v1/threads?before_sequence=2&snapshot_sequence=2", http.StatusNotFound},
		{"/ui/api/v1/threads?limit=50", http.StatusOK},
		{"/ui/api/v1/threads?scope=project", http.StatusOK},
		{"/ui/api/v1/threads?scope=project&cursor=unknown", http.StatusBadRequest},
		{"/ui/api/v1/threads?scope=all", http.StatusNotFound},
		{"/ui/api/v1/threads?scope=", http.StatusNotFound},
		{"/ui/api/v1/threads?scope=project&scope=project", http.StatusNotFound},
		{"/ui/api/v1/notifications", http.StatusOK},
		{"/ui/api/v1/digest?week_start=2026-12-07&tz=Asia/Tokyo", http.StatusOK},
		{"/ui/api/v1/digest?week_start=2026-12-07&tz=Asia/Tokyo&notebooks=skip", http.StatusOK},
		{"/ui/api/v1/digest?notebooks=other", http.StatusBadRequest},
		{"/ui/api/v1/digest?notebooks=skip&notebooks=skip", http.StatusNotFound},
		{"/ui/api/v1/digest?limit=5", http.StatusNotFound},
		{"/ui/api/v1/digest?tz=UTC&tz=UTC", http.StatusNotFound},
		{"/ui/api/v1/calendar?from=2026-11-30&to=2027-01-11&time_zone=Europe/London", http.StatusOK},
		{"/ui/api/v1/calendar?from=2026-11-30&to=2026-11-30&time_zone=UTC", http.StatusBadRequest},
		{"/ui/api/v1/calendar?from=2026-11-30&to=2027-01-11&time_zone=UTC&limit=5", http.StatusNotFound},
	} {
		request := httptest.NewRequest(http.MethodGet, tc.path, nil)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Errorf("GET %s status=%d body=%s want %d", tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
	signedOut := httptest.NewRecorder()
	handler.ServeHTTP(signedOut, httptest.NewRequest(http.MethodGet, "/ui/api/v1/digest?tz=UTC", nil))
	if signedOut.Code != http.StatusUnauthorized {
		t.Errorf("signed-out digest status=%d body=%s want 401", signedOut.Code, signedOut.Body.String())
	}
	post := func(path, origin, csrf string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"repository":"widget","task":"Public title\nbrowser task"}`))
		request.Host = "factory.example"
		request.Header.Set("Origin", origin)
		request.Header.Set("X-CSRF-Token", csrf)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "submitter-thread")
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	const threads = "/ui/api/v1/threads"
	if response := post(threads, "https://factory.example", ""); response.Code != http.StatusForbidden {
		t.Errorf("missing CSRF status=%d", response.Code)
	}
	if response := post(threads, "https://evil.example", sessionData.CSRF); response.Code != http.StatusForbidden {
		t.Errorf("wrong Origin status=%d", response.Code)
	}
	response := post(threads, "https://factory.example", sessionData.CSRF)
	if response.Code != http.StatusAccepted {
		t.Fatalf("submitter create status=%d body=%s", response.Code, response.Body.String())
	}
	var created struct{ Thread struct{ ID string } }
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.Thread.ID == "" {
		t.Fatalf("decode Thread: %v", err)
	}
	path := threads + "/" + created.Thread.ID + "/jobs"
	if response := post(path, "https://factory.example", ""); response.Code != http.StatusForbidden {
		t.Errorf("append without CSRF status=%d", response.Code)
	}
	if response := post(path, "https://factory.example", sessionData.CSRF); response.Code != http.StatusAccepted || strings.Contains(response.Body.String(), "browser task") || strings.Contains(response.Body.String(), `"specification"`) {
		t.Fatalf("submitter append status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDashboardScheduleCreateUsesSameOriginCSRFAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "dashboard.db"), restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	handler := testWebHandlerWithManager(t, store)

	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {"web-test-token"}}.Encode()))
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

	create := func(key, task string, csrf, origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/ui/api/v1/schedules", strings.NewReader(`{"cron":"*/5 * * * *","repository":"widget","task":"`+task+`"}`))
		request.Host = "factory.example"
		request.Header.Set("Origin", origin)
		request.Header.Set("X-CSRF-Token", csrf)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if rejected := create("schedule-no-csrf", "private scheduled task", "", "https://factory.example"); rejected.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d body=%s", rejected.Code, rejected.Body.String())
	}
	if rejected := create("schedule-wrong-origin", "private scheduled task", sessionData.CSRF, "https://evil.example"); rejected.Code != http.StatusForbidden {
		t.Fatalf("wrong Origin status=%d body=%s", rejected.Code, rejected.Body.String())
	}
	first := create("dashboard-create-retry", "private scheduled task", sessionData.CSRF, "https://factory.example")
	if first.Code != http.StatusCreated || strings.Contains(first.Body.String(), "private scheduled task") || strings.Contains(first.Body.String(), `"task"`) || strings.Contains(first.Body.String(), `"repository"`) || strings.Contains(first.Body.String(), `"owner"`) {
		t.Fatalf("create status=%d body=%s", first.Code, first.Body.String())
	}
	var created struct {
		Schedule struct {
			ID string `json:"id"`
		} `json:"schedule"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil || created.Schedule.ID == "" {
		t.Fatalf("create response=%s err=%v", first.Body.String(), err)
	}
	stored, err := store.GetSchedule(created.Schedule.ID)
	if err != nil || stored.Owner != "admin" || stored.Task != "private scheduled task" {
		t.Fatalf("stored schedule=%+v err=%v", stored, err)
	}
	replay := create("dashboard-create-retry", "private scheduled task", sessionData.CSRF, "https://factory.example")
	if replay.Code != http.StatusOK || !strings.Contains(replay.Body.String(), created.Schedule.ID) || !strings.Contains(replay.Body.String(), `"replayed":true`) || strings.Contains(replay.Body.String(), "private scheduled task") {
		t.Fatalf("replay status=%d body=%s", replay.Code, replay.Body.String())
	}
	get := httptest.NewRequest(http.MethodGet, "/ui/api/v1/schedules/"+created.Schedule.ID, nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK || getResponse.Header().Get("ETag") != `"1"` || !strings.Contains(getResponse.Body.String(), "private scheduled task") {
		t.Fatalf("explicit schedule detail status=%d ETag=%q body=%s", getResponse.Code, getResponse.Header().Get("ETag"), getResponse.Body.String())
	}

	runNow := func(csrf string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/ui/api/v1/schedules/"+created.Schedule.ID+"/run", nil)
		request.Host = "factory.example"
		request.Header.Set("Origin", "https://factory.example")
		if csrf != "" {
			request.Header.Set("X-CSRF-Token", csrf)
		}
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if missing := runNow(""); missing.Code != http.StatusForbidden {
		t.Fatalf("run now without CSRF status=%d body=%s; want 403", missing.Code, missing.Body.String())
	}
	if run := runNow(sessionData.CSRF); run.Code != http.StatusCreated || !strings.Contains(run.Body.String(), `"job_url":"/v1/jobs/`) || strings.Contains(run.Body.String(), "private scheduled task") {
		t.Fatalf("run now through the operator proxy status=%d body=%s", run.Code, run.Body.String())
	}
	mutate := func(method, body, etag string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/ui/api/v1/schedules/"+created.Schedule.ID, strings.NewReader(body))
		request.Host = "factory.example"
		request.Header.Set("Origin", "https://factory.example")
		request.Header.Set("X-CSRF-Token", sessionData.CSRF)
		request.Header.Set("If-Match", etag)
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if missingCSRF := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPatch, "/ui/api/v1/schedules/"+created.Schedule.ID, strings.NewReader(`{"action":"pause"}`))
		request.Host = "factory.example"
		request.Header.Set("Origin", "https://factory.example")
		request.Header.Set("If-Match", `"1"`)
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}(); missingCSRF.Code != http.StatusForbidden {
		t.Fatalf("schedule mutation without CSRF status=%d body=%s", missingCSRF.Code, missingCSRF.Body.String())
	}
	edited := mutate(http.MethodPatch, `{"action":"edit","cron":"0 9 * * 1-5","repository":"widget","task":"updated private task"}`, `"1"`)
	if edited.Code != http.StatusOK || edited.Header().Get("ETag") != `"2"` {
		t.Fatalf("edit status=%d ETag=%q body=%s", edited.Code, edited.Header().Get("ETag"), edited.Body.String())
	}
	stale := mutate(http.MethodPatch, `{"action":"pause"}`, `"1"`)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "revision_conflict") {
		t.Fatalf("stale mutation status=%d body=%s", stale.Code, stale.Body.String())
	}
	paused := mutate(http.MethodPatch, `{"action":"pause"}`, `"2"`)
	if paused.Code != http.StatusOK || !strings.Contains(paused.Body.String(), `"status":"paused"`) || paused.Header().Get("ETag") != `"3"` {
		t.Fatalf("pause status=%d ETag=%q body=%s", paused.Code, paused.Header().Get("ETag"), paused.Body.String())
	}
	resumed := mutate(http.MethodPatch, `{"action":"resume"}`, `"3"`)
	if resumed.Code != http.StatusOK || !strings.Contains(resumed.Body.String(), `"status":"active"`) || resumed.Header().Get("ETag") != `"4"` {
		t.Fatalf("resume status=%d ETag=%q body=%s", resumed.Code, resumed.Header().Get("ETag"), resumed.Body.String())
	}
	removed := mutate(http.MethodDelete, "", `"4"`)
	if removed.Code != http.StatusOK || !strings.Contains(removed.Body.String(), `"status":"removed"`) || removed.Header().Get("ETag") != `"5"` {
		t.Fatalf("remove status=%d ETag=%q body=%s", removed.Code, removed.Header().Get("ETag"), removed.Body.String())
	}
	list := httptest.NewRequest(http.MethodGet, "/ui/api/v1/schedules", nil)
	list.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, list)
	for _, secret := range []string{"updated private task", `"repository"`, `"owner"`} {
		if strings.Contains(listResponse.Body.String(), secret) {
			t.Errorf("redacted schedule list contains %q: %s", secret, listResponse.Body.String())
		}
	}
}

func TestDashboardWorkerSessionListingUsesPairedCursorAndIsReadOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "worker-sessions.db"), restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 4, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	first, _, err := store.RegisterWorkerSession(t.Context(), "dashboard-worker-first", "hidden-boot-one")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := store.RegisterWorkerSession(t.Context(), "dashboard-worker-second", "hidden-boot-two")
	if err != nil {
		t.Fatal(err)
	}
	handler := testWebHandlerWithManager(t, store)
	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {"web-test-token"}}.Encode()))
	login.Host = "factory.example"
	login.Header.Set("Origin", "https://factory.example")
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResponse := httptest.NewRecorder()
	handler.ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loginResponse.Code, loginResponse.Body.String())
	}
	cookie := loginResponse.Result().Cookies()[0]
	list := httptest.NewRequest(http.MethodGet, "/ui/api/v1/worker-sessions?limit=1", nil)
	list.AddCookie(cookie)
	pageResponse := httptest.NewRecorder()
	handler.ServeHTTP(pageResponse, list)
	if pageResponse.Code != http.StatusOK || strings.Contains(pageResponse.Body.String(), "hidden-boot") || strings.Contains(pageResponse.Body.String(), "capability") {
		t.Fatalf("worker session list status=%d body=%s", pageResponse.Code, pageResponse.Body.String())
	}
	var page struct {
		Sessions      []restjobs.WorkerSessionSummary `json:"sessions"`
		HasMore       bool                            `json:"has_more"`
		NextCreatedAt *time.Time                      `json:"next_created_at"`
		NextID        string                          `json:"next_id"`
	}
	if err := json.Unmarshal(pageResponse.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].ID != second.ID || !page.HasMore || page.NextCreatedAt == nil || page.NextID != second.ID {
		t.Fatalf("first session page=%+v", page)
	}
	cursor := url.Values{"limit": {"1"}, "before_created_at": {page.NextCreatedAt.Format(time.RFC3339Nano)}, "before_id": {page.NextID}}
	older := httptest.NewRequest(http.MethodGet, "/ui/api/v1/worker-sessions?"+cursor.Encode(), nil)
	older.AddCookie(cookie)
	olderResponse := httptest.NewRecorder()
	handler.ServeHTTP(olderResponse, older)
	if olderResponse.Code != http.StatusOK || !strings.Contains(olderResponse.Body.String(), first.ID) || strings.Contains(olderResponse.Body.String(), "hidden-boot") {
		t.Fatalf("cursor page status=%d body=%s", olderResponse.Code, olderResponse.Body.String())
	}
	post := httptest.NewRequest(http.MethodPost, "/ui/api/v1/worker-sessions", nil)
	post.AddCookie(cookie)
	postResponse := httptest.NewRecorder()
	handler.ServeHTTP(postResponse, post)
	if postResponse.Code != http.StatusNotFound {
		t.Fatalf("worker session mutation route status=%d body=%s", postResponse.Code, postResponse.Body.String())
	}
	all, err := store.ListWorkerSessions(t.Context(), nil, "", 10)
	if err != nil || len(all.Sessions) != 2 {
		t.Fatalf("read-only dashboard request changed session rows=%d err=%v", len(all.Sessions), err)
	}
}

func TestDashboardAssetsAreEmbeddedAndHardened(t *testing.T) {
	needDashboard(t)
	handler := testWebHandler(t)
	types := map[string]string{
		"/ui/sw.js":                        "text/javascript; charset=utf-8",
		"/ui/assets/manifest.webmanifest":  "application/manifest+json",
		"/ui/assets/favicon.svg":           "image/svg+xml",
		"/ui/assets/favicon.png":           "image/png",
		"/ui/assets/icon-192.png":          "image/png",
		"/ui/assets/icon-512.png":          "image/png",
		"/ui/assets/icon-maskable-192.png": "image/png",
		"/ui/assets/icon-maskable-512.png": "image/png",
		"/ui/assets/offline.html":          "text/html; charset=utf-8",
		"/ui/assets/offline.css":           "text/css; charset=utf-8",
		"/ui/assets/InterVariable.woff2":   "font/woff2",
		"/ui/assets/Inter-LICENSE.txt":     "text/plain; charset=utf-8",
		"/ui/assets/offline.js":            "text/javascript; charset=utf-8",
	}
	for _, path := range []string{"/ui/", "/ui/assets/dashboard.css", "/ui/assets/dashboard.js", "/ui/assets/InterVariable.woff2", "/ui/assets/Inter-LICENSE.txt", "/ui/sw.js", "/ui/assets/manifest.webmanifest", "/ui/assets/favicon.svg", "/ui/assets/favicon.png", "/ui/assets/icon-192.png", "/ui/assets/icon-512.png", "/ui/assets/icon-maskable-192.png", "/ui/assets/icon-maskable-512.png", "/ui/assets/offline.html", "/ui/assets/offline.css", "/ui/assets/offline.js"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK || recorder.Body.Len() == 0 {
			t.Errorf("GET %s status=%d body=%q", path, recorder.Code, recorder.Body.String())
		}
		if path == "/ui/" && !strings.Contains(recorder.Body.String(), `<meta name="factory-ui" content="dashboard"`) {
			t.Error("dashboard is missing the launcher marker")
		}
		if (path == "/ui/" || path == "/ui/assets/offline.html") && (strings.Contains(recorder.Body.String(), "<script>") || strings.Contains(recorder.Body.String(), "<style") || strings.Contains(recorder.Body.String(), "style=")) {
			t.Errorf("%s contains inline script or style content", path)
		}
		if path == "/ui/assets/dashboard.js" && (strings.Contains(recorder.Body.String(), "sourceMappingURL") || strings.Contains(recorder.Body.String(), "react-refresh") || strings.Contains(recorder.Body.String(), "vite/client")) {
			t.Error("dashboard JavaScript contains development or source-map output")
		}
		if path == "/ui/assets/dashboard.js" && recorder.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Errorf("dashboard JavaScript content type=%q", recorder.Header().Get("Content-Type"))
		}
		if path == "/ui/assets/dashboard.css" && recorder.Header().Get("Content-Type") != "text/css; charset=utf-8" {
			t.Errorf("dashboard CSS content type=%q", recorder.Header().Get("Content-Type"))
		}
		if want, ok := types[path]; ok && recorder.Header().Get("Content-Type") != want {
			t.Errorf("GET %s content type=%q, want %q", path, recorder.Header().Get("Content-Type"), want)
		}
		for _, header := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Cache-Control"} {
			if recorder.Header().Get(header) == "" {
				t.Errorf("GET %s omitted %s", path, header)
			}
		}
		if recorder.Header().Get("Content-Security-Policy") != "default-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'" {
			t.Errorf("GET %s content security policy=%q", path, recorder.Header().Get("Content-Security-Policy"))
		}
	}
}

// The app is installed from /ui/, the manifest's scope, so the server's bare
// address sends the browser there instead of serving a page outside that scope.
func TestServerAddressOpensTheAppInsideItsInstallScope(t *testing.T) {
	needDashboard(t)
	handler := testWebHandler(t)
	for _, path := range []string{"/", "/ui"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusFound || recorder.Header().Get("Location") != "/ui/" {
			t.Errorf("GET %s status=%d location=%q, want 302 to /ui/", path, recorder.Code, recorder.Header().Get("Location"))
		}
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s redirect may be cached: Cache-Control=%q", path, recorder.Header().Get("Cache-Control"))
		}
		post := httptest.NewRecorder()
		handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, path, nil))
		if post.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s status=%d, want 405", path, post.Code)
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ui/", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `<link rel="manifest" href="/ui/assets/manifest.webmanifest" />`) {
		t.Fatalf("GET /ui/ status=%d did not serve the app page with its manifest: %s", recorder.Code, recorder.Body.String())
	}
}

// The manifest's id keeps the installed app's identity fixed at /ui/, inside its
// scope, so a later start_url change does not make browsers see a different app.
func TestManifestNamesTheInstalledAppInsideItsScope(t *testing.T) {
	needDashboard(t)
	recorder := httptest.NewRecorder()
	testWebHandler(t).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ui/assets/manifest.webmanifest", nil))
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest status=%d content type=%q", recorder.Code, recorder.Header().Get("Content-Type"))
	}
	var manifest struct {
		ID       string `json:"id"`
		StartURL string `json:"start_url"`
		Scope    string `json:"scope"`
		Display  string `json:"display"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	if manifest.ID != "/ui/" || !strings.HasPrefix(manifest.ID, manifest.Scope) || !strings.HasPrefix(manifest.StartURL, manifest.Scope) {
		t.Fatalf("manifest id=%q start_url=%q scope=%q, want id /ui/ with id and start_url inside the scope", manifest.ID, manifest.StartURL, manifest.Scope)
	}
	if manifest.Display != "standalone" {
		t.Fatalf("manifest display=%q, want standalone so the installed app opens in its own window", manifest.Display)
	}
}

// Android and other launchers crop an installed app's icon to their own shape, so
// the manifest offers maskable icons whose glyph stays inside the safe zone: the
// central circle with a radius of 40% of the icon's width.
func TestManifestOffersMaskableIconsWithTheGlyphInsideTheSafeZone(t *testing.T) {
	needDashboard(t)
	handler := testWebHandler(t)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ui/assets/manifest.webmanifest", nil))
	var manifest struct {
		Icons []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Type    string `json:"type"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	found := map[string]string{}
	for _, icon := range manifest.Icons {
		found[icon.Purpose+" "+icon.Sizes] = icon.Src
		if icon.Type != "image/png" {
			t.Errorf("icon %s type=%q, want image/png", icon.Src, icon.Type)
		}
	}
	for key, src := range map[string]string{" 192x192": "/ui/assets/icon-192.png", " 512x512": "/ui/assets/icon-512.png", "maskable 192x192": "/ui/assets/icon-maskable-192.png", "maskable 512x512": "/ui/assets/icon-maskable-512.png"} {
		if found[key] != src {
			t.Errorf("manifest icon %q src=%q, want %q", key, found[key], src)
		}
	}
	if t.Failed() {
		return
	}
	for _, size := range []int{192, 512} {
		src := found[fmt.Sprintf("maskable %dx%d", size, size)]
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, src, nil))
		picture, err := png.Decode(response.Body)
		if response.Code != http.StatusOK || err != nil {
			t.Fatalf("GET %s status=%d decode error=%v", src, response.Code, err)
		}
		if bounds := picture.Bounds(); bounds.Dx() != size || bounds.Dy() != size {
			t.Fatalf("%s is %dx%d, want %dx%d", src, bounds.Dx(), bounds.Dy(), size, size)
		}
		background := picture.At(0, 0)
		centre, safe := float64(size)/2, 0.4*float64(size)
		glyph := 0
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if picture.At(x, y) == background {
					continue
				}
				glyph++
				// The pixel's farthest corner must be inside the safe circle.
				dx, dy := math.Max(math.Abs(float64(x)-centre), math.Abs(float64(x+1)-centre)), math.Max(math.Abs(float64(y)-centre), math.Abs(float64(y+1)-centre))
				if math.Hypot(dx, dy) > safe {
					t.Fatalf("%s draws its glyph at (%d,%d), outside the safe zone", src, x, y)
				}
			}
		}
		if glyph == 0 {
			t.Fatalf("%s has no glyph", src)
		}
	}
}

func TestOperatorSessionUsesHttpOnlyCookieAndCSRFProtectedProxy(t *testing.T) {
	handler := testWebHandler(t)
	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {"web-test-token"}}.Encode()))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	login.Header.Set("Origin", "https://factory.example")
	login.Host = "factory.example"
	loginRecorder := httptest.NewRecorder()
	handler.ServeHTTP(loginRecorder, login)
	if loginRecorder.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loginRecorder.Code, loginRecorder.Body.String())
	}
	cookie := loginRecorder.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || strings.Contains(cookie.Value, "web-test-token") {
		t.Fatalf("unsafe session cookie: %+v", cookie)
	}
	var sessionData struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(loginRecorder.Body.Bytes(), &sessionData); err != nil || sessionData.CSRF == "" {
		t.Fatalf("login CSRF response=%s err=%v", loginRecorder.Body.String(), err)
	}

	request := httptest.NewRequest(http.MethodPost, "/ui/api/v1/jobs", strings.NewReader(`{"repository":"widget","task":"safe test task"}`))
	request.Host = "factory.example"
	request.Header.Set("Origin", "https://factory.example")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "web-ui-test-key")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads", strings.NewReader(`{"repository":"widget","task":"Public title\nsafe thread task"}`))
	request.Host = "factory.example"
	request.Header.Set("Origin", "https://factory.example")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "web-thread-create")
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("Thread create missing CSRF status=%d body=%s", response.Code, response.Body.String())
	}
	request = httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads", strings.NewReader(`{"repository":"widget","task":"Public title\nsafe thread task"}`))
	request.Host = "factory.example"
	request.Header.Set("Origin", "https://evil.example")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "web-thread-wrong-origin")
	request.Header.Set("X-CSRF-Token", sessionData.CSRF)
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("Thread create wrong Origin status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads", strings.NewReader(`{"repository":"widget","task":"Public title\nsafe thread task"}`))
	request.Host = "factory.example"
	request.Header.Set("Origin", "https://factory.example")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "web-thread-create")
	request.Header.Set("X-CSRF-Token", sessionData.CSRF)
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || strings.Contains(response.Body.String(), "safe thread task") || strings.Contains(response.Body.String(), `"specification"`) {
		t.Fatalf("Thread create status=%d body=%s", response.Code, response.Body.String())
	}
	var created struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.Thread.ID == "" || created.Job.ID == "" {
		t.Fatalf("Thread response=%s err=%v", response.Body.String(), err)
	}
	inspect := httptest.NewRequest(http.MethodGet, "/ui/api/v1/threads/"+created.Thread.ID, nil)
	inspect.AddCookie(cookie)
	inspectResponse := httptest.NewRecorder()
	handler.ServeHTTP(inspectResponse, inspect)
	if inspectResponse.Code != http.StatusOK || !strings.Contains(inspectResponse.Body.String(), created.Job.ID) || !strings.Contains(inspectResponse.Body.String(), "safe thread task") || strings.Contains(inspectResponse.Body.String(), `"provider"`) {
		t.Fatalf("Thread inspect status=%d body=%s", inspectResponse.Code, inspectResponse.Body.String())
	}
	appendRequest := httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads/"+created.Thread.ID+"/jobs", strings.NewReader(`{"repository":"widget","task":"private follow-up task"}`))
	appendRequest.Host = "factory.example"
	appendRequest.Header.Set("Origin", "https://factory.example")
	appendRequest.Header.Set("Content-Type", "application/json")
	appendRequest.Header.Set("Idempotency-Key", "web-thread-append")
	appendRequest.Header.Set("X-CSRF-Token", sessionData.CSRF)
	appendRequest.AddCookie(cookie)
	appendResponse := httptest.NewRecorder()
	handler.ServeHTTP(appendResponse, appendRequest)
	if appendResponse.Code != http.StatusAccepted || strings.Contains(appendResponse.Body.String(), "private follow-up task") || strings.Contains(appendResponse.Body.String(), `"request"`) || strings.Contains(appendResponse.Body.String(), `"provider"`) {
		t.Fatalf("Thread append status=%d body=%s", appendResponse.Code, appendResponse.Body.String())
	}
	var appended struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
		Replayed bool `json:"replayed"`
	}
	if err := json.Unmarshal(appendResponse.Body.Bytes(), &appended); err != nil || appended.Thread.ID != created.Thread.ID || appended.Job.ID == "" || appended.Replayed {
		t.Fatalf("Thread append response=%s err=%v", appendResponse.Body.String(), err)
	}
	appendRetry := httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads/"+created.Thread.ID+"/jobs", strings.NewReader(`{"repository":"widget","task":"private follow-up task"}`))
	appendRetry.Host = "factory.example"
	appendRetry.Header = appendRequest.Header.Clone()
	appendRetry.AddCookie(cookie)
	appendRetryResponse := httptest.NewRecorder()
	handler.ServeHTTP(appendRetryResponse, appendRetry)
	if appendRetryResponse.Code != http.StatusAccepted || !strings.Contains(appendRetryResponse.Body.String(), appended.Job.ID) || !strings.Contains(appendRetryResponse.Body.String(), `"replayed":true`) {
		t.Fatalf("Thread append retry status=%d body=%s", appendRetryResponse.Code, appendRetryResponse.Body.String())
	}
	completeRequest := httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads/"+created.Thread.ID+"/complete", nil)
	completeRequest.Host = "factory.example"
	completeRequest.Header.Set("Origin", "https://factory.example")
	completeRequest.Header.Set("X-CSRF-Token", sessionData.CSRF)
	completeRequest.AddCookie(cookie)
	completeResponse := httptest.NewRecorder()
	handler.ServeHTTP(completeResponse, completeRequest)
	if completeResponse.Code != http.StatusOK || strings.Contains(completeResponse.Body.String(), `"completed_by"`) || strings.Contains(completeResponse.Body.String(), `"provider"`) || !strings.Contains(completeResponse.Body.String(), `"completed_at"`) {
		t.Fatalf("Thread completion status=%d body=%s", completeResponse.Code, completeResponse.Body.String())
	}
	closedAppend := httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads/"+created.Thread.ID+"/jobs", strings.NewReader(`{"repository":"widget","task":"after close"}`))
	closedAppend.Host = appendRequest.Host
	closedAppend.Header = appendRequest.Header.Clone()
	closedAppend.Header.Set("Idempotency-Key", "web-thread-closed-append")
	closedAppend.AddCookie(cookie)
	closedResponse := httptest.NewRecorder()
	handler.ServeHTTP(closedResponse, closedAppend)
	if closedResponse.Code != http.StatusConflict || !strings.Contains(closedResponse.Body.String(), "thread_closed") {
		t.Fatalf("closed Thread append status=%d body=%s", closedResponse.Code, closedResponse.Body.String())
	}
	retry := httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads", strings.NewReader(`{"repository":"widget","task":"Public title\nsafe thread task"}`))
	retry.Host = "factory.example"
	retry.Header.Set("Origin", "https://factory.example")
	retry.Header.Set("Content-Type", "application/json")
	retry.Header.Set("Idempotency-Key", "web-thread-create")
	retry.Header.Set("X-CSRF-Token", sessionData.CSRF)
	retry.AddCookie(cookie)
	retryResponse := httptest.NewRecorder()
	handler.ServeHTTP(retryResponse, retry)
	if retryResponse.Code != http.StatusAccepted || !strings.Contains(retryResponse.Body.String(), created.Thread.ID) || !strings.Contains(retryResponse.Body.String(), `"replayed":true`) {
		t.Fatalf("Thread idempotent retry status=%d body=%s", retryResponse.Code, retryResponse.Body.String())
	}
	invalid := httptest.NewRequest(http.MethodPost, "/ui/api/v1/threads", strings.NewReader(`{"repository":"not-allowed","task":"sentinel error task"}`))
	invalid.Host = "factory.example"
	invalid.Header.Set("Origin", "https://factory.example")
	invalid.Header.Set("Content-Type", "application/json")
	invalid.Header.Set("Idempotency-Key", "web-thread-invalid")
	invalid.Header.Set("X-CSRF-Token", sessionData.CSRF)
	invalid.AddCookie(cookie)
	invalidResponse := httptest.NewRecorder()
	handler.ServeHTTP(invalidResponse, invalid)
	if invalidResponse.Code != http.StatusBadRequest || strings.Contains(invalidResponse.Body.String(), "sentinel error task") {
		t.Fatalf("Thread sanitized error status=%d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "/ui/api/v1/jobs", strings.NewReader(`{"repository":"widget","task":"safe test task"}`))
	request.Host = "factory.example"
	request.Header.Set("Origin", "https://factory.example")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "web-ui-test-key")
	request.Header.Set("X-CSRF-Token", sessionData.CSRF)
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || strings.Contains(response.Body.String(), "web-test-token") {
		t.Fatalf("CSRF-authenticated admission status=%d body=%s", response.Code, response.Body.String())
	}

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/ui/api/v1/operations", http.StatusOK},
		{http.MethodGet, "/ui/api/v1/phone-alerts", http.StatusOK},
		{http.MethodGet, "/ui/api/v1/browser-push", http.StatusOK},
		{http.MethodPut, "/ui/api/v1/browser-push", http.StatusNotFound},
		{http.MethodDelete, "/ui/api/v1/phone-alerts", http.StatusNotFound},
		{http.MethodPost, "/ui/api/v1/intake", http.StatusNotFound},
		{http.MethodPut, "/ui/api/v1/intake/factory/extra", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/phone-alerts/extra", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/github", http.StatusOK},
		{http.MethodPost, "/ui/api/v1/github", http.StatusNotFound},
		{http.MethodDelete, "/ui/api/v1/github", http.StatusServiceUnavailable},
		{http.MethodGet, "/ui/api/v1/github/token", http.StatusNotFound},
		{http.MethodPost, "/ui/api/v1/github/token", http.StatusServiceUnavailable},
		{http.MethodPost, "/ui/api/v1/github/projects", http.StatusServiceUnavailable},
		{http.MethodGet, "/ui/api/v1/github/projects/example", http.StatusNotFound},
		{http.MethodDelete, "/ui/api/v1/github/projects/example", http.StatusServiceUnavailable},
		{http.MethodDelete, "/ui/api/v1/github/projects/example/extra", http.StatusNotFound},
		{http.MethodHead, "/ui/api/v1/operations", http.StatusNotFound},
		{http.MethodPost, "/ui/api/v1/operations", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/operations?limit=1", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/operations?", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/%6fperations", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/operations/extra", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/worker-sessions", http.StatusServiceUnavailable}, {http.MethodGet, "/ui/api/v1/worker-sessions?limit=1", http.StatusServiceUnavailable}, {http.MethodPost, "/ui/api/v1/worker-sessions", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/worker-sessions?before_id=partial", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/worker-sessions?limit=1&before_id=id", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/worker-sessions?limit=1&before_created_at=2026-01-01T00%3A00%3A00Z", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/worker-sessions?limit=1&include=private", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/worker-sessions?limit=1&limit=1", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/schedules", http.StatusServiceUnavailable}, {http.MethodGet, "/ui/api/v1/schedules/example/runs?limit=5", http.StatusServiceUnavailable}, {http.MethodPost, "/ui/api/v1/schedules", http.StatusServiceUnavailable}, {http.MethodGet, "/ui/api/v1/schedules/example", http.StatusServiceUnavailable}, {http.MethodPatch, "/ui/api/v1/schedules/example", http.StatusServiceUnavailable}, {http.MethodDelete, "/ui/api/v1/schedules/example", http.StatusServiceUnavailable}, {http.MethodGet, "/ui/api/v1/schedules/example/history", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/threads?limit=50", http.StatusOK}, {http.MethodGet, "/ui/api/v1/threads/id/jobs", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/threads/id/complete", http.StatusNotFound}, {http.MethodPost, "/ui/api/v1/threads/id/extra", http.StatusNotFound}, {http.MethodPost, "/ui/api/v1/threads?limit=50", http.StatusBadRequest}, {http.MethodPost, "/ui/api/v1/threads/id/complete?key=x", http.StatusBadRequest}, {http.MethodPost, "/ui/api/v1/threads?foo=bar", http.StatusBadRequest}, {http.MethodGet, "/ui/api/v1/threads?cursor=secret", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/threads?limit=50&include=private", http.StatusNotFound}, {http.MethodGet, "/ui/api/v1/threads/id?foo=bar", http.StatusNotFound}} {
		proxyRequest := httptest.NewRequest(tc.method, tc.path, nil)
		proxyRequest.Host = "factory.example"
		proxyRequest.Header.Set("Origin", "https://factory.example")
		proxyRequest.Header.Set("X-CSRF-Token", sessionData.CSRF)
		proxyRequest.AddCookie(cookie)
		proxyResponse := httptest.NewRecorder()
		handler.ServeHTTP(proxyResponse, proxyRequest)
		if proxyResponse.Code != tc.want {
			t.Errorf("proxy %s %s status=%d body=%s; want %d", tc.method, tc.path, proxyResponse.Code, proxyResponse.Body.String(), tc.want)
		}
		if strings.HasPrefix(tc.path, "/ui/api/v1/operations?") && proxyResponse.Body.String() != "404 page not found\n" {
			t.Errorf("proxy %s should be rejected before reaching the API bridge, body=%q", tc.path, proxyResponse.Body.String())
		}
	}
}

func TestDashboardRejectsLoginWithoutOriginAndDisallowsQuerySecrets(t *testing.T) {
	handler := testWebHandler(t)
	request := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader("token=web-test-token"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("login without HTTPS origin status=%d", response.Code)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/ui/session?token=web-test-token", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("UI query string status=%d", response.Code)
	}
}

func TestDashboardRequiresConfiguredNamedOperatorAndScopesProxy(t *testing.T) {
	handler := testWebHandler(t)
	for _, token := range []string{"wrong", "legacy-web-test-token"} {
		login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader("token="+url.QueryEscape(token)))
		login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		login.Header.Set("Origin", "https://factory.example")
		login.Host = "factory.example"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, login)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("non-configured-operator login token rejected with status=%d", response.Code)
		}
	}
	for _, path := range []string{"/ui/api/v1/operations", "/ui/api/v1/jobs/one/reconcile", "/ui/api/v1/jobs/one/events/anything", "/ui/api/v1/jobs/one?cursor=secret", "/ui/api/v1/schedules/one/history", "/ui/api/v1/schedules/one/runs/extra"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: cookieName, Value: "forged"})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized && recorder.Code != http.StatusNotFound {
			t.Errorf("untrusted proxy path %s status=%d", path, recorder.Code)
		}
	}
	for _, tc := range []struct {
		method string
		path   string
		query  string
	}{{http.MethodPatch, "/ui/api/v1/schedules/one", ""}, {http.MethodDelete, "/ui/api/v1/schedules/one", ""}, {http.MethodGet, "/ui/api/v1/schedules/one/history", ""}, {http.MethodGet, "/ui/api/v1/schedules/one/runs", "before_sequence=2"}} {
		path := tc.path
		if tc.query != "" {
			path += "?" + tc.query
		}
		request := httptest.NewRequest(tc.method, path, nil)
		request.AddCookie(&http.Cookie{Name: cookieName, Value: "forged"})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized && recorder.Code != http.StatusNotFound {
			t.Errorf("restricted proxy route %s %s status=%d", tc.method, tc.path, recorder.Code)
		}
	}
}

func TestDashboardSessionProvider(t *testing.T) {
	for _, backend := range []string{"github", "gitlab", ""} {
		manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 4, MaxEventsPerJob: 8})
		if err != nil {
			t.Fatal(err)
		}
		handler := testWebHandlerWithProvider(t, manager, backend)
		cookie, _ := templateProxySession(t, handler)
		request := httptest.NewRequest(http.MethodGet, "/ui/session", nil)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var session map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &session); err != nil || session["provider"] != backend {
			t.Fatalf("session provider = %v, want %q (err=%v)", session["provider"], backend, err)
		}
	}
}

func TestDashboardSessionListsPrincipalAndRepositoriesOnlyAfterLogin(t *testing.T) {
	handler := testWebHandler(t)
	anonymous := httptest.NewRecorder()
	handler.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/ui/session", nil))
	if strings.Contains(anonymous.Body.String(), "principal_id") || strings.Contains(anonymous.Body.String(), "repositories") || strings.Contains(anonymous.Body.String(), "widget") {
		t.Fatalf("signed-out session lists principal or repositories: %s", anonymous.Body.String())
	}
	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {"web-test-token"}}.Encode()))
	login.Host = "factory.example"
	login.Header.Set("Origin", "https://factory.example")
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResponse := httptest.NewRecorder()
	handler.ServeHTTP(loginResponse, login)
	var loggedIn struct {
		PrincipalID  string   `json:"principal_id"`
		Repositories []string `json:"repositories"`
	}
	if err := json.Unmarshal(loginResponse.Body.Bytes(), &loggedIn); err != nil || loggedIn.PrincipalID != "admin" || len(loggedIn.Repositories) != 1 || loggedIn.Repositories[0] != "widget" {
		t.Fatalf("login response=%s err=%v", loginResponse.Body.String(), err)
	}
	session := httptest.NewRequest(http.MethodGet, "/ui/session", nil)
	session.AddCookie(loginResponse.Result().Cookies()[0])
	current := httptest.NewRecorder()
	handler.ServeHTTP(current, session)
	loggedIn.PrincipalID = ""
	loggedIn.Repositories = nil
	if err := json.Unmarshal(current.Body.Bytes(), &loggedIn); err != nil || loggedIn.PrincipalID != "admin" || len(loggedIn.Repositories) != 1 || loggedIn.Repositories[0] != "widget" {
		t.Fatalf("session response=%s err=%v", current.Body.String(), err)
	}
}

// Mirrors the browser e2e fixture: the dashboard operator runs a schedule that
// already exists, owned by that operator, with no prior API calls on it.
func TestDashboardOperatorRunsSeededScheduleThroughProxy(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "seeded-run.db"), restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	schedule, _, err := store.CreateSchedule("admin", "seeded-run-now", restjobs.ScheduleInput{Cron: "0 0 1 1 *", Repository: "widget", Task: "seeded task"})
	if err != nil {
		t.Fatal(err)
	}
	handler := testWebHandlerWithManager(t, store)

	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {"web-test-token"}}.Encode()))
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

	run := httptest.NewRequest(http.MethodPost, "/ui/api/v1/schedules/"+schedule.ID+"/run", nil)
	run.Host = "factory.example"
	run.Header.Set("Origin", "https://factory.example")
	run.Header.Set("X-CSRF-Token", sessionData.CSRF)
	run.AddCookie(cookie)
	runResponse := httptest.NewRecorder()
	handler.ServeHTTP(runResponse, run)
	if runResponse.Code != http.StatusCreated {
		t.Fatalf("run now status=%d body=%s; want 201", runResponse.Code, runResponse.Body.String())
	}

	list := httptest.NewRequest(http.MethodGet, "/ui/api/v1/schedules/"+schedule.ID+"/runs?limit=5", nil)
	list.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, list)
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), `"job_url":"/v1/jobs/`) {
		t.Fatalf("runs after run now status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}
}
