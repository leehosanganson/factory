package restweb

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Assigning a Thread's agent is proxied only as a PUT on the Thread's agent, for both dashboard roles.
func TestThreadAgentProxyAllowlist(t *testing.T) {
	if !dashboardProxyAllowed("/ui/api/v1/threads/thr_1/agent", http.MethodPut) {
		t.Error("operator PUT agent is not proxied")
	}
	if !submitterProxyAllowed("/ui/api/v1/threads/thr_1/agent", http.MethodPut) {
		t.Error("submitter PUT agent is not proxied")
	}
	denied := []struct {
		path, method string
	}{
		{"/ui/api/v1/threads/thr_1/agent", http.MethodGet},
		{"/ui/api/v1/threads/thr_1/agent", http.MethodPost},
		{"/ui/api/v1/threads/thr_1/agent", http.MethodDelete},
		{"/ui/api/v1/threads/thr_1/agent/extra", http.MethodPut},
		{"/ui/api/v1/threads//agent", http.MethodPut},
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

// The agent PUT can start a Job, so it needs the session's CSRF token and the same origin.
func TestThreadAgentProxyWriteNeedsCSRFAndOrigin(t *testing.T) {
	handler := testWebHandler(t)
	cookie, csrf := templateProxySession(t, handler)
	send := func(token, origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, "/ui/api/v1/threads/thr_1/agent", strings.NewReader(`{"agent":"codex"}`))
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
		t.Errorf("agent PUT without CSRF status=%d, want 403", response.Code)
	}
	if response := send(csrf, "https://evil.example"); response.Code != http.StatusForbidden {
		t.Errorf("agent PUT from another origin status=%d, want 403", response.Code)
	}
}
