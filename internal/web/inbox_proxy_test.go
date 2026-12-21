package restweb

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Operators have the Inbox in the sidebar too, so their session must be able to read its list.
func TestOperatorReadsInbox(t *testing.T) {
	handler := testWebHandler(t)
	cookie, _ := templateProxySession(t, handler)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/ui/api/v1/notifications", http.StatusOK},
		{http.MethodGet, "/ui/api/v1/notifications?limit=50", http.StatusOK},
		{http.MethodPost, "/ui/api/v1/notifications", http.StatusNotFound},
		{http.MethodGet, "/ui/api/v1/notifications/extra", http.StatusNotFound},
	} {
		request := httptest.NewRequest(tc.method, tc.path, nil)
		request.Host = "factory.example"
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Errorf("operator %s %s status=%d body=%s want %d", tc.method, tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
}
