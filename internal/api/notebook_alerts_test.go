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
	if review.Title != `"Plan the bathroom" in Home plan is ready for review` || strings.Contains(review.Body, "tiles") {
		t.Errorf("notebook alert = %+v, want the review wording without the request's second line", review)
	}

	question := handler.alertForThread("admin", notebookThread.Thread.ID, link, true, true)
	if question.Link != link || question.Title != `"Plan the bathroom" in Home plan needs your answer` {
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

// TestPhoneAlertsNameTheNotebookForOperatorHandOffs checks that a named alert for the operator's hand-off to a
// ready notebook names the notebook for every outcome. An unnamed alert, another person's alert, and a
// request to a project keep the wording they had before the notebook name was added.
func TestPhoneAlertsNameTheNotebookForOperatorHandOffs(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "House renovation plan"},
		{Name: "widget", State: "ready", Kind: "project"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)
	const link = "https://factory.example/ui/"
	const task = "Price the kitchen tiles\nwith two quotes"

	finish := func(t *testing.T, key, repository, task string, status restjobs.Status) (threadID, jobID string) {
		t.Helper()
		thread, _, err := manager.AdmitThreadAs(key, "admin", restjobs.Request{Repository: repository, Task: task})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := manager.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.FinishAttempt(claim.Attempt, status); err != nil {
			t.Fatal(err)
		}
		return thread.Thread.ID, claim.Job.ID
	}
	const kitchen = `"Price the kitchen tiles" in House renovation plan`
	reviewThread, reviewJob := finish(t, "name-review", "plan", task, restjobs.StatusSucceeded)
	failedThread, _ := finish(t, "name-failed", "plan", task, restjobs.StatusFailed)
	canceledThread, _ := finish(t, "name-canceled", "plan", task, restjobs.StatusCanceled)
	projectThread, _ := finish(t, "name-project", "widget", "Fix footer\nnow", restjobs.StatusSucceeded)

	named := []struct {
		name        string
		thread      string
		link        string
		needsAnswer bool
		wantTitle   string
		wantLink    string
	}{
		{"review", reviewThread, link, false, kitchen + " is ready for review", link + "#notebook/plan/result/" + reviewJob},
		{"needs answer", reviewThread, link, true, kitchen + " needs your answer", link},
		{"failed", failedThread, link, false, kitchen + " stopped with a problem", link},
		{"canceled", canceledThread, link, false, kitchen + " was canceled", link},
		{"finished without a link", reviewThread, "", false, kitchen + " is finished", ""},
	}
	for _, tc := range named {
		t.Run(tc.name, func(t *testing.T) {
			message := handler.alertForThread("admin", tc.thread, tc.link, tc.needsAnswer, true)
			if message.Title != tc.wantTitle || message.Link != tc.wantLink {
				t.Fatalf("alert = %+v, want title %q and link %q", message, tc.wantTitle, tc.wantLink)
			}
		})
	}

	unnamed := handler.alertForThread("admin", reviewThread, link, false, false)
	if unnamed.Title != "A request is finished" || unnamed.Link != link {
		t.Errorf("unnamed alert = %+v, want the unnamed finished wording and the front page link", unnamed)
	}
	if strings.Contains(unnamed.Title+unnamed.Body+unnamed.Link, "House") || strings.Contains(unnamed.Title+unnamed.Body+unnamed.Link, "plan") {
		t.Errorf("unnamed alert named the notebook: %+v", unnamed)
	}

	other := handler.alertForThread("alice", reviewThread, link, false, true)
	if strings.Contains(other.Title+other.Body, "House") || other.Link != link {
		t.Errorf("another person's alert = %+v, want no notebook name and the front page link", other)
	}

	project := handler.alertForThread("admin", projectThread, link, false, true)
	if project.Title != `"Fix footer" is finished` || project.Link != link {
		t.Errorf("project alert = %+v, want the unchanged request wording", project)
	}
}

// TestAlertSubjectKeepsTheNotebookAndTheWholeTitleWithinTheLimit checks that a long request title is
// shortened so the notebook name still shows and the subject stays within maxAlertTitleRunes.
func TestAlertSubjectKeepsTheNotebookAndTheWholeTitleWithinTheLimit(t *testing.T) {
	long := strings.Repeat("request ", 30)
	notebook := strings.Repeat("notebook ", 20)
	subject := alertSubject(long, notebook)
	if got := len([]rune(subject)); got > maxAlertTitleRunes {
		t.Fatalf("subject has %d runes, want at most %d: %q", got, maxAlertTitleRunes, subject)
	}
	if !strings.Contains(subject, " in notebook notebook") {
		t.Fatalf("subject %q does not name the notebook", subject)
	}
	if got := alertSubject("Short", " \t\n"); got != `"Short"` {
		t.Fatalf("blank notebook subject = %q, want the quoted request only", got)
	}
	if alertSubject("Short", "") != `"Short"` {
		t.Fatalf("unnamed subject = %q, want the quoted request only", alertSubject("Short", ""))
	}
}
