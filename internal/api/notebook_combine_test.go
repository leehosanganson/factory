package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// operatorRequestWithKey is operatorRequest with an Idempotency-Key header when key is not empty.
func operatorRequestWithKey(handler *Handler, method, path, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	response := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(response, req)
	return response
}

// combineAnswer sends a combine request, answers the Worker's combine check with result, and
// returns the response with the call that was answered.
func combineAnswer(t *testing.T, handler *Handler, path, key string, result notebookResultDTO) (*httptest.ResponseRecorder, notebookOpDeliver) {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	notebookWorkerSync(handler)
	go func() {
		answered <- operatorRequestWithKey(handler, http.MethodPost, path, key)
	}()
	call := awaitNotebookCall(t, handler)
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	return <-answered, call
}

// finishedCombineJob admits a combine job for the original result and runs it to success.
func finishedCombineJob(t *testing.T, handler *Handler, key, notebook, original, request string) string {
	t.Helper()
	job, _, err := handler.manager.AdmitAs(key, "alice", restjobs.Request{Repository: notebook, Task: notebookCombineTask, Combine: &restjobs.Combine{Result: original, Original: original, Request: request}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := handler.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if claim.Job.ID != job.ID {
		t.Fatalf("claimed %s, want %s", claim.Job.ID, job.ID)
	}
	if err := handler.manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	return job.ID
}

func TestNotebookCombineAdmitsAFollowUpJob(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "combine-original", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/combine"

	response, call := combineAnswer(t, handler, path, "combine-key", notebookResultDTO{OK: true, Data: json.RawMessage(`{"ok":true}`)})
	if call.Kind != "combine_check" || !strings.Contains(string(call.Args), `"short_id":"`+jobID[:8]+`"`) {
		t.Fatalf("combine check call=%+v", call)
	}
	if response.Code != http.StatusAccepted {
		t.Fatalf("status %d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Job struct {
			ID      string `json:"id"`
			Request struct {
				Task    string `json:"task"`
				Combine struct {
					Result   string `json:"result"`
					Original string `json:"original"`
					Request  string `json:"request"`
				} `json:"combine"`
			} `json:"request"`
		} `json:"job"`
		Replayed bool `json:"replayed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	combined, err := handler.manager.Get(body.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if body.Replayed || combined.Request.Combine == nil || combined.Request.Combine.Result != jobID || combined.Request.Combine.Original != jobID || combined.Request.Combine.Request != "Draft the plan" || combined.Request.Repository != "plan" || combined.Request.Task != notebookCombineTask {
		t.Fatalf("combine job %+v replayed=%v", combined.Request, body.Replayed)
	}

	response = operatorRequestWithKey(handler, http.MethodPost, path, "combine-key")
	var replay struct {
		Job      struct{ ID string } `json:"job"`
		Replayed bool                `json:"replayed"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusAccepted || !replay.Replayed || replay.Job.ID != body.Job.ID {
		t.Fatalf("replay status=%d body=%s", response.Code, response.Body.String())
	}
	if ops := notebookWorkerSync(handler).Ops; len(ops) != 0 {
		t.Fatalf("a replay queued %d notebook calls", len(ops))
	}
}

func TestNotebookCombineRefusesBadKeysAndReuse(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	first := finishedNotebookJob(t, handler, "first-original", "plan", "First request")
	second := finishedNotebookJob(t, handler, "second-original", "plan", "Second request")
	path := "/v1/folder/notebooks/plan/results/" + first + "/combine"

	if response := operatorRequestWithKey(handler, http.MethodPost, path, ""); response.Code != http.StatusBadRequest {
		t.Fatalf("missing key status %d", response.Code)
	}
	if response, _ := combineAnswer(t, handler, path, "shared-key", notebookResultDTO{OK: true, Data: json.RawMessage(`{"ok":true}`)}); response.Code != http.StatusAccepted {
		t.Fatalf("first combine status %d body=%s", response.Code, response.Body.String())
	}
	reuse := "/v1/folder/notebooks/plan/results/" + second + "/combine"
	if response := operatorRequestWithKey(handler, http.MethodPost, reuse, "shared-key"); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"idempotency_conflict"`) {
		t.Fatalf("reused key status %d body=%s", response.Code, response.Body.String())
	}
}

func TestNotebookCombineWireRefusals(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "wire-original", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/combine"

	cases := []struct {
		name   string
		result notebookResultDTO
		status int
		code   string
	}{
		{"no clash", notebookResultDTO{OK: false, Code: "no_clash", Message: projectsfolder.ErrNoClash.Error()}, http.StatusConflict, "notebook_no_clash"},
		{"already kept", notebookResultDTO{OK: false, Code: "result_kept", Message: projectsfolder.ErrResultKept.Error()}, http.StatusConflict, "result_kept"},
		{"restored", notebookResultDTO{OK: false, Code: "result_restored", Message: projectsfolder.ErrResultRestored.Error()}, http.StatusConflict, "result_restored"},
		{"full", notebookResultDTO{OK: false, Code: "notebook_full", Message: projectsfolder.ErrNotebookFull.Error()}, http.StatusConflict, "notebook_full"},
		{"missing", notebookResultDTO{OK: false, Code: "not_found", Message: "This result is no longer saved. It may have been discarded."}, http.StatusNotFound, "not_found"},
	}
	for _, tc := range cases {
		response, _ := combineAnswer(t, handler, path, "wire-"+tc.code, tc.result)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), `"code":"`+tc.code+`"`) {
			t.Fatalf("%s: status %d body=%s", tc.name, response.Code, response.Body.String())
		}
	}
	if jobs, err := handler.manager.ListJobs(t.Context(), 0, 0, 50); err != nil || len(jobs.Jobs) != 1 {
		t.Fatalf("refused combines admitted jobs: %d err=%v", len(jobs.Jobs), err)
	}
}

func TestNotebookCombineStopsAfterTwoRuns(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	original := finishedNotebookJob(t, handler, "limit-original", "plan", "Draft the plan")
	finishedCombineJob(t, handler, "limit-one", "plan", original, "Draft the plan")
	finishedCombineJob(t, handler, "limit-two", "plan", original, "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + original + "/combine"

	response := operatorRequestWithKey(handler, http.MethodPost, path, "limit-key")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"combine_limit"`) {
		t.Fatalf("limit status %d body=%s", response.Code, response.Body.String())
	}
	if ops := notebookWorkerSync(handler).Ops; len(ops) != 0 {
		t.Fatalf("a refused limit queued %d notebook calls", len(ops))
	}
}

func TestNotebookCombinedResultKeepsWithItsSupersedes(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	original := finishedNotebookJob(t, handler, "keep-original", "plan", "Draft the plan")
	combined := finishedCombineJob(t, handler, "keep-combined", "plan", original, "Draft the plan")
	base := "/v1/folder/notebooks/plan/results/" + combined

	response, call := historyAnswer(t, handler, http.MethodPost, base+"/keep", "", notebookResultDTO{OK: true, Message: "Kept.", Data: json.RawMessage(`{"done":true}`)})
	args := string(call.Args)
	if response.Code != http.StatusOK || call.Kind != "keep" || !strings.Contains(args, `"request":"Draft the plan"`) || !strings.Contains(args, `"supersedes":"`+original[:8]+`"`) {
		t.Fatalf("keep call=%+v status=%d", call, response.Code)
	}
}

func TestNotebookCombineMessagesUsePlainWords(t *testing.T) {
	for _, message := range []string{notebookCombineLimitMsg, projectsfolder.ErrNoClash.Error(), projectsfolder.ErrResultSuperseded.Error()} {
		if notebookWordingPattern.MatchString(message) {
			t.Fatalf("message %q uses a banned word", message)
		}
	}
}
