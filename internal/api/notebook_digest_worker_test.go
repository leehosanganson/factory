package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

	answered := make(chan *httptest.ResponseRecorder, 1)
	notebookWorkerSync(handler)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/digest", "")
	}()
	call := awaitNotebookCall(t, handler)
	if call.Kind != "working" || call.Notebook != "plan" {
		t.Fatalf("delivered call = %+v", call)
	}
	data, _ := json.Marshal(map[string][]string{"short_ids": {claim.Job.ID[:8]}})
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Message: "Listed.", Data: data})
	reminders := awaitNotebookCall(t, handler)
	if reminders.Kind != "reminders" {
		t.Fatalf("second call = %+v, want reminders", reminders)
	}
	notebookWorkerSync(handler, notebookResultDTO{ID: reminders.ID, OK: true, Message: "Listed.", Data: []byte(`{"reminders":[],"truncated":false}`)})
	response := <-answered
	if response.Code != http.StatusOK {
		t.Fatalf("digest status = %d body = %s", response.Code, response.Body.String())
	}
	var digest digestResponse
	if err := json.Unmarshal(response.Body.Bytes(), &digest); err != nil {
		t.Fatal(err)
	}
	for _, item := range digest.Finished {
		if item.ID != thread.Thread.ID {
			continue
		}
		if item.Notebook != "plan" || item.ReviewJobID != claim.Job.ID || item.Project != "" {
			t.Fatalf("digest hand-off = %+v, want notebook plan waiting for review as job %s", item, claim.Job.ID)
		}
		return
	}
	t.Fatalf("digest finished = %+v, want the notebook hand-off", digest.Finished)
}
