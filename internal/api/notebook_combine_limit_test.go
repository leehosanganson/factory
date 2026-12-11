package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Two combines of the same original, with different keys, sent at once: only one may be admitted.
// The second waits for the first's check, then sees the first run and is refused without a check.
func TestNotebookCombineLimitHoldsForConcurrentRequests(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	original := finishedNotebookJob(t, handler, "race-original", "plan", "Draft the plan")
	finishedCombineJob(t, handler, "race-existing", "plan", original, "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + original + "/combine"

	answers := make(chan int, 2)
	for _, key := range []string{"race-one", "race-two"} {
		go func(key string) {
			answers <- operatorRequestWithKey(handler, http.MethodPost, path, key).Code
		}(key)
	}
	call := awaitNotebookCall(t, handler)
	if call.Kind != "combine_check" {
		t.Fatalf("first call kind %q, want combine_check", call.Kind)
	}
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Data: json.RawMessage(`{"ok":true}`)})

	codes := []int{<-answers, <-answers}
	accepted, refused := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			refused++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if accepted != 1 || refused != 1 {
		t.Fatalf("statuses %v: want one 202 and one 409", codes)
	}
	if ops := notebookWorkerSync(handler).Ops; len(ops) != 0 {
		t.Fatalf("the refused request queued %d notebook calls", len(ops))
	}
}

// A run that failed still counts toward the limit, so an operator cannot retry past it.
func TestNotebookCombineLimitCountsFailedRuns(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	original := finishedNotebookJob(t, handler, "failed-original", "plan", "Draft the plan")
	failed := admitCombineRun(t, handler, "failed-one", original, original)
	finishCombineRun(t, handler, failed, restjobs.StatusFailed)
	finishedCombineJob(t, handler, "failed-two", "plan", original, "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + original + "/combine"

	response := operatorRequestWithKey(handler, http.MethodPost, path, "failed-key")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"code":"combine_limit"`) {
		t.Fatalf("status %d body=%s", response.Code, response.Body.String())
	}
}

// A combine of a combine replaces both the combine it came from and the root original, so the
// keep records both as superseded, in one Factory-Supersedes trailer each.
func TestNotebookCombineOfACombineKeepsWithBothSupersedes(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	root := finishedNotebookJob(t, handler, "chain-root", "plan", "Draft the plan")
	first := admitCombineRun(t, handler, "chain-first", root, root)
	finishCombineRun(t, handler, first, restjobs.StatusSucceeded)
	second := admitCombineRun(t, handler, "chain-second", first, root)
	finishCombineRun(t, handler, second, restjobs.StatusSucceeded)

	base := "/v1/folder/notebooks/plan/results/" + second
	response, call := historyAnswer(t, handler, http.MethodPost, base+"/keep", "", notebookResultDTO{OK: true, Message: "Kept.", Data: json.RawMessage(`{"done":true}`)})
	args := string(call.Args)
	want := `"supersedes":"` + first[:8] + `,` + root[:8] + `"`
	if response.Code != http.StatusOK || call.Kind != "keep" || !strings.Contains(args, want) {
		t.Fatalf("keep call=%+v status=%d want %s", call, response.Code, want)
	}
}

// admitCombineRun admits a combine job for result, whose original is original, and returns its ID.
func admitCombineRun(t *testing.T, handler *Handler, key, result, original string) string {
	t.Helper()
	job, _, err := handler.manager.AdmitAs(key, "alice", restjobs.Request{Repository: "plan", Task: notebookCombineTask, Combine: &restjobs.Combine{Result: result, Original: original, Request: "Draft the plan"}})
	if err != nil {
		t.Fatal(err)
	}
	return job.ID
}

// finishCombineRun claims the next queued job, which must be job, and finishes it with status.
func finishCombineRun(t *testing.T, handler *Handler, job string, status restjobs.Status) {
	t.Helper()
	claim, err := handler.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if claim.Job.ID != job {
		t.Fatalf("claimed %s, want %s", claim.Job.ID, job)
	}
	if err := handler.manager.FinishAttempt(claim.Attempt, status); err != nil {
		t.Fatal(err)
	}
}
