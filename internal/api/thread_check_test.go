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
	finishNextWithEvidence(t, manager, evidence)
}

func finishNextWithEvidence(t *testing.T, manager *restjobs.LocalManager, evidence restjobs.VerificationEvidence) {
	t.Helper()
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

func TestThreadCheckKeepsFailureOnBoardAndTicketAfterUnchangedReply(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	finishThreadWithEvidence(t, manager, "alice", "change", restjobs.VerificationEvidence{
		Changes: []restjobs.ChangedFile{{Path: "main.go", Added: 1}},
		Checks:  []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationFailed}},
	})
	page, err := manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("listing = %+v, %v", page.Threads, err)
	}
	id := page.Threads[0].ID
	if _, _, _, err := manager.AdmitThreadJobAs(id, "explain", "alice", restjobs.Request{Repository: "widget", Task: "Explain the failure"}); err != nil {
		t.Fatal(err)
	}
	const skipped = "No project files changed. Checks skipped."
	finishNextWithEvidence(t, manager, restjobs.VerificationEvidence{Reply: "The test failed.", Limitations: []string{skipped}})
	page, err = manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 || page.Threads[0].Check != restjobs.ThreadCheckFailed {
		t.Fatalf("Board lost the failed check: %+v, %v", page.Threads, err)
	}
	snapshot, err := manager.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	handler := &Handler{}
	owner := handler.projectDashboardThread(snapshot, "alice")
	teammate := handler.projectTeammateThreadDetail(snapshot, "bob")
	if owner.Check != restjobs.ThreadCheckFailed || teammate.Thread.Check != restjobs.ThreadCheckFailed {
		t.Fatalf("ticket checks: owner %q, teammate %q", owner.Check, teammate.Thread.Check)
	}
	change, reply := teammate.Jobs[0].Verification, teammate.Jobs[1].Verification
	if change == nil || len(change.Checks) != 1 || change.Checks[0].Outcome != restjobs.VerificationFailed || len(change.Limitations) != 0 {
		t.Fatalf("change verification = %+v", change)
	}
	if reply == nil || len(reply.Checks) != 0 || len(reply.Limitations) != 1 || reply.Limitations[0] != skipped {
		t.Fatalf("reply verification = %+v", reply)
	}
}

// A finished Thread's board check state reaches its owner and every teammate, and
// carries no check details. A clean pass carries "passed" with the number of checks;
// a deliberate choice carries nothing.
func TestThreadListingCarriesCheckWarningWithoutCheckDetails(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	finishThreadWithEvidence(t, manager, "alice", "unchecked", restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationNoProjectChecksFound}})
	finishThreadWithEvidence(t, manager, "alice", "failed", restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationFailed, Detail: "a private detail", Description: "go test ./secret"}}})
	finishThreadWithEvidence(t, manager, "alice", "clean", restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed}}})
	finishThreadWithEvidence(t, manager, "alice", "chosen", restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationChecksChosenNone}})
	finishThreadWithEvidence(t, manager, "alice", "three", restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed}, {Name: "lint", Outcome: restjobs.VerificationPassed}, {Name: "vet", Outcome: restjobs.VerificationPassed, Description: "go vet ./secret"}}})
	page, err := manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]string{}
	for _, thread := range page.Threads {
		checks[thread.Title] = thread.Check
	}
	if len(checks) != 5 {
		t.Fatalf("listing has %d Threads, want 5: %+v", len(checks), page.Threads)
	}

	ownerBody, err := json.Marshal((&Handler{}).projectDashboardThreadSummaries(page.Threads, "alice"))
	if err != nil {
		t.Fatal(err)
	}
	var owner []struct {
		Title      string `json:"title"`
		Check      string `json:"check"`
		CheckCount int    `json:"check_count"`
	}
	if err := json.Unmarshal(ownerBody, &owner); err != nil {
		t.Fatal(err)
	}
	type checkState struct {
		check string
		count int
	}
	got := map[string]checkState{}
	for _, row := range owner {
		got[row.Title] = checkState{row.Check, row.CheckCount}
	}
	want := map[string]checkState{"unchecked task": {restjobs.ThreadCheckNotChecked, 0}, "failed task": {restjobs.ThreadCheckFailed, 0}, "clean task": {restjobs.ThreadCheckPassed, 1}, "three task": {restjobs.ThreadCheckPassed, 3}, "chosen task": {"", 0}}
	for title, check := range want {
		if got[title] != check {
			t.Errorf("owner listing check for %q = %+v, want %+v: %s", title, got[title], check, ownerBody)
		}
	}
	if strings.Count(string(ownerBody), `"check_count"`) != 2 {
		t.Errorf("owner listing names a check count outside a clean pass: %s", ownerBody)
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
	if !strings.Contains(body, `"check":"not_checked"`) || !strings.Contains(body, `"check":"check_failed"`) || !strings.Contains(body, `"check":"passed","check_count":3`) {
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
	if got := handler.projectDashboardThread(snapshot, "alice").Check; got != restjobs.ThreadCheckNotChecked {
		t.Errorf("owner detail check = %q, want %q", got, restjobs.ThreadCheckNotChecked)
	}
	if got := handler.projectTeammateThreadDetail(snapshot, "bob").Thread.Check; got != restjobs.ThreadCheckNotChecked {
		t.Errorf("teammate detail check = %q, want %q", got, restjobs.ThreadCheckNotChecked)
	}
}

// A Thread detail read names a clean pass and its number of checks, like the listing.
func TestThreadDetailCarriesPassedCheck(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	finishThreadWithEvidence(t, manager, "alice", "clean", restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed}, {Name: "lint", Outcome: restjobs.VerificationPassed}}})
	page, err := manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("listing = %+v, %v", page.Threads, err)
	}
	snapshot, err := manager.GetThread(page.Threads[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	handler := &Handler{}
	want := threadCheckFields{Check: restjobs.ThreadCheckPassed, CheckCount: 2}
	if got := handler.projectDashboardThread(snapshot, "alice").threadCheckFields; got != want {
		t.Errorf("owner detail check = %+v, want %+v", got, want)
	}
	if got := handler.projectTeammateThreadDetail(snapshot, "bob").Thread.threadCheckFields; got != want {
		t.Errorf("teammate detail check = %+v, want %+v", got, want)
	}
}
