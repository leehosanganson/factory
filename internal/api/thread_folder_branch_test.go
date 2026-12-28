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
	approve := func(header string, want int) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/threads/"+id+"/merge", nil)
		if header != "" {
			req.Header.Set("Factory-Open-Branch", header)
		}
		h.ServeAsDashboardSubmitter(res, req, alice)
		if res.Code != want {
			t.Fatalf("approve: %d %s", res.Code, res.Body)
		}
	}
	approve("other", 409)
	approve("", 202)
	if actions := h.folders.sync(sync).Actions; len(actions) != 0 {
		t.Fatal("old Worker received approval")
	}
	if body := teammateGet(t, h, "/v1/threads/"+id, alice).Body.String(); !strings.Contains(body, "Update") {
		t.Fatal(body)
	}
	sync.BranchChecks = true
	approve("", 202)
	actions := h.folders.sync(sync).Actions
	if len(actions) != 1 || actions[0].ConfirmedBranch != "" {
		t.Fatalf("first press: %+v", actions)
	}
	sync.Results = []folderResultDTO{{ID: actions[0].ID, Message: "Not applied.", Mismatch: &FolderOtherBranch{Open: "other", Expected: "main"}}}
	h.folders.sync(sync)
	body := teammateGet(t, h, "/v1/threads/"+id, alice).Body.String()
	if !strings.Contains(body, `"other_branch":{"open":"other","expected":"main"}`) || strings.Contains(body, "approval_error") {
		t.Fatal(body)
	}
	approve("never-shown", 409)
	approve("other", 202)
	sync.Results = nil
	actions = h.folders.sync(sync).Actions
	if len(actions) != 1 || actions[0].ConfirmedBranch != "other" {
		t.Fatalf("second press: %+v", actions)
	}
	sync.Results = []folderResultDTO{{ID: actions[0].ID, Message: "Not applied.", Mismatch: &FolderOtherBranch{Open: "third", Expected: "main"}}}
	h.folders.sync(sync)
	if _, _, _, err := m.AdmitThreadJobAs(id, "again", "alice", restjobs.Request{Repository: "site", Task: "Explain"}); err != nil {
		t.Fatal(err)
	}
	next, err := m.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.FinishAttempt(next.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	body = teammateGet(t, h, "/v1/threads/"+id, alice).Body.String()
	if strings.Contains(body, "other_branch") || strings.Contains(body, "approval_error") {
		t.Error("previous refusal still shown")
	}
	approve("third", 409)
	approve("", 202)
	sync.Results = nil
	actions = h.folders.sync(sync).Actions
	if len(actions) != 1 || actions[0].ConfirmedBranch != "" {
		t.Fatal("expected fresh check")
	}
	sync.Results = []folderResultDTO{{ID: actions[0].ID, Message: "Not applied.", Mismatch: &FolderOtherBranch{Open: "topic/新"}}}
	h.folders.sync(sync)
	body = teammateGet(t, h, "/v1/threads/"+id, alice).Body.String()
	if !strings.Contains(body, `"other_branch":{"open":"topic/新","expected":""}`) {
		t.Fatal("missing open branch")
	}
	approve("topic%2F%E6%96%B0", 202)
}
