package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// workingHandOffs reads the Working on list as the dashboard operator, answering the Worker's
// "working" call with the short IDs that still wait for review.
func workingHandOffs(t *testing.T, handler *Handler, waiting ...string) []workingHandOff {
	t.Helper()
	return workingBody(t, handler, waiting...).HandOffs
}

// workingBody reads the whole Working on response, with the list and its counts.
func workingBody(t *testing.T, handler *Handler, waiting ...string) workingResponse {
	t.Helper()
	// The list asks the Worker only after a Worker has synced, so report one before the
	// request starts. Otherwise the request can race ahead and be refused as "no Worker".
	notebookWorkerSync(handler)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/working", "")
	}()
	if waiting != nil {
		call := awaitNotebookCall(t, handler)
		if call.Kind != "working" || call.Notebook != "plan" {
			t.Fatalf("delivered call = %+v", call)
		}
		data, _ := json.Marshal(map[string][]string{"short_ids": waiting})
		notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Message: "Listed.", Data: data})
	}
	response := <-answered
	if response.Code != http.StatusOK {
		t.Fatalf("working status = %d body = %s", response.Code, response.Body.String())
	}
	var body workingResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestWorkingListShowsActiveAndWaitingHandOffsForTheOperator(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)

	// The first hand-off succeeds with changes that no one has settled.
	waitingThread, _, err := manager.AdmitThreadAs("working-waiting", "admin", restjobs.Request{Repository: "plan", Task: "first"})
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
	if _, _, err := manager.AdmitThreadAs("working-queued", "admin", restjobs.Request{Repository: "plan", Task: "second"}); err != nil {
		t.Fatal(err)
	}
	// Another operator's hand-off is not listed.
	if _, _, err := manager.AdmitThreadAs("working-other", "alice", restjobs.Request{Repository: "plan", Task: "theirs"}); err != nil {
		t.Fatal(err)
	}

	items := workingHandOffs(t, handler, claim.Job.ID[:8])
	var waitingSeen, queuedSeen bool
	for _, item := range items {
		if item.Notebook != "plan" {
			t.Fatalf("item = %+v", item)
		}
		switch {
		case item.JobID == claim.Job.ID:
			waitingSeen = item.ChangesWaiting && item.Status == restjobs.StatusSucceeded && item.ThreadID == waitingThread.Thread.ID
		case item.Status == restjobs.StatusQueued:
			queuedSeen = !item.ChangesWaiting
		default:
			t.Fatalf("unexpected hand-off listed: %+v", item)
		}
	}
	if !waitingSeen || !queuedSeen || len(items) != 2 {
		t.Fatalf("items = %+v, want one waiting and one queued hand-off", items)
	}
}

func TestWorkingListIsOperatorOnlyAndGetOnly(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
	}})
	submitter := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(submitter, httptest.NewRequest(http.MethodGet, "/v1/folder/notebooks/working", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if submitter.Code != http.StatusNotFound {
		t.Fatalf("submitter GET working = %d %s, want 404", submitter.Code, submitter.Body.String())
	}
	post := operatorRequest(handler, http.MethodPost, "/v1/folder/notebooks/working", "{}")
	if post.Code == http.StatusOK || strings.Contains(post.Body.String(), `"hand_offs"`) {
		t.Fatalf("POST working = %d %s, want refused", post.Code, post.Body.String())
	}
	if empty := workingHandOffs(t, handler); len(empty) != 0 {
		t.Fatalf("empty list = %+v", empty)
	}
}

// A notebook whose call fails leaves out only its own waiting changes. The list still answers 200 and keeps
// the queued hand-offs of every notebook, and the other notebook's waiting change.
func TestWorkingListSurvivesOneNotebookCallFailing(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
		{Name: "garden", State: "ready", Versioned: true, Kind: "notebook", Title: "Garden"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)

	// Both first hand-offs finish before any queued follow-up is admitted, because a claim takes the oldest queued job.
	planDone, planThread := completeThreadJob(t, manager, "fail-plan-done", "", "plan", []restjobs.ChangedFile{{Path: "pages/a.md", Added: 1}})
	gardenDone, gardenThread := completeThreadJob(t, manager, "fail-garden-done", "", "garden", []restjobs.ChangedFile{{Path: "pages/g.md", Added: 1}})
	if _, _, _, err := manager.AdmitThreadJobAs(planThread, "fail-plan-queued", "admin", restjobs.Request{Repository: "plan", Task: "more"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := manager.AdmitThreadJobAs(gardenThread, "fail-garden-queued", "admin", restjobs.Request{Repository: "garden", Task: "more"}); err != nil {
		t.Fatal(err)
	}

	notebookWorkerSync(handler)
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/working", "")
	}()
	// Each notebook is asked once. The plan call fails; the garden call says its change is waiting.
	for range 2 {
		call := awaitNotebookCall(t, handler)
		switch call.Kind {
		case "working":
		default:
			t.Fatalf("delivered call = %+v", call)
		}
		if call.Notebook == "plan" {
			notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: false, Code: "notebook_failed", Message: "The notebook did not answer."})
			continue
		}
		data, _ := json.Marshal(map[string][]string{"short_ids": {gardenDone.Job.ID[:8]}})
		notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Message: "Listed.", Data: data})
	}
	response := <-answered
	if response.Code != http.StatusOK {
		t.Fatalf("working status = %d body = %s", response.Code, response.Body.String())
	}
	var body struct {
		HandOffs []workingHandOff `json:"hand_offs"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	seen := map[string]workingHandOff{}
	for _, item := range body.HandOffs {
		seen[item.JobID] = item
	}
	if _, ok := seen[planDone.Job.ID]; ok {
		t.Fatalf("the failed notebook's waiting change is listed: %+v", body.HandOffs)
	}
	if item := seen[gardenDone.Job.ID]; !item.ChangesWaiting || item.Notebook != "garden" {
		t.Fatalf("garden's waiting change = %+v, want listed as waiting", item)
	}
	if len(body.HandOffs) != 3 {
		t.Fatalf("items = %+v, want the plan queued job, the garden waiting change and the garden queued job", body.HandOffs)
	}
	for _, item := range body.HandOffs {
		if item.Status == restjobs.StatusQueued && item.ChangesWaiting {
			t.Fatalf("queued hand-off marked as waiting: %+v", item)
		}
	}
}

// The Working on list reads every page of the operator's Threads, so a hand-off in a Thread past the first
// page is still listed. The oldest Thread is the last one on the list's final page.
func TestWorkingListReadsEveryThreadPage(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	manager := newTestManager(t, restjobs.Config{QueueCapacity: 128, MaxConcurrentJobs: 1, MaxRecords: 256, MaxEventsPerJob: 10, MaxTaskBytes: 128})
	handler := newPrincipalTestHandler(t, manager, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true})
	handler.config.DashboardOperatorID = "admin"
	handler.notebooks = newNotebookRegistry(func() time.Time { return clock })
	handler.folders = newFolderRegistry(func() time.Time { return clock })
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	for i := range restjobs.MaxThreadListLimit + 1 {
		if _, _, err := manager.AdmitThreadAs(fmt.Sprintf("paged-%03d", i), "admin", restjobs.Request{Repository: "plan", Task: fmt.Sprintf("task %03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/working", "")
	if response.Code != http.StatusOK {
		t.Fatalf("working status = %d body = %s", response.Code, response.Body.String())
	}
	var body struct {
		HandOffs []workingHandOff `json:"hand_offs"`
		More     bool             `json:"more"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.HandOffs) != restjobs.MaxThreadListLimit+1 || body.More {
		t.Fatalf("hand-offs = %d more = %t, want %d and false", len(body.HandOffs), body.More, restjobs.MaxThreadListLimit+1)
	}
	oldest := body.HandOffs[len(body.HandOffs)-1]
	if oldest.Request != "task 000" || oldest.Status != restjobs.StatusQueued {
		t.Fatalf("oldest hand-off = %+v, want the first queued task", oldest)
	}
}

// A list that reads only the first Thread pages says so with more, and leaves out the Threads beyond them.
func TestWorkingListReportsMoreWhenThreadPagesAreCut(t *testing.T) {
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
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	for i := range restjobs.MaxThreadListLimit + 1 {
		if _, _, err := manager.AdmitThreadAs(fmt.Sprintf("cut-%03d", i), "admin", restjobs.Request{Repository: "plan", Task: fmt.Sprintf("task %03d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/working", "")
	if response.Code != http.StatusOK {
		t.Fatalf("working status = %d body = %s", response.Code, response.Body.String())
	}
	var body struct {
		HandOffs []workingHandOff `json:"hand_offs"`
		More     bool             `json:"more"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.More || len(body.HandOffs) != restjobs.MaxThreadListLimit {
		t.Fatalf("hand-offs = %d more = %t, want %d and true", len(body.HandOffs), body.More, restjobs.MaxThreadListLimit)
	}
	for _, item := range body.HandOffs {
		if item.Request == "task 000" {
			t.Fatalf("oldest Thread beyond the cut pages is listed: %+v", item)
		}
	}
}
