package restweb

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGoalProxyAllowlistIsExact(t *testing.T) {
	allowed := []struct{ path, method string }{
		{"/ui/api/v1/goals", http.MethodGet},
		{"/ui/api/v1/goals", http.MethodPost},
		{"/ui/api/v1/goals/goal_1", http.MethodGet},
		{"/ui/api/v1/goals/goal_1", http.MethodPut},
		{"/ui/api/v1/goals/goal_1", http.MethodDelete},
		{"/ui/api/v1/threads/thr_1/goal", http.MethodPut},
	}
	for _, route := range allowed {
		if !dashboardProxyAllowed(route.path, route.method) && !submitterProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is not proxied, want allowed", route.method, route.path)
		}
	}
	denied := []struct{ path, method string }{
		{"/ui/api/v1/goals", http.MethodPut},
		{"/ui/api/v1/goals", http.MethodDelete},
		{"/ui/api/v1/goals/", http.MethodGet},
		{"/ui/api/v1/goals/goal_1/extra", http.MethodGet},
		{"/ui/api/v1/goals/goal_1", http.MethodPatch},
		{"/ui/api/v1/goals/goal_1", http.MethodPost},
		{"/ui/api/v1/threads/thr_1/goal", http.MethodGet},
		{"/ui/api/v1/threads/thr_1/goal", http.MethodPost},
		{"/ui/api/v1/threads/thr_1/goal/extra", http.MethodPut},
	}
	for _, route := range denied {
		if dashboardProxyAllowed(route.path, route.method) || submitterProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is proxied, want 404", route.method, route.path)
		}
	}
}

func TestGoalListQueryAllowsOnlyOneProjectFilter(t *testing.T) {
	for query, want := range map[string]bool{"project=widget": true, "project=": false, "project=a&project=b": false, "status=open": false} {
		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		if got := templateListQueryAllowed(values); got != want {
			t.Errorf("query %q allowed=%v, want %v", query, got, want)
		}
	}
}

func TestGoalProxyWritesNeedCSRFAndOrigin(t *testing.T) {
	handler := testWebHandler(t)
	cookie, csrf := templateProxySession(t, handler)
	send := func(method, target, token, origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, strings.NewReader(`{"name":"Launch"}`))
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

	for _, target := range []string{"/ui/api/v1/goals", "/ui/api/v1/goals/goal_1", "/ui/api/v1/threads/thr_1/goal"} {
		method := http.MethodPost
		if strings.Contains(target, "/threads/") {
			method = http.MethodPut
		} else if strings.Contains(target, "goal_1") {
			method = http.MethodPut
		}
		if response := send(method, target, "", "https://factory.example"); response.Code != http.StatusForbidden {
			t.Errorf("%s %s without CSRF status=%d, want 403", method, target, response.Code)
		}
		if response := send(method, target, csrf, "https://evil.example"); response.Code != http.StatusForbidden {
			t.Errorf("%s %s from another origin status=%d, want 403", method, target, response.Code)
		}
	}
	if response := send(http.MethodGet, "/ui/api/v1/goals?status=open", "", ""); response.Code != http.StatusNotFound {
		t.Errorf("list with a non-project filter status=%d, want 404", response.Code)
	}
}
