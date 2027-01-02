package restapi

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Without a database of notes there is no notebook to make or read, and the person hears why.
func TestNotebooksWithoutANoteStoreAnswerUnavailable(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/folder/notebooks", ""},
		{http.MethodPost, "/v1/folder/notebooks", `{"title":"Garden"}`},
		{http.MethodGet, "/v1/folder/notebooks/working", ""},
		{http.MethodGet, "/v1/folder/notebooks/search?q=plan", ""},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages", ""},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/a.md", ""},
		{http.MethodPut, "/v1/folder/notebooks/plan/pages/a.md", `{"content":"# A\n"}`},
		{http.MethodGet, "/v1/folder/notebooks/plan/sources", ""},
		{http.MethodGet, "/v1/folder/notebooks/plan/download", ""},
		{http.MethodGet, "/v1/folder/notebooks/plan/download/a.docx", ""},
	} {
		response := operatorRequest(handler, tc.method, tc.path, tc.body)
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "notebook_unavailable") || !strings.Contains(response.Body.String(), notebookUnavailable) {
			t.Fatalf("%s %s: status=%d body=%s", tc.method, tc.path, response.Code, response.Body.String())
		}
	}
}

func TestDatabaseNotebookRoutesRefuseBadInputBeforeAnyWrite(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler, notes := noteTestHandler(t, &clock, map[string]string{"plan/pages/a.md": "# A\n"})
	cases := []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/v1/folder/notebooks", `{"title":""}`, http.StatusBadRequest},
		{http.MethodPost, "/v1/folder/notebooks", `{"title":"Trip","template":"nope"}`, http.StatusBadRequest},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/notes.txt", "", http.StatusBadRequest},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/id_rsa.md", "", http.StatusBadRequest},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages?x=1", "", http.StatusBadRequest},
		{http.MethodPut, "/v1/folder/notebooks/plan/pages/a.md", `{"content":"x","base_hash":"not-hex"}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/folder/notebooks/plan/pages/a.md", `{"content":"` + strings.Repeat("a", projectsfolder.MaxPageBytes+1) + `"}`, http.StatusRequestEntityTooLarge},
		{http.MethodDelete, "/v1/folder/notebooks/plan/pages/a.md", "", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, tc.method, tc.path, tc.body)
		if response.Code != tc.status {
			t.Fatalf("%s %s: status=%d body=%s, want %d", tc.method, tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
	if titles, _ := notes.NotebookHomes(t.Context()); len(titles) != 1 || len(notes.saved) != 0 || notes.pages["plan/pages/a.md"] != "# A\n" {
		t.Fatalf("a refused request wrote: notebooks %+v, versions %v", titles, notes.saved)
	}
}

func TestNotebookSyncRejectsMalformedReportsAndReturnsNoCalls(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)
	bodies := []string{
		`{"worker_id":"","boot_id":"boot-one","results":[]}`,
		`{"worker_id":"worker-one","boot_id":"boot-one","results":[{"id":"nope","ok":true}]}`,
		`{"worker_id":"worker-one","boot_id":"boot-one","results":[],"extra":1}`,
		`{"worker_id":"worker-one","boot_id":"boot-one","results":[{"id":"` + strings.Repeat("a", 32) + `","ok":true,"code":"` + strings.Repeat("c", 40) + `"}]}`,
	}
	for _, body := range bodies {
		request := httptest.NewRequest(http.MethodPost, notebookSyncPath, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.remoteNotebookSync(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body %.60s: status=%d, want 400", body, response.Code)
		}
	}
	request := httptest.NewRequest(http.MethodPost, notebookSyncPath, strings.NewReader(`{"worker_id":"worker-one","boot_id":"boot-one","results":[]}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.remoteNotebookSync(response, request)
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"hot":false,"ops":[]}` {
		t.Fatalf("valid sync: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestFolderReportRefusesUnknownKindAndLongTitles(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)
	bodies := []string{
		`{"worker_id":"worker-one","boot_id":"boot-one","projects":[{"name":"plan","versioned":true,"state":"ready","reason":"","kind":"project"}],"truncated":false,"results":[]}`,
		`{"worker_id":"worker-one","boot_id":"boot-one","projects":[{"name":"plan","versioned":true,"state":"ready","reason":"","kind":"notebook","title":"` + strings.Repeat("t", 121) + `"}],"truncated":false,"results":[]}`,
	}
	for _, body := range bodies {
		request := httptest.NewRequest(http.MethodPost, folderSyncPath, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.remoteFolderSync(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status=%d, want 400", response.Code)
		}
	}
}

func TestNotebookMessagesUsePlainWords(t *testing.T) {
	banned := regexp.MustCompile(`(?i)\b(chat(s|ted|ting)?|chatbot(s)?|assistant(s)?|repositor(y|ies)|repos?|branch(es|ed|ing)?|commit(s|ted|ting)?|merg(e|es|ed|ing)|conflict(s|ed|ing)?|revert(s|ed|ing)?|diffs?|git|version[ -]control|pull requests?|ask factory)\b`)
	messages := []string{notebookUnavailable, notebookFailedMessage, oldFolderNotebookMessage, projectsfolder.ErrVersionNotFound.Error(), projectsfolder.ErrPageChanged.Error(), projectsfolder.ErrResultKept.Error(), projectsfolder.ErrChangesClash.Error(), projectsfolder.ErrPagesChangedSince.Error(), projectsfolder.ErrResultUnsupported.Error(), projectsfolder.ErrResultRestored.Error()}
	for _, message := range messages {
		if banned.MatchString(message) {
			t.Fatalf("notebook message %q uses a banned word", message)
		}
	}
}

// TestNotebookRouteTableAllowsExactlyTheNotebookRoutes pins which method and path pairs the route
// table allows, over every route and a set of near misses. Every other pair is refused.
func TestNotebookRouteTableAllowsExactlyTheNotebookRoutes(t *testing.T) {
	const root = "/v1/folder/notebooks"
	const history = "/house/pages/plan.md/history"
	const result = "/house/results/job-1"
	allowed := map[string]bool{
		"GET ": true, "POST ": true, "GET /working": true,
		"GET /house/pages": true, "GET /house/pages/plan.md": true, "PUT /house/pages/plan.md": true,
		"GET /house/pages/junk": true, "PUT /house/pages/junk": true,
		"GET " + history: true, "GET " + history + "/v1": true, "GET " + history + "/junk": true, "POST " + history + "/v1/restore": true,
		"GET /house/download": true, "GET /house/download/plan.docx": true,
		"GET /house/sources": true, "POST /house/sources": true,
		"GET " + result: true, "POST " + result + "/decide": true,
		"GET " + result + "/pictures/before/a.png": true, "GET " + result + "/pictures/after/a.png": true,
		"GET " + result + "/pictures/before/junk": true, "GET " + result + "/pictures/after/junk": true,
	}
	paths := []string{
		"", "/working", "/house/pages", "/house/pages/plan.md", history, history + "/v1", history + "/v1/restore",
		"/house/download", "/house/download/plan.docx", "/house/sources", result,
		"X", "/house", "/unknown", "//pages", "/house/download/.docx", "/house/download/plan.md", "/house/pages/a/b.md",
		"/house/sources/paper.pdf", "/house/pages/plan.md/restore", history + "//restore", "/house/results//decide", result + "/other",
		result + "/keep", result + "/discard", result + "/restore-before", result + "/combine", result + "/choose",
		result + "/pictures", result + "/pictures/a.png", result + "/pictures/before", result + "/pictures/after",
		result + "/pictures/before/a.png", result + "/pictures/after/a.png", result + "/pictures/now/a.png",
	}
	for _, action := range notebookResultActions {
		paths = append(paths, result+"/"+action)
	}
	seen := map[string]bool{}
	for _, suffix := range paths {
		for _, extra := range []string{"", "/", "/junk"} {
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
				key := method + " " + suffix + extra
				got := NotebookRouteAllowed(root+suffix+extra, method)
				if got != allowed[key] {
					t.Errorf("%s allowed = %t, want %t", key, got, allowed[key])
				}
				seen[key] = seen[key] || got
			}
		}
	}
	for key := range allowed {
		if !seen[key] {
			t.Errorf("%s was never allowed", key)
		}
	}
}
