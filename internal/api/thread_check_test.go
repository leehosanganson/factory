package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// finishThreadWithEvidence admits a Thread for owner, records evidence on its only Job, and finishes it.
func finishThreadWithEvidence(t *testing.T, manager *restjobs.LocalManager, owner, key string, evidence restjobs.VerificationEvidence) {
	t.Helper()
	if _, _, err := manager.AdmitThreadAs(key, owner, restjobs.Request{Repository: "widget", Task: key + " task"}); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
}

// A finished Thread's board warning reaches its owner and every teammate, and
// carries no check details. Clean results and deliberate choices carry no warning.
func TestThreadListingCarriesCheckWarningWithoutCheckDetails(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	finishThreadWithEvidence(t, manager, "alice", "unchecked", restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationNoProjectChecksFound}})
	finishThreadWithEvidence(t, manager, "alice", "failed", restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationFailed, Detail: "a private detail", Description: "go test ./secret"}}})
	finishThreadWithEvidence(t, manager, "alice", "clean", restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed}}})
	finishThreadWithEvidence(t, manager, "alice", "chosen", restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationChecksChosenNone}})
	page, err := manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]string{}
	for _, thread := range page.Threads {
		checks[thread.Title] = thread.Check
	}
	if len(checks) != 4 {
		t.Fatalf("listing has %d Threads, want 4: %+v", len(checks), page.Threads)
	}

	ownerBody, err := json.Marshal((&Handler{}).projectDashboardThreadSummaries(page.Threads, "alice"))
	if err != nil {
		t.Fatal(err)
	}
	var owner []struct {
		Title string `json:"title"`
		Check string `json:"check"`
	}
	if err := json.Unmarshal(ownerBody, &owner); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range owner {
		got[row.Title] = row.Check
	}
	want := map[string]string{"unchecked task": restjobs.ThreadCheckNotChecked, "failed task": restjobs.ThreadCheckFailed, "clean task": "", "chosen task": ""}
	for title, check := range want {
		if got[title] != check {
			t.Errorf("owner listing check for %q = %q, want %q: %s", title, got[title], check, ownerBody)
		}
	}
	if strings.Contains(string(ownerBody), "secret") || strings.Contains(string(ownerBody), "private detail") || strings.Contains(string(ownerBody), "description") {
		t.Errorf("owner listing carries check details: %s", ownerBody)
	}
	if !strings.Contains(string(ownerBody), `"check":"not_checked"`) || !strings.Contains(string(ownerBody), `"check":"check_failed"`) {
		t.Errorf("owner listing lacks the check field: %s", ownerBody)
	}

	handler := newTestHandler(t, manager, nil)
	res := teammateGet(t, handler, "/v1/threads?scope=project&limit=10", restserver.Principal{ID: "bob", Role: "submitter"})
	if res.Code != http.StatusOK {
		t.Fatalf("teammate list status=%d body=%s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	if !strings.Contains(body, `"check":"not_checked"`) || !strings.Contains(body, `"check":"check_failed"`) {
		t.Errorf("teammate listing lacks the check field: %s", body)
	}
	if strings.Contains(body, "secret") || strings.Contains(body, "private detail") || strings.Contains(body, "description") || strings.Contains(body, "\"checks\"") {
		t.Errorf("teammate listing carries check details: %s", body)
	}
}

// A Thread detail read carries the same warning as the listing, so opening a
// request does not turn its board card back to plain Finished.
func TestThreadDetailCarriesCheckWarning(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	finishThreadWithEvidence(t, manager, "alice", "unchecked", restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationNoProjectChecksFound}})
	page, err := manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("listing = %+v, %v", page.Threads, err)
	}
	snapshot, err := manager.GetThread(page.Threads[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	handler := &Handler{}
	if got := handler.projectDashboardThread(snapshot, "", "alice").Check; got != restjobs.ThreadCheckNotChecked {
		t.Errorf("owner detail check = %q, want %q", got, restjobs.ThreadCheckNotChecked)
	}
	if got := handler.projectTeammateThreadDetail(snapshot, "bob").Thread.Check; got != restjobs.ThreadCheckNotChecked {
		t.Errorf("teammate detail check = %q, want %q", got, restjobs.ThreadCheckNotChecked)
	}
}
