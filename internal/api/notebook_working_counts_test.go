package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// TestWorkingCountsSummarizeEveryHandOffStatus checks that counts add up every hand-off of the operator's
// notebook, in each state the list can show, including the settled and failed ones the list leaves out.
func TestWorkingCountsSummarizeEveryHandOffStatus(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)

	waitingClaim, _ := completeThreadJob(t, manager, "counts-waiting", "", "plan", []restjobs.ChangedFile{{Path: "pages/a.md", Added: 1}})
	completeThreadJob(t, manager, "counts-finished", "", "plan", nil)
	_, _, err := manager.AdmitThreadAs("counts-failed", "admin", restjobs.Request{Repository: "plan", Task: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	failedClaim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(failedClaim.Attempt, restjobs.StatusFailed); err != nil {
		t.Fatal(err)
	}
	canceled, _, err := manager.AdmitThreadAs("counts-canceled", "admin", restjobs.Request{Repository: "plan", Task: "canceled"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Cancel(canceled.Jobs[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.AdmitThreadAs("counts-running", "admin", restjobs.Request{Repository: "plan", Task: "running"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNextAttempt(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.AdmitThreadAs("counts-queued", "admin", restjobs.Request{Repository: "plan", Task: "queued"}); err != nil {
		t.Fatal(err)
	}

	body := workingBody(t, handler, waitingClaim.Job.ID[:8])
	want := workingCounts{Total: 6, Running: 2, ReadyToReview: 1, Finished: 1, Failed: 2}
	if body.Counts != want {
		t.Fatalf("counts = %+v, want %+v", body.Counts, want)
	}
	if len(body.HandOffs) != 3 {
		t.Fatalf("list = %+v, want the running, queued and waiting hand-offs only", body.HandOffs)
	}
}

func TestWorkingCountsAreZeroWhenNothingIsWorkedOn(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
	}})
	body := workingBody(t, handler)
	if body.Counts != (workingCounts{}) || body.More {
		t.Fatalf("counts = %+v more = %t, want all zero and not partial", body.Counts, body.More)
	}
}

// A settled hand-off whose Worker did not answer cannot be told apart from a waiting change, so it is left
// out of the counts and the counts are marked partial rather than claiming the notebook is finished.
func TestWorkingCountsAreMarkedPartialWhenAWorkerDoesNotAnswer(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)
	completeThreadJob(t, manager, "partial-done", "", "plan", []restjobs.ChangedFile{{Path: "pages/a.md", Added: 1}})

	notebookWorkerSync(handler)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/working", "")
	}()
	call := awaitNotebookCall(t, handler)
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: false, Code: "notebook_failed", Message: "The notebook did not answer."})
	response := <-answered
	if response.Code != http.StatusOK {
		t.Fatalf("working status = %d body = %s", response.Code, response.Body.String())
	}
	var body workingResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Counts.Total != 0 || !body.Counts.Partial {
		t.Fatalf("counts = %+v, want nothing counted and partial", body.Counts)
	}
}

// Past the Thread page cap the counts cover only the Threads read, and say so with partial.
func TestWorkingCountsArePartialWhenThreadPagesAreCut(t *testing.T) {
	previous := workingMaxThreadPages
	workingMaxThreadPages = 1
	t.Cleanup(func() { workingMaxThreadPages = previous })
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	manager := newTestManager(t, restjobs.Config{QueueCapacity: 128, MaxConcurrentJobs: 1, MaxRecords: 256, MaxEventsPerJob: 10, MaxTaskBytes: 128})
	handler := newPrincipalTestHandler(t, manager, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true})
	handler.config.DashboardOperatorID = "admin"
	handler.notebooks = newNotebookRegistry(func() time.Time { return clock })
	handler.folders = newFolderRegistry(func() time.Time { return clock })
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
	}})
	for i := range restjobs.MaxThreadListLimit + 1 {
		if _, _, err := manager.AdmitThreadAs(fmt.Sprintf("counts-cut-%03d", i), "admin", restjobs.Request{Repository: "plan", Task: fmt.Sprintf("task %03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	body := workingBody(t, handler)
	if !body.Counts.Partial || body.Counts.Total != restjobs.MaxThreadListLimit || body.Counts.Running != restjobs.MaxThreadListLimit {
		t.Fatalf("counts = %+v, want %d queued and partial", body.Counts, restjobs.MaxThreadListLimit)
	}
}
