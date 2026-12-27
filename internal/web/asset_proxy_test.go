package restweb

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAssetListThroughTheDashboard(t *testing.T) {
	handler := testWebHandler(t)
	cookie, _ := templateProxySession(t, handler)
	for query, status := range map[string]int{
		"?ids=A-1": http.StatusOK, "?ids=nothing": http.StatusBadRequest, "?project=nothing-has-this-name": http.StatusNotFound,
		"?project=a&ids=A-1": http.StatusNotFound, "?ids=A-1&ids=A-2": http.StatusNotFound, "?folder=a": http.StatusNotFound,
	} {
		request := httptest.NewRequest(http.MethodGet, "/ui/api/v1/assets"+query, nil)
		request.Host = "factory.example"
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Errorf("GET assets%s status=%d body=%s, want %d", query, response.Code, response.Body, status)
		}
	}
}
