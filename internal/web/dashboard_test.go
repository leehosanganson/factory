package restweb

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// needDashboard skips a test of the built dashboard in a checkout without one. `make test` and CI never skip: they
// use the dashboard build tag, which does not compile without it.
func needDashboard(t *testing.T) {
	t.Helper()
	if _, err := fs.Stat(embedded, "assets/index.html"); err != nil {
		t.Skip("the dashboard is not built; run make frontend-build")
	}
}

// stubDashboard stands in for the built dashboard in tests that check who gets it, not what is in it.
var stubDashboard = fstest.MapFS{"assets/index.html": {Data: []byte("<!doctype html>")}, "assets/sw.js": {Data: []byte("//")}}

func TestAFactoryBuiltWithoutItsDashboardSaysHowToBuildIt(t *testing.T) {
	handler := testWebHandler(t)
	handler.(*Handler).dashboard = fstest.MapFS{"assets/README.md": {Data: []byte("placeholder")}}
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}
	for _, path := range []string{"/ui/", "/ui/invite"} {
		page := get(path)
		if page.Code != http.StatusServiceUnavailable || !strings.Contains(page.Body.String(), "make frontend-build") {
			t.Errorf("GET %s status=%d body=%q, want 503 naming make frontend-build", path, page.Code, page.Body.String())
		}
	}
	for _, path := range []string{"/ui/sw.js", "/ui/assets/dashboard.js", "/ui/assets/"} {
		if missing := get(path); missing.Code != http.StatusNotFound {
			t.Errorf("GET %s status=%d, want 404", path, missing.Code)
		}
	}
	if session := get("/ui/session"); session.Code != http.StatusOK {
		t.Errorf("GET /ui/session status=%d, want the rest of the server to work", session.Code)
	}
}

func TestTheFileThatKeepsTheDashboardFolderInGitIsNeverServed(t *testing.T) {
	if _, err := fs.Stat(embedded, "assets/README.md"); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	testWebHandler(t).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ui/assets/README.md", nil))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("GET /ui/assets/README.md status=%d, want 404", recorder.Code)
	}
}
