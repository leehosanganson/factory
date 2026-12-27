package restapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// A refused approval names the open branch and the expected one, and the person's second press adds the change anyway.
func TestApproveFolderOnAnotherBranch(t *testing.T) {
	m := newTestManager(t, managerConfig(4, 16, 8))
	created, _, err := m.AdmitThreadAs("folder-ticket", "alice", restjobs.Request{Repository: "site", Task: "change title"})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Thread.ID
	h := newTestHandler(t, m, nil)
	sync := folderSyncRequest{WorkerID: "worker", BootID: "boot", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}
	h.folders.sync(sync)
	c, err := m.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RecordVerificationEvidenceForAttempt(c.Attempt, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "title", Added: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := m.FinishAttempt(c.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	alice := restserver.Principal{ID: "alice", Role: "submitter"}
	approve := func(header string) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+id+"/merge", nil)
		if header != "" {
			req.Header.Set("Factory-Open-Branch", header)
		}
		h.ServeAsDashboardSubmitter(res, req, alice)
		if res.Code != 202 {
			t.Fatalf("approve: %d %s", res.Code, res.Body)
		}
	}
	approve("")
	actions := h.folders.sync(sync).Actions
	if len(actions) != 1 || actions[0].AnyBranch {
		t.Fatalf("first press: %+v", actions)
	}
	sync.Results = []folderResultDTO{{ID: actions[0].ID, Message: "The branch other is open, but this change started from main."}}
	h.folders.sync(sync)
	body := teammateGet(t, h, "/v1/threads/"+id, alice).Body.String()
	if !strings.Contains(body, `"other_branch":{"open":"other","expected":"main"}`) || strings.Contains(body, "approval_error") {
		t.Fatal(body)
	}
	approve("ok")
	sync.Results = nil
	actions = h.folders.sync(sync).Actions
	if len(actions) != 1 || !actions[0].AnyBranch {
		t.Fatalf("second press: %+v", actions)
	}
}
