package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func projectChecksCall(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	h.ServeAsDashboardOperator(response, request)
	return response
}

func projectChecksPresetOf(t *testing.T, h *Handler, alias string) string {
	t.Helper()
	response := projectChecksCall(h, http.MethodGet, "/v1/projects/"+alias+"/checks", "")
	if response.Code != http.StatusOK {
		t.Fatalf("read preset: %d %s", response.Code, response.Body.String())
	}
	var got ProjectChecksResponse
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got.Preset
}

func TestProjectChecksPresetIsSavedPerProjectForTheOperator(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	if response := addGitLink(h, "https://gitlab.com/group/website.git"); response.Code != http.StatusCreated {
		t.Fatalf("add link: %d %s", response.Code, response.Body.String())
	}
	if got := projectChecksPresetOf(t, h, "website"); got != "automatic" {
		t.Fatalf("default preset = %q, want automatic", got)
	}
	response := projectChecksCall(h, http.MethodPut, "/v1/projects/website/checks", `{"preset":"website"}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"preset":"website"`) {
		t.Fatalf("save preset: %d %s", response.Code, response.Body.String())
	}
	if got := projectChecksPresetOf(t, h, "website"); got != "website" {
		t.Fatalf("saved preset = %q, want website", got)
	}
}

func TestProjectChecksPresetRefusesUnknownChoicesAndProjects(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	if response := addGitLink(h, "https://gitlab.com/group/website.git"); response.Code != http.StatusCreated {
		t.Fatalf("add link: %d %s", response.Code, response.Body.String())
	}
	for _, body := range []string{`{"preset":"npm test"}`, `{"preset":"WEBSITE"}`, `{}`, `{"preset":"none","command":"x"}`, `not json`} {
		response := projectChecksCall(h, http.MethodPut, "/v1/projects/website/checks", body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body %s: %d %s, want 400", body, response.Code, response.Body.String())
		}
	}
	if response := projectChecksCall(h, http.MethodPut, "/v1/projects/no-such-project/checks", `{"preset":"none"}`); response.Code != http.StatusNotFound {
		t.Fatalf("unknown project: %d %s, want 404", response.Code, response.Body.String())
	}
	if got := projectChecksPresetOf(t, h, "website"); got != "automatic" {
		t.Fatalf("preset after refused writes = %q, want automatic", got)
	}
}

func TestProjectChecksPresetIsNotOfferedToOtherCallers(t *testing.T) {
	h := newGitHubTestHandler(t, "")
	if response := addGitLink(h, "https://gitlab.com/group/website.git"); response.Code != http.StatusCreated {
		t.Fatalf("add link: %d %s", response.Code, response.Body.String())
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/v1/projects/website/checks", strings.NewReader(`{"preset":"none"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+testAPIKey)
	h.ServeHTTP(response, request)
	if response.Code == http.StatusOK {
		t.Fatalf("API caller saved a project check preset: %d %s", response.Code, response.Body.String())
	}
	if got := projectChecksPresetOf(t, h, "website"); got != "automatic" {
		t.Fatalf("preset after API write = %q, want automatic", got)
	}
}

func TestProjectChecksRouteAcceptsOnlyReadAndSaveOfOneProject(t *testing.T) {
	allowed := []struct{ path, method string }{
		{"/v1/projects/website/checks", http.MethodGet},
		{"/v1/projects/website/checks", http.MethodPut},
	}
	for _, route := range allowed {
		if !routeAllowed(dashboardAdmin, route.path, route.method) {
			t.Errorf("%s %s is not routed", route.method, route.path)
		}
	}
	for _, route := range []struct{ path, method string }{
		{"/v1/projects/website/checks", http.MethodPost},
		{"/v1/projects//checks", http.MethodPut},
		{"/v1/projects/a/b/checks", http.MethodPut},
		{"/v1/projects/website", http.MethodPut},
	} {
		if routeAllowed(dashboardAdmin, route.path, route.method) {
			t.Errorf("%s %s is routed, want 404", route.method, route.path)
		}
	}
}
