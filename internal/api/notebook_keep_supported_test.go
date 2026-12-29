package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// TestNotebookKeepSkipsPagesWithProblemsOnlyWhenAsked checks the Keep body: without the flag a Keep
// is the whole-result Keep, and with it the Keep goes to the Worker as keep_supported.
func TestNotebookKeepSkipsPagesWithProblemsOnlyWhenAsked(t *testing.T) {
	clock := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "keep-supported-job", "plan", "Draft the plan")
	keepPath := "/v1/folder/notebooks/plan/results/" + jobID + "/keep"
	short := jobID[:8]
	done := notebookResultDTO{OK: true, Message: "Kept.", Data: json.RawMessage(`{"done":true}`)}

	cases := []struct {
		name string
		body string
		kind string
	}{
		{"no body", "", "keep"},
		{"flag false", `{"skip_pages_with_problems":false}`, "keep"},
		{"flag true", `{"skip_pages_with_problems":true}`, "keep_supported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, call := historyAnswer(t, handler, http.MethodPost, keepPath, tc.body, done)
			if response.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if call.Kind != tc.kind || call.Notebook != "plan" {
				t.Fatalf("call kind=%q notebook=%q, want %q", call.Kind, call.Notebook, tc.kind)
			}
			args := string(call.Args)
			if !strings.Contains(args, `"request":"Draft the plan"`) || !strings.Contains(args, `"short_id":"`+short+`"`) {
				t.Fatalf("args = %s", args)
			}
		})
	}
}

func TestNotebookKeepReviewedPaths(t *testing.T) {
	clock := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	job := finishedNotebookJob(t, handler, "reviewed-keep", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + job + "/keep"
	body := `{"skip_pages_with_problems":true,"expected_paths":["pages/Peas.md"]}`
	for _, tc := range []struct{ code, message, want string }{
		{"result_paths_changed", "The changes are different now.", "result_paths_changed"},
		{"invalid", notebookKindUnknownMessage, "worker_outdated"},
	} {
		response, call := historyAnswer(t, handler, http.MethodPost, path, body, notebookResultDTO{Code: tc.code, Message: tc.message})
		if call.Kind != "keep_reviewed" || !strings.Contains(string(call.Args), `"expected_paths":["pages/Peas.md"]`) {
			t.Fatalf("call = %s %s", call.Kind, call.Args)
		}
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"`+tc.want+`"`) {
			t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
		}
	}
}

// TestNotebookKeepSupportedRefusalsAnswerBeforeAnyCall checks that a Keep body that is not the
// flag object is refused, and that a job the route does not serve is refused before the body is read.
func TestNotebookKeepSupportedRefusalsAnswerBeforeAnyCall(t *testing.T) {
	clock := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	done := finishedNotebookJob(t, handler, "refused-keep-job", "plan", "Draft the plan")
	queued, _, err := handler.manager.AdmitAs("queued-keep-job", "alice", restjobs.Request{Repository: "plan", Task: "Not run yet"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path, body string
		status     int
	}{
		{"/v1/folder/notebooks/plan/results/" + done + "/keep", `{"skip_pages_with_problems":true,"expected_paths":null}`, http.StatusBadRequest},
		{"/v1/folder/notebooks/plan/results/" + done + "/keep", `{"expected_paths":[]}`, http.StatusBadRequest},
		{"/v1/folder/notebooks/plan/results/" + done + "/keep", `{"skip_pages_with_problems":"yes"}`, http.StatusBadRequest},
		{"/v1/folder/notebooks/plan/results/" + done + "/keep", `{"pages":["pages/welcome.md"]}`, http.StatusBadRequest},
		{"/v1/folder/notebooks/plan/results/" + done + "/keep", `{"skip_pages_with_problems":true}extra`, http.StatusBadRequest},
		{"/v1/folder/notebooks/plan/results/" + queued.ID + "/keep", `{"skip_pages_with_problems":true}`, http.StatusNotFound},
		{"/v1/folder/notebooks/plan/results/" + queued.ID + "/keep", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, http.MethodPost, tc.path, tc.body)
		if response.Code != tc.status {
			t.Fatalf("POST %s body=%s: status=%d body=%s, want %d", tc.path, tc.body, response.Code, response.Body.String(), tc.status)
		}
	}
	if pending := len(handler.notebooks.ops); pending != 0 {
		t.Fatalf("refused keep requests queued %d calls", pending)
	}
}

// TestNotebookKeepSupportedNothingKeepableIs422 checks that the Worker's refusal for a result with
// nothing keepable reaches the person as 422 result_unsupported, as a whole-result refusal does.
func TestNotebookKeepSupportedNothingKeepableIs422(t *testing.T) {
	clock := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "nothing-keepable-job", "plan", "Draft the plan")
	response, call := historyAnswer(t, handler, http.MethodPost, "/v1/folder/notebooks/plan/results/"+jobID+"/keep", `{"skip_pages_with_problems":true}`, notebookResultDTO{OK: false, Code: "result_unsupported", Message: "Factory can't keep this result. It changes files outside the notebook's pages, or a page Factory cannot read. Discard it instead."})
	if call.Kind != "keep_supported" {
		t.Fatalf("call kind = %q", call.Kind)
	}
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), `"code":"result_unsupported"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

// TestNotebookKeepWithAnEmptyChunkedBodyIsAPlainKeep checks that a Keep whose body is sent chunked
// and is empty is the whole-result Keep, as a Keep with no body is.
func TestNotebookKeepWithAnEmptyChunkedBodyIsAPlainKeep(t *testing.T) {
	clock := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "chunked-keep-job", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/keep"
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(""))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeAsDashboardOperator(response, req)
		answered <- response
	}()
	call := awaitNotebookCall(t, handler)
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Message: "Kept.", Data: json.RawMessage(`{"done":true}`)})
	if response := <-answered; response.Code != http.StatusOK || call.Kind != "keep" {
		t.Fatalf("chunked empty keep: kind=%q status=%d body=%s", call.Kind, response.Code, response.Body.String())
	}
}

// TestNotebookKeepSupportedAgainstAnOlderWorkerSaysToUpdateIt checks that a Worker that does not know
// keep_supported is reported as an outdated Worker with plain words, and that a whole-result Keep to
// the same Worker keeps its own refusal.
func TestNotebookKeepSupportedAgainstAnOlderWorkerSaysToUpdateIt(t *testing.T) {
	clock := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "old-worker-job", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/keep"
	unknown := notebookResultDTO{OK: false, Code: "invalid", Message: notebookKindUnknownMessage}

	response, call := historyAnswer(t, handler, http.MethodPost, path, `{"skip_pages_with_problems":true}`, unknown)
	if call.Kind != notebookKeepSupportedKind {
		t.Fatalf("call kind = %q", call.Kind)
	}
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"worker_outdated"`) || !strings.Contains(response.Body.String(), workerOutdatedMessage) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}

	response, _ = historyAnswer(t, handler, http.MethodPost, path, "", unknown)
	if response.Code != http.StatusBadRequest || strings.Contains(response.Body.String(), "worker_outdated") {
		t.Fatalf("whole-result keep: status=%d body=%s", response.Code, response.Body.String())
	}
}
