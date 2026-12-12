package restapi

import (
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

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
	claim.ThreadID, claim.ThreadPosition = thread.Thread.ID, 2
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
