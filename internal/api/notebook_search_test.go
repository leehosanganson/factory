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

func TestNotebookSearchAndLinksAccess(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	notebookWorkerSync(h)
	for _, tc := range []struct{ suffix, kind, notebook, args string }{
		{"search?q=+Budget+", "search_pages", "", `{"q":"Budget"}`},
		{"search/pages/plan.md/links", "page_links", "search", `{"path":"pages/plan.md"}`},
		{"plan/pages?links=true", "list_pages", "plan", `{"links":"true"}`},
		{"plan/pages?links=no", "list_pages", "plan", `{}`},
	} {
		path := "/v1/folder/notebooks/" + tc.suffix
		for _, role := range []string{"operator", "submitter", "old worker"} {
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				if role == "submitter" {
					w := httptest.NewRecorder()
					h.ServeAsDashboardSubmitter(w, httptest.NewRequest(http.MethodGet, path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
					done <- w
				} else {
					done <- operatorRequest(h, http.MethodGet, path, "")
				}
			}()
			op := awaitNotebookCall(t, h)
			if op.Kind != tc.kind || op.Notebook != tc.notebook || string(op.Args) != tc.args {
				t.Fatalf("%s %s: %+v", tc.suffix, role, op)
			}
			if role == "old worker" && op.Kind != "list_pages" {
				notebookWorkerSync(h, notebookResultDTO{ID: op.ID, Code: "invalid", Message: notebookKindUnknownMessage})
				w := <-done
				if w.Code != 409 || !strings.Contains(w.Body.String(), "worker_outdated") {
					t.Fatalf("%d %s", w.Code, w.Body.String())
				}
				continue
			}
			notebookWorkerSync(h, notebookResultDTO{ID: op.ID, OK: true, Data: []byte(`{"ok":true}`)})
			w := <-done
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
				t.Fatalf("%s: %d %s", role, w.Code, w.Body.String())
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 401 {
			t.Fatalf("signed out: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestNotebookSearchQuery(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	for _, query := range []string{"", "?q=++", "?q=" + url.QueryEscape(strings.Repeat("水", 201)), "?q=x&q=y", "?q=x&other=y", "?q=%ff"} {
		w := operatorRequest(h, http.MethodGet, "/v1/folder/notebooks/search"+query, "")
		if w.Code != 400 {
			t.Fatalf("%s: %d", query, w.Code)
		}
	}
	w := operatorRequest(h, http.MethodGet, "/v1/folder/notebooks/search?q="+url.QueryEscape(strings.Repeat("水", 200)), "")
	if w.Code != 503 {
		t.Fatalf("expected valid request without worker, got %d", w.Code)
	}
}

func TestSearchDoesNotFillCreationQueue(t *testing.T) {
	clock := time.Now()
	h := notebookTestHandler(t, &clock)
	notebookWorkerSync(h)
	for range maxNotebookOpsPerNotebook {
		if _, err := h.notebooks.enqueue("search_pages", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.notebooks.enqueue("search_pages", "", nil); err != errNotebookBusy {
		t.Fatal(err)
	}
	if _, err := h.notebooks.enqueue("create", "", nil); err != nil {
		t.Fatal(err)
	}
	if ops := notebookWorkerSync(h).Ops; len(ops) != 2 || ops[0].Kind != "create" || ops[1].Kind != "search_pages" {
		t.Fatalf("ops=%+v", ops)
	}
}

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
