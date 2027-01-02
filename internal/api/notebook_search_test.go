package restapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestDatabaseNotebookSearchAndLinksAnswerEverySignedInRole(t *testing.T) {
	clock := time.Now()
	h, _ := noteTestHandler(t, &clock, map[string]string{"plan/pages/plan.md": "# Plan\n\nBudget in [costs](costs.md).\n", "plan/pages/costs.md": "# Costs\n"})
	for _, tc := range []struct{ suffix, want, not string }{
		{"search?q=+Budget+", `"file":"plan.md"`, `"file":"costs.md"`},
		{"plan/pages/costs.md/links", `"links":[{"file":"plan.md"`, `"file":"costs.md"`},
		{"plan/pages?links=true", `"links":["costs.md"]`, ""},
		{"plan/pages?links=no", `"file":"costs.md"`, `"links"`},
	} {
		path := "/v1/folder/notebooks/" + tc.suffix
		for _, role := range []string{"operator", "submitter"} {
			w := operatorRequest(h, http.MethodGet, path, "")
			if role == "submitter" {
				w = httptest.NewRecorder()
				h.ServeAsDashboardSubmitter(w, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
			}
			if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) || tc.not != "" && strings.Contains(w.Body.String(), tc.not) {
				t.Fatalf("%s %s: %d %s", tc.suffix, role, w.Code, w.Body.String())
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 401 {
			t.Fatalf("signed out: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestDatabaseNotebookSearchRefusesABadQuery(t *testing.T) {
	clock := time.Now()
	h, _ := noteTestHandler(t, &clock, map[string]string{"plan/pages/plan.md": "# Plan\n\n" + strings.Repeat("水", 200) + "\n"})
	for _, query := range []string{"", "?q=++", "?q=" + url.QueryEscape(strings.Repeat("水", 201)), "?q=x&q=y", "?q=x&other=y", "?q=%ff"} {
		w := operatorRequest(h, http.MethodGet, "/v1/folder/notebooks/search"+query, "")
		if w.Code != 400 {
			t.Fatalf("%s: %d", query, w.Code)
		}
	}
	w := operatorRequest(h, http.MethodGet, "/v1/folder/notebooks/search?q="+url.QueryEscape(strings.Repeat("水", 200)), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"file":"plan.md"`) {
		t.Fatalf("the longest query: %d %s", w.Code, w.Body.String())
	}
}
