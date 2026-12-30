package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestLocalNotebookAPIHandOff(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			handler := sourcesTestHandler(t)
			if backend == "sqlite" {
				handler.manager = openRunNowStore(t)
			}
			response := principalRequest(handler, http.MethodPost, "/v1/threads", `{"repository":"plan","task":"Draft"}`, namedPrincipalToken("admin"))
			if response.Code != http.StatusAccepted {
				t.Fatalf("hand-off: %d %s", response.Code, response.Body.String())
			}
			claim, err := handler.manager.ClaimNextAttempt()
			if err != nil || claim.Job.Request.Repository != "plan" || claim.Job.Request.Task != "Draft" {
				t.Fatalf("local claim: %+v, %v", claim.Job.Request, err)
			}
		})
	}
}

// finishFollowupFirst runs the first hand-off of a notebook Thread, records whether it made changes, and
// admits a follow-up. It returns the follow-up's claim.
func finishFollowupFirst(t *testing.T, manager *restjobs.LocalManager, key string, changes []restjobs.ChangedFile) (restjobs.AttemptClaim, restjobs.AttemptClaim) {
	t.Helper()
	thread, _, err := manager.AdmitThreadAs(key, "admin", restjobs.Request{Repository: "plan", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordVerificationEvidenceForAttempt(first.Attempt, restjobs.VerificationEvidence{Changes: changes}); err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(first.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	_, follow, _, err := manager.AdmitThreadJobAs(thread.Thread.ID, key+"-more", "admin", restjobs.Request{Repository: "plan", Task: "more"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if claim.Job.ID != follow.ID {
		t.Fatalf("claimed %s, want the follow-up %s", claim.Job.ID, follow.ID)
	}
	// The Controller's durable claim carries the Thread position; the in-memory claim does not.
	claim.ThreadID, claim.ThreadPosition, claim.PriorWork = thread.Thread.ID, 2, true
	return claim, first
}

func TestNotebookFollowupClaimNamesTheEarlierJobWhenItMadeChanges(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	manager := handler.manager.(*restjobs.LocalManager)

	claim, first := finishFollowupFirst(t, manager, "followup-changed", []restjobs.ChangedFile{{Path: "pages/a.md", Added: 1}})
	followup, err := handler.notebookFollowupFor(claim)
	if err != nil {
		t.Fatal(err)
	}
	if followup == nil || followup.Previous != first.Job.ID {
		t.Fatalf("follow-up = %+v, want previous %s", followup, first.Job.ID)
	}
}

func TestNotebookFollowupClaimNamesNothingWhenTheEarlierJobMadeNoChanges(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	manager := handler.manager.(*restjobs.LocalManager)

	claim, _ := finishFollowupFirst(t, manager, "followup-quiet", nil)
	followup, err := handler.notebookFollowupFor(claim)
	if err != nil {
		t.Fatal(err)
	}
	if followup != nil {
		t.Fatalf("follow-up = %+v, want none", followup)
	}
}

// completeThreadJob admits one job to a Thread (or starts the Thread when threadID is empty), runs it to
// success with the given changes, and returns the finished claim and the Thread ID.
func completeThreadJob(t *testing.T, manager *restjobs.LocalManager, key, threadID, repo string, changes []restjobs.ChangedFile) (restjobs.AttemptClaim, string) {
	t.Helper()
	request := restjobs.Request{Repository: repo, Task: key}
	if threadID == "" {
		thread, _, err := manager.AdmitThreadAs(key, "admin", request)
		if err != nil {
			t.Fatal(err)
		}
		threadID = thread.Thread.ID
	} else if _, _, _, err := manager.AdmitThreadJobAs(threadID, key, "admin", request); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if changes != nil {
		if err := manager.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{Changes: changes}); err != nil {
			t.Fatal(err)
		}
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	return claim, threadID
}

// admitFollowupClaim admits a follow-up to a Thread and claims it, with the Thread position the Controller's durable claim carries.
func admitFollowupClaim(t *testing.T, manager *restjobs.LocalManager, key, threadID, repo string, position int) restjobs.AttemptClaim {
	t.Helper()
	if _, _, _, err := manager.AdmitThreadJobAs(threadID, key, "admin", restjobs.Request{Repository: repo, Task: key}); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	claim.ThreadID, claim.ThreadPosition, claim.PriorWork = threadID, position, true
	return claim
}

// The follow-up builds on the most recent earlier job with changes, passing over a quiet hand-off in between.
func TestNotebookFollowupClaimWalksBackPastAQuietHandOff(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	manager := handler.manager.(*restjobs.LocalManager)

	changed, threadID := completeThreadJob(t, manager, "walk-changed", "", "plan", []restjobs.ChangedFile{{Path: "pages/a.md", Added: 1}})
	_, threadID = completeThreadJob(t, manager, "walk-quiet", threadID, "plan", nil)
	claim := admitFollowupClaim(t, manager, "walk-follow", threadID, "plan", 3)
	followup, err := handler.notebookFollowupFor(claim)
	if err != nil {
		t.Fatal(err)
	}
	if followup == nil || followup.Previous != changed.Job.ID {
		t.Fatalf("follow-up = %+v, want the earlier change %s past the quiet hand-off", followup, changed.Job.ID)
	}
}

// A job for another repository is never the earlier change a notebook follow-up builds on.
func TestNotebookFollowupClaimIgnoresAnEarlierJobForAnotherRepository(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	manager := handler.manager.(*restjobs.LocalManager)

	_, threadID := completeThreadJob(t, manager, "repo-other", "", "widget", []restjobs.ChangedFile{{Path: "src/x.go", Added: 1}})
	_, threadID = completeThreadJob(t, manager, "repo-quiet", threadID, "plan", nil)
	claim := admitFollowupClaim(t, manager, "repo-follow", threadID, "plan", 3)
	followup, err := handler.notebookFollowupFor(claim)
	if err != nil {
		t.Fatal(err)
	}
	if followup != nil {
		t.Fatalf("follow-up = %+v, want none: the only change is for another repository", followup)
	}
}

// The claim JSON the Worker reads carries notebook_followup for a follow-up in a notebook Thread.
func TestNotebookFollowupAppearsInTheClaimJSON(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)

	first, threadID := completeThreadJob(t, manager, "claim-json", "", "plan", []restjobs.ChangedFile{{Path: "pages/a.md", Added: 1}})
	claim := admitFollowupClaim(t, manager, "claim-json-follow", threadID, "plan", 2)
	claim.Attempt.WorkerID, claim.Attempt.BootID = "worker-one", "boot-one"
	claim.Attempt.Generation, claim.Attempt.OwnerToken = 1, strings.Repeat("a", 64)
	store := &followupClaimStore{claim: claim}
	handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}
	handler.config.RepositoryAliases = map[string]struct{}{"widget": {}}
	handler.config.MaxTaskBytes = 4096
	body := `{"claim_id":"claim-json","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true,"folder_projects":true}`
	req := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.remoteClaim(response, req, store)
	if response.Code != http.StatusOK {
		t.Fatalf("claim status = %d body = %s", response.Code, response.Body.String())
	}
	var got struct {
		NotebookFollowup *remoteNotebookFollowupDTO `json:"notebook_followup"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.NotebookFollowup == nil || got.NotebookFollowup.Previous != first.Job.ID {
		t.Fatalf("claim notebook_followup = %+v, want previous %s", got.NotebookFollowup, first.Job.ID)
	}
	for _, files := range []bool{true, false} {
		store.claim.Review = &restjobs.StepReview{Files: files}
		req = httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Factory-Ticket-Steps", "1")
		response = httptest.NewRecorder()
		handler.remoteClaim(response, req, store)
		got.NotebookFollowup = nil
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil {
			t.Fatalf("check claim: %d", response.Code)
		}
		if (got.NotebookFollowup != nil) != files || files && got.NotebookFollowup.Previous != first.Job.ID {
			t.Fatalf("check files=%t: got %+v", files, got.NotebookFollowup)
		}
	}
}

// followupClaimStore hands back one fixed claim for any worker and claim IDs.
type followupClaimStore struct {
	remoteWorkerStoreFake
	claim restjobs.AttemptClaim
}

func (s *followupClaimStore) ClaimRemoteAttempt(context.Context, string, string, string, []string, bool) (restjobs.AttemptClaim, error) {
	return s.claim, nil
}

func (s *followupClaimStore) ClaimRemoteAttemptWithHarness(context.Context, string, string, string, []string, bool, []string, []restjobs.HarnessSelection) (restjobs.AttemptClaim, error) {
	return s.claim, nil
}
