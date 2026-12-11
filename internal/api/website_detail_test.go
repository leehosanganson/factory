package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const websiteProblem = "about.html links to images/team.jpg, which is missing"

func TestRemoteWorkerFinishKeepsAWebsiteCheckDetail(t *testing.T) {
	store := &remoteWorkerStoreFake{}
	handler := newRemoteWorkerHandler(t, store)
	evidence := remoteEvidenceDTO{
		Checks:      []remoteVerificationCheckDTO{{Name: restjobs.VerificationCheckWebsite, Outcome: restjobs.VerificationFailed, Detail: websiteProblem}},
		Limitations: []string{},
	}
	body, err := json.Marshal(remoteFinishRequest{
		remoteAttemptRequest: remoteAttemptRequest{Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
		Status:               restjobs.StatusFailed,
		Evidence:             &evidence,
	})
	if err != nil {
		t.Fatal(err)
	}
	if response := remoteRequest(handler, "/v1/worker/attempts/"+remoteTestJobID+"/finish", string(body), remoteTestSecret); response.Code != http.StatusOK {
		t.Fatalf("finish with a website detail status=%d, want 200: %s", response.Code, response.Body.String())
	}
	if len(store.finishEvidence.Checks) != 1 || store.finishEvidence.Checks[0].Detail != websiteProblem {
		t.Fatalf("detail not persisted to the store: %+v", store.finishEvidence.Checks)
	}
}

func TestWebsiteCheckDetailIsReturnedInTheOwnerThreadProjection(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	owned, _, err := manager.AdmitThreadAs("website-owner", "alice", restjobs.Request{Repository: "widget", Task: "alice task"})
	if err != nil {
		t.Fatal(err)
	}
	job, err := manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	evidence := restjobs.VerificationEvidence{
		Checks: []restjobs.VerificationCheck{{Name: restjobs.VerificationCheckWebsite, Outcome: restjobs.VerificationFailed, Detail: websiteProblem}},
	}
	if err := manager.RecordVerificationEvidence(job.ID, evidence); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(job.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+owned.Thread.ID, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), websiteProblem) {
		t.Fatalf("thread projection status=%d, want the website detail: %s", res.Code, res.Body.String())
	}
}
