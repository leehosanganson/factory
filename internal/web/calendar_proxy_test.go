package restweb

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCalendarThroughTheDashboard(t *testing.T) {
	handler := testWebHandler(t)
	cookie, csrf := templateProxySession(t, handler)
	send := func(method, target, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Host = "factory.example"
		request.AddCookie(cookie)
		if method != http.MethodGet {
			request.Header.Set("Origin", "https://factory.example")
			request.Header.Set("X-CSRF-Token", csrf)
			request.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	const event = `{"title":"Holiday","all_day":true,"start":"2026-12-25","end":"2026-12-25","repeat":%q}`
	made := func(repeat string) string {
		t.Helper()
		response := send(http.MethodPost, "/ui/api/v1/events", fmt.Sprintf(event, repeat))
		var saved struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create status=%d body=%s", response.Code, response.Body)
		}
		return "/ui/api/v1/events/" + saved.ID
	}
	weekly, once := made("week"), made("")
	const month = "/ui/api/v1/calendar?from=2026-12-01&to=2027-01-01&time_zone=Europe%2FLondon"
	for _, step := range []struct {
		method, target string
		status         int
	}{
		{http.MethodGet, month, http.StatusOK},
		{http.MethodGet, month + "&project=a", http.StatusNotFound},
		{http.MethodGet, once + "?revision=1", http.StatusNotFound},
		{http.MethodPut, once + "?revision=1", http.StatusBadRequest},
		{http.MethodDelete, once + "?force=true", http.StatusNotFound},
		{http.MethodDelete, once + "?revision=1&revision=2", http.StatusNotFound},
		{http.MethodDelete, once + "?revision=2", http.StatusConflict},
		{http.MethodDelete, once + "?revision=1", http.StatusNoContent},
		{http.MethodGet, once, http.StatusNotFound},
		{http.MethodDelete, weekly + "/occurrences/2027-01-01?revision=1", http.StatusNoContent},
		{http.MethodDelete, weekly + "?revision=2", http.StatusNoContent},
		{http.MethodDelete, "/ui/api/v1/templates/tpl_1?revision=1", http.StatusBadRequest},
	} {
		if response := send(step.method, step.target, ""); response.Code != step.status {
			t.Errorf("%s %s status=%d body=%s, want %d", step.method, step.target, response.Code, response.Body, step.status)
		}
	}
}
