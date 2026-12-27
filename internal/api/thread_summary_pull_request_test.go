package restapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// A Thread listing shows the owner the pull request of a succeeded Job, and no one else.
func TestThreadListingPullRequestIsOwnerOnly(t *testing.T) {
	const link = "https://github.com/example/widget/pull/21"
	manager := newTestManager(t, managerConfig(4, 8, 8))
	created, _, err := manager.AdmitThreadAs("listing-pr", "alice", restjobs.Request{Repository: "widget", Task: "alice task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordProviderOutcomeForAttempt(claim.Attempt, restjobs.ProviderOutcome{
		Provider: "github", Repository: "example/widget", Number: 21, URL: link, Branch: "factory/branch", Commit: "abc123", State: "open",
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	page, err := manager.ListThreads(context.Background(), 0, 0, 10)
	if err != nil {
		t.Fatal(err)
	}

	ownerRows := (&Handler{}).projectDashboardThreadSummaries(page.Threads, "alice")
	owner, err := json.Marshal(ownerRows)
	if err != nil {
		t.Fatal(err)
	}
	if len(ownerRows) != 1 || ownerRows[0].ID != created.Thread.ID {
		t.Fatalf("listing returned %s, want only Thread %q", owner, created.Thread.ID)
	}
	if !strings.Contains(string(owner), `"pull_request":{"url":"`+link+`","number":21}`) {
		t.Errorf("owner's Thread listing has no pull request: %s", owner)
	}

	for _, viewer := range []string{"", "bob"} {
		body, err := json.Marshal((&Handler{}).projectDashboardThreadSummaries(page.Threads, viewer))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "pull_request") || strings.Contains(string(body), link) {
			t.Errorf("viewer %q saw the pull request in a Thread listing: %s", viewer, body)
		}
	}

	if len(page.Threads) != 1 || page.Threads[0].PullRequest == nil {
		t.Fatalf("listing summary lacks the pull request, so the teammate check would prove nothing: %+v", page.Threads)
	}
	for _, viewer := range []string{"alice", "bob"} {
		body, err := json.Marshal((&Handler{}).projectTeammateThreadRow(page.Threads[0], viewer, ""))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "pull_request") || strings.Contains(string(body), link) {
			t.Errorf("teammate listing row for viewer %q carries the pull request: %s", viewer, body)
		}
	}
}
