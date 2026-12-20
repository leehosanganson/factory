package restweb

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The owner label is proxied only as a PUT on a Thread's owner and a GET of the
// people list, for both dashboard roles; every other method and path stays closed.
func TestOwnerAndPeopleProxyAllowlist(t *testing.T) {
	allowed := []struct {
		path, method string
	}{
		{"/ui/api/v1/threads/thr_1/owner", http.MethodPut},
		{"/ui/api/v1/people", http.MethodGet},
	}
	for _, tc := range allowed {
		if !dashboardProxyAllowed(tc.path, tc.method) {
			t.Errorf("operator %s %s is not proxied", tc.method, tc.path)
		}
		if !submitterProxyAllowed(tc.path, tc.method) {
			t.Errorf("submitter %s %s is not proxied", tc.method, tc.path)
		}
	}
	denied := []struct {
		path, method string
	}{
		{"/ui/api/v1/threads/thr_1/owner", http.MethodGet},
		{"/ui/api/v1/threads/thr_1/owner", http.MethodPost},
		{"/ui/api/v1/threads/thr_1/owner/extra", http.MethodPut},
		{"/ui/api/v1/people", http.MethodPost},
		{"/ui/api/v1/people/extra", http.MethodGet},
	}
	for _, tc := range denied {
		if dashboardProxyAllowed(tc.path, tc.method) {
			t.Errorf("operator %s %s is proxied, want 404", tc.method, tc.path)
		}
		if submitterProxyAllowed(tc.path, tc.method) {
			t.Errorf("submitter %s %s is proxied, want 404", tc.method, tc.path)
		}
	}
}

// The owner PUT is a dashboard write, so it needs the session's CSRF token and the same origin.
func TestOwnerProxyWriteNeedsCSRFAndOrigin(t *testing.T) {
	testProxyWrite(t, http.MethodPut, "owner", `{"owner":"bob"}`)
}
func TestCommentProxyNeedsCSRFAndOrigin(t *testing.T) {
	testProxyWrite(t, http.MethodPost, "comments", `{"body":"hello"}`)
}
func testProxyWrite(t *testing.T, method, resource, body string) {
	t.Helper()
	handler := testWebHandler(t)
	cookie, csrf := templateProxySession(t, handler)
	send := func(token, origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/ui/api/v1/threads/thr_1/"+resource, strings.NewReader(body))
		request.Host = "factory.example"
		request.AddCookie(cookie)
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		if token != "" {
			request.Header.Set("X-CSRF-Token", token)
		}
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if response := send("", "https://factory.example"); response.Code != http.StatusForbidden {
		t.Errorf("proxy write without CSRF status=%d, want 403", response.Code)
	}
	if response := send(csrf, "https://evil.example"); response.Code != http.StatusForbidden {
		t.Errorf("proxy write from another origin status=%d, want 403", response.Code)
	}
}
