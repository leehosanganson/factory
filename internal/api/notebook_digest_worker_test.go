package restapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// TestDigestAsksTheNotebookWhichResultsWaitForReview reads the digest as the operator through the
// HTTP route. The notebook's Worker answers the "working" call, and the finished hand-off names the
// result that still waits for review.
func TestDigestAsksTheNotebookWhichResultsWaitForReview(t *testing.T) {
	clock := time.Now().UTC()
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)
	thread, _, err := manager.AdmitThreadAs("digest-notebook", "admin", restjobs.Request{Repository: "plan", Task: "Plan the bathroom"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}

	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind == "working" {
			return map[string]any{"short_ids": []string{claim.Job.ID[:8]}}, op.Notebook == "plan"
		}
		return map[string]any{"reminders": []any{}, "truncated": false}, op.Kind == "reminders"
	})
	defer stop()
	response := operatorRequest(handler, http.MethodGet, "/v1/digest", "")
	if response.Code != http.StatusOK {
		t.Fatalf("digest status = %d body = %s", response.Code, response.Body.String())
	}
	var digest digestResponse
	if err := json.Unmarshal(response.Body.Bytes(), &digest); err != nil {
		t.Fatal(err)
	}
	for _, item := range digest.Review {
		if item.ID != thread.Thread.ID {
			continue
		}
		if item.Notebook != "plan" || item.ReviewJobID != claim.Job.ID || item.Project != "" {
			t.Fatalf("digest hand-off = %+v, want notebook plan waiting for review as job %s", item, claim.Job.ID)
		}
		return
	}
	t.Fatalf("digest review = %+v, want the notebook hand-off", digest.Review)
}
