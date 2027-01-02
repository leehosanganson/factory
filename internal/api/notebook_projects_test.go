package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// notebookTestHandler is an operator handler whose notebook registry runs on a clock the test controls.
func notebookTestHandler(t *testing.T, clock *time.Time) *Handler {
	t.Helper()
	handler := folderOperatorHandler(t, clock)
	handler.notebooks = newNotebookRegistry(func() time.Time { return *clock })
	return handler
}

// notebookWorkerSync is one sync from a Worker that has the folder mounted.
func notebookWorkerSync(handler *Handler, results ...notebookResultDTO) notebookSyncResponse {
	return handler.syncNotebooks(notebookSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Results: results})
}

// awaitNotebookCall polls the Worker's sync until a call is delivered, then returns it.
func awaitNotebookCall(t *testing.T, handler *Handler) notebookOpDeliver {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if response := notebookWorkerSync(handler); len(response.Ops) > 0 {
			return response.Ops[0]
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no notebook call reached the Worker")
	return notebookOpDeliver{}
}

func TestNotebookCallRoundTripThroughTheWorker(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/pages", "")
	}()
	call := awaitNotebookCall(t, handler)
	if call.Kind != "list_pages" || call.Notebook != "plan" || string(call.Args) != "{}" {
		t.Fatalf("delivered call = %+v", call)
	}
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Message: "Listed.", Data: json.RawMessage(`{"pages":[{"file":"a.md","title":"A"}],"truncated":false}`)})
	response := <-answered
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"file":"a.md"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestNotebookCallReportsWorkerFailuresInPlainWords(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodPut, "/v1/folder/notebooks/plan/pages/a.md", `{"content":"# A\n","base_hash":"`+strings.Repeat("a", 64)+`"}`)
	}()
	call := awaitNotebookCall(t, handler)
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: false, Code: "page_changed", Message: projectsfolder.ErrPageChanged.Error()})
	response := <-answered
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "Reload it to see the new version.") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestNotebookCallNeedsAWorkerThatSyncedRecently(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	clock = clock.Add(notebookWorkerTTL + time.Second)
	if response := operatorRequest(handler, http.MethodPost, "/v1/folder/notebooks", `{"title":"Trip"}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("stale Worker: status=%d", response.Code)
	}
}

// Without a database of notes there is no notebook to make or read, and the person hears why.
func TestNotebooksWithoutANoteStoreAnswerUnavailable(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := folderOperatorHandler(t, &clock)
	if response := operatorRequest(handler, http.MethodPost, "/v1/folder/notebooks", `{"title":"Garden"}`); response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), notebookUnavailable) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/pages", ""); response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "notebook_unavailable") {
		t.Fatalf("read: status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestNotebookCallTimesOutAndIsNotRunLate(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	saved := notebookWaitTimeout
	notebookWaitTimeout = 20 * time.Millisecond
	t.Cleanup(func() { notebookWaitTimeout = saved })

	response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/pages", "")
	if response.Code != http.StatusGatewayTimeout || !strings.Contains(response.Body.String(), "notebook_timeout") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if late := notebookWorkerSync(handler); len(late.Ops) != 0 {
		t.Fatalf("a call the browser gave up on was still delivered: %+v", late.Ops)
	}
}

func TestNotebookQueueDropsUnclaimedCallsAfterExpiry(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	if _, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage("{}")); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(notebookOpExpiry + time.Second)
	if response := notebookWorkerSync(handler); len(response.Ops) != 0 {
		t.Fatalf("an expired call was delivered: %+v", response.Ops)
	}
}

func TestNotebookPendingLimits(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	for range maxNotebookOpsPerNotebook {
		if _, err := handler.notebooks.enqueue("read_page", "plan", json.RawMessage("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := handler.notebooks.enqueue("read_page", "plan", json.RawMessage("{}")); err != errNotebookBusy {
		t.Fatalf("ninth call for one notebook: err = %v, want busy", err)
	}
	for i := range maxNotebookOps - maxNotebookOpsPerNotebook {
		if _, err := handler.notebooks.enqueue("read_page", "other"+string(rune('a'+i%26))+string(rune('a'+i/26)), json.RawMessage("{}")); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if _, err := handler.notebooks.enqueue("read_page", "last", json.RawMessage("{}")); err != errNotebookBusy {
		t.Fatalf("call beyond the total limit: err = %v, want busy", err)
	}
}

func TestNotebookListComesFromTheFolderReport(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
		{Name: "site", State: "ready", Versioned: true},
	}})
	response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Notebooks []notebookSummary `json:"notebooks"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Notebooks) != 1 || body.Notebooks[0] != (notebookSummary{Name: "plan", Title: "Home plan"}) {
		t.Fatalf("notebooks = %+v", body.Notebooks)
	}
}

func TestNotebookRoutesRefuseBadInputBeforeAnyCall(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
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
	if pending := len(handler.notebooks.ops); pending != 0 {
		t.Fatalf("refused requests queued %d calls", pending)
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

func TestNotebookSyncRejectsMalformedReports(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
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
}

func TestFolderReportRefusesUnknownKindAndLongTitles(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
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
	messages := []string{notebookUnavailable, notebookBusyMessage, notebookTimeoutMessage, notebookFailedMessage, projectsfolder.ErrVersionNotFound.Error(), projectsfolder.ErrPageChanged.Error(), projectsfolder.ErrResultKept.Error(), projectsfolder.ErrChangesClash.Error(), projectsfolder.ErrPagesChangedSince.Error(), projectsfolder.ErrResultUnsupported.Error(), projectsfolder.ErrResultRestored.Error()}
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
		"GET " + result: true, "POST " + result + "/keep": true, "POST " + result + "/discard": true,
		"POST " + result + "/restore-before": true, "POST " + result + "/combine": true, "POST " + result + "/choose": true, "POST " + result + "/decide": true,
		"GET " + result + "/pictures/before/a.png": true, "GET " + result + "/pictures/after/a.png": true,
		"GET " + result + "/pictures/before/junk": true, "GET " + result + "/pictures/after/junk": true,
	}
	paths := []string{
		"", "/working", "/house/pages", "/house/pages/plan.md", history, history + "/v1", history + "/v1/restore",
		"/house/download", "/house/download/plan.docx", "/house/sources", result,
		"X", "/house", "/unknown", "//pages", "/house/download/.docx", "/house/download/plan.md", "/house/pages/a/b.md",
		"/house/sources/paper.pdf", "/house/pages/plan.md/restore", history + "//restore", "/house/results//keep", result + "/other",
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
