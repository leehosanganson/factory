package restweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTemplateProxyAllowlistIsExact(t *testing.T) {
	allowed := []struct{ path, method string }{
		{"/ui/api/v1/templates", http.MethodGet},
		{"/ui/api/v1/templates", http.MethodPost},
		{"/ui/api/v1/templates/tpl_1", http.MethodGet},
		{"/ui/api/v1/templates/tpl_1", http.MethodPut},
		{"/ui/api/v1/templates/tpl_1", http.MethodDelete},
	}
	for _, route := range allowed {
		if !dashboardProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is not proxied, want allowed", route.method, route.path)
		}
	}
	denied := []struct{ path, method string }{
		{"/ui/api/v1/templates", http.MethodPut},
		{"/ui/api/v1/templates", http.MethodDelete},
		{"/ui/api/v1/templates/", http.MethodGet},
		{"/ui/api/v1/templates/tpl_1/extra", http.MethodGet},
		{"/ui/api/v1/templates/tpl_1", http.MethodPatch},
		{"/ui/api/v1/templates/tpl_1", http.MethodPost},
	}
	for _, route := range denied {
		if dashboardProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is proxied, want 404", route.method, route.path)
		}
	}
}

func TestTemplateListQueryAllowsOnlyOneProjectFilter(t *testing.T) {
	cases := []struct {
		query string
		ok    bool
	}{
		{"project=widget", true},
		{"project=", false},
		{"project=a&project=b", false},
		{"other=x", false},
		{"project=widget&limit=5", false},
	}
	for _, c := range cases {
		values, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := templateListQueryAllowed(values); got != c.ok {
			t.Errorf("query %q allowed=%v, want %v", c.query, got, c.ok)
		}
	}
}

// templateProxySession logs in as the operator and returns the session cookie and CSRF token.
func templateProxySession(t *testing.T, handler http.Handler) (*http.Cookie, string) {
	t.Helper()
	login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {"web-test-token"}}.Encode()))
	login.Host = "factory.example"
	login.Header.Set("Origin", "https://factory.example")
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, login)
	if response.Code != http.StatusOK || len(response.Result().Cookies()) == 0 {
		t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
	}
	var session struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &session); err != nil || session.CSRF == "" {
		t.Fatalf("login response=%s err=%v", response.Body.String(), err)
	}
	return response.Result().Cookies()[0], session.CSRF
}

func TestTemplateProxyRoutesQueriesAndWritesThroughSessionChecks(t *testing.T) {
	handler := testWebHandler(t)
	cookie, csrf := templateProxySession(t, handler)
	send := func(method, target, body, token, origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, strings.NewReader(body))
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

	if response := send(http.MethodGet, "/ui/api/v1/templates?project=widget", "", "", ""); response.Code != http.StatusOK {
		t.Fatalf("list with project status=%d body=%s", response.Code, response.Body.String())
	}
	for _, target := range []string{"/ui/api/v1/templates?project=a&project=b", "/ui/api/v1/templates?other=x", "/ui/api/v1/templates/tpl_1/extra"} {
		if response := send(http.MethodGet, target, "", "", ""); response.Code != http.StatusNotFound {
			t.Errorf("GET %s status=%d, want 404", target, response.Code)
		}
	}
	// Any non-GET request with a query is refused by the global guard before the template routes.
	if response := send(http.MethodPost, "/ui/api/v1/templates?project=widget", "{}", csrf, "https://factory.example"); response.Code != http.StatusBadRequest {
		t.Errorf("POST with a query status=%d, want 400", response.Code)
	}

	body := `{"project":"widget","name":"Hours","task":"Update the hours."}`
	if response := send(http.MethodPost, "/ui/api/v1/templates", body, "", "https://factory.example"); response.Code != http.StatusForbidden {
		t.Errorf("POST without CSRF status=%d body=%s, want 403", response.Code, response.Body.String())
	}
	if response := send(http.MethodPost, "/ui/api/v1/templates", body, csrf, "https://evil.example"); response.Code != http.StatusForbidden {
		t.Errorf("POST from another origin status=%d body=%s, want 403", response.Code, response.Body.String())
	}
	if response := send(http.MethodPost, "/ui/api/v1/templates", body, csrf, ""); response.Code != http.StatusForbidden {
		t.Errorf("POST without Origin status=%d body=%s, want 403", response.Code, response.Body.String())
	}
	if response := send(http.MethodPut, "/ui/api/v1/templates/tpl_1", body, "", "https://factory.example"); response.Code != http.StatusForbidden {
		t.Errorf("PUT without CSRF status=%d body=%s, want 403", response.Code, response.Body.String())
	}
	if response := send(http.MethodDelete, "/ui/api/v1/templates/tpl_1", "", "", "https://factory.example"); response.Code != http.StatusForbidden {
		t.Errorf("DELETE without CSRF status=%d body=%s, want 403", response.Code, response.Body.String())
	}
	if response := send(http.MethodPost, "/ui/api/v1/templates", body, csrf, "https://factory.example"); response.Code != http.StatusCreated {
		t.Fatalf("POST with CSRF and origin status=%d body=%s, want 201", response.Code, response.Body.String())
	}
}

func TestTemplateProxyRefusesWritesWithoutASession(t *testing.T) {
	handler := testWebHandler(t)
	request := httptest.NewRequest(http.MethodPost, "/ui/api/v1/templates", strings.NewReader(`{"project":"widget","name":"Hours","task":"x"}`))
	request.Host = "factory.example"
	request.Header.Set("Origin", "https://factory.example")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous POST status=%d body=%s, want 401", response.Code, response.Body.String())
	}
}
