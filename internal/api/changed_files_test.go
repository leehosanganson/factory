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

func TestRemoteWorkerFinishPersistsChangedFiles(t *testing.T) {
	store := &remoteWorkerStoreFake{}
	handler := newRemoteWorkerHandler(t, store)
	changes := []restjobs.ChangedFile{{Path: "docs/new file.md", Added: 4}, {Path: "logo.png", Binary: true}}
	post := func(evidence remoteEvidenceDTO, want int) {
		t.Helper()
		body, err := json.Marshal(remoteFinishRequest{
			remoteAttemptRequest: remoteAttemptRequest{Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
			Status:               restjobs.StatusFailed,
			Evidence:             &evidence,
		})
		if err != nil {
			t.Fatal(err)
		}
		if response := remoteRequest(handler, "/v1/worker/attempts/"+remoteTestJobID+"/finish", string(body), remoteTestSecret); response.Code != want {
			t.Fatalf("finish status=%d, want %d: %s", response.Code, want, response.Body.String())
		}
	}
	base := remoteEvidenceDTO{Checks: []remoteVerificationCheckDTO{}, Limitations: []string{}}
	good := base
	good.Changes = changes
	post(good, http.StatusOK)
	if len(store.finishEvidence.Changes) != 2 || store.finishEvidence.Changes[0] != changes[0] || !store.finishEvidence.Changes[1].Binary {
		t.Fatalf("changes not persisted to store: %+v", store.finishEvidence.Changes)
	}
	for name, evidence := range map[string]remoteEvidenceDTO{
		"absolute path":   {Changes: []restjobs.ChangedFile{{Path: "/etc/passwd", Added: 1}}},
		"parent segment":  {Changes: []restjobs.ChangedFile{{Path: "../x", Added: 1}}},
		"truncated short": {Changes: changes, ChangesTruncated: true},
		"binary counts":   {Changes: []restjobs.ChangedFile{{Path: "a.bin", Added: 1, Binary: true}}},
	} {
		evidence.Checks, evidence.Limitations = []remoteVerificationCheckDTO{}, []string{}
		post(evidence, http.StatusBadRequest)
		if store.finishCalls != 1 {
			t.Fatalf("%s reached the store", name)
		}
	}
}

func TestDashboardChangedFilesAreOwnerOnly(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	owned, _, err := manager.AdmitThreadAs("changes-owner", "alice", restjobs.Request{Repository: "widget", Task: "alice task"})
	if err != nil {
		t.Fatal(err)
	}
	job, err := manager.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	evidence := restjobs.VerificationEvidence{Reply: "alice reply", Changes: []restjobs.ChangedFile{{Path: "changed-by-agent.txt", Added: 3}}, ChangesTruncated: false}
	if err := manager.RecordVerificationEvidence(job.ID, evidence); err != nil {
		t.Fatal(err)
	}
	// Succeeded, so the owner projection carries the reply as well as the changes.
	if err := manager.Finish(job.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)
	handler.config.DashboardOperatorID = "admin"

	for _, tc := range []struct {
		name string
		id   string
		want int
	}{{"owner", "alice", http.StatusOK}, {"same-project teammate", "bob", http.StatusOK}} {
		res := httptest.NewRecorder()
		handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+owned.Thread.ID, nil), restserver.Principal{ID: tc.id, Role: "submitter"})
		body := res.Body.String()
		if res.Code != tc.want {
			t.Fatalf("%s status=%d body=%s", tc.name, res.Code, body)
		}
		// A same-project teammate sees What changed; the reply stays with the owner.
		if !strings.Contains(body, "changed-by-agent.txt") || strings.Contains(body, "alice reply") != (tc.id == "alice") {
			t.Errorf("%s changed-file or reply visibility is wrong: %s", tc.name, body)
		}
	}

	operatorRes := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(operatorRes, httptest.NewRequest(http.MethodGet, "/v1/threads/"+owned.Thread.ID, nil))
	if strings.Contains(operatorRes.Body.String(), "changed-by-agent.txt") {
		t.Errorf("operator saw another principal's changed files: %s", operatorRes.Body.String())
	}

	snapshot, err := manager.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "changed-by-agent.txt") {
		t.Errorf("public snapshot exposed changed files: %s", raw)
	}
}
