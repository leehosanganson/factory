package restapi

import (
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// TestAlertLinksOpenTheNotebookReviewForTheOperatorOnly checks the link a finished notebook hand-off
// alert carries. It points at the review for the operator, and at the Factory front page otherwise.
func TestAlertLinksOpenTheNotebookReviewForTheOperatorOnly(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
		{Name: "widget", State: "ready", Kind: "project"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)
	const link = "https://factory.example/ui/"

	notebookThread, _, err := manager.AdmitThreadAs("alert-notebook", "admin", restjobs.Request{Repository: "plan", Task: "Plan the bathroom\nwith tiles"})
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
	projectThread, _, err := manager.AdmitThreadAs("alert-project", "admin", restjobs.Request{Repository: "widget", Task: "Fix footer"})
	if err != nil {
		t.Fatal(err)
	}
	projectClaim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(projectClaim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}

	review := handler.alertForThread("admin", notebookThread.Thread.ID, link, false, true)
	wantLink := link + "#notebook/plan/result/" + claim.Job.ID
	if review.Link != wantLink {
		t.Errorf("notebook alert link = %q, want %q", review.Link, wantLink)
	}
	if review.Title != `"Plan the bathroom" is ready for review` || strings.Contains(review.Body, "tiles") {
		t.Errorf("notebook alert = %+v, want the review wording without the request's second line", review)
	}

	question := handler.alertForThread("admin", notebookThread.Thread.ID, link, true, true)
	if question.Link != link || question.Title != `"Plan the bathroom" needs your answer` {
		t.Errorf("question alert = %+v, want the front page link and the existing question wording", question)
	}

	if other := handler.alertForThread("alice", notebookThread.Thread.ID, link, false, true); other.Link != link {
		t.Errorf("another person's alert link = %q, want %q", other.Link, link)
	}

	if project := handler.alertForThread("admin", projectThread.Thread.ID, link, false, true); project.Link != link {
		t.Errorf("project alert link = %q, want %q", project.Link, link)
	}

	unnamed := handler.alertForThread("admin", notebookThread.Thread.ID, link, false, false)
	if unnamed.Title != "A request is finished" || unnamed.Link != link || strings.Contains(unnamed.Title+unnamed.Body+unnamed.Link, "plan") || strings.Contains(unnamed.Title+unnamed.Body, "bathroom") {
		t.Fatalf("an unnamed alert named the request or notebook: %+v", unnamed)
	}
	if quiet := handler.alertForThread("admin", notebookThread.Thread.ID, "", false, true); quiet.Link != "" {
		t.Errorf("alert without a link = %q, want none", quiet.Link)
	}
}
