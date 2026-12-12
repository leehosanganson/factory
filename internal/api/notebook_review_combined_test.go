package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestNotebookReviewOfACombinedResultNamesTheOriginalRequest(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	original := finishedNotebookJob(t, handler, "review-combined-original", "plan", "Draft the plan")
	combined := finishedCombineJob(t, handler, "review-combined-result", "plan", original, "Draft the plan")
	review := notebookResultDTO{OK: true, Data: json.RawMessage(`{"kept":false,"pages":[],"truncated":false}`)}

	response, call := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+combined, "", review)
	if response.Code != http.StatusOK || call.Kind != "review" || !strings.Contains(response.Body.String(), `"combined":{"request":"Draft the plan"}`) {
		t.Fatalf("combined review status %d body=%s", response.Code, response.Body.String())
	}
	response, _ = historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+original, "", review)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"combined"`) {
		t.Fatalf("original review status %d body=%s", response.Code, response.Body.String())
	}
}

func TestNotebookReviewNamesAPendingCombineSoAReloadCanShowIt(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	result := finishedNotebookJob(t, handler, "review-pending-result", "plan", "Draft the plan")
	review := notebookResultDTO{OK: true, Data: json.RawMessage(`{"kept":false,"pages":[],"truncated":false}`)}
	job, _, err := handler.manager.AdmitAs("review-pending-combine", "alice", restjobs.Request{Repository: "plan", Task: notebookCombineTask, Combine: &restjobs.Combine{Result: result, Original: result, Request: "Draft the plan"}})
	if err != nil {
		t.Fatal(err)
	}

	response, _ := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+result, "", review)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"combine_job":"`+job.ID+`"`) {
		t.Fatalf("pending review status %d body=%s", response.Code, response.Body.String())
	}
	claim, err := handler.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	response, _ = historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+result, "", review)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"combine_job"`) {
		t.Fatalf("finished combine should not be named: status %d body=%s", response.Code, response.Body.String())
	}
}
