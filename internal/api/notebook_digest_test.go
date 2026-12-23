package restapi

import (
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// digestFindItem returns the item with the given ID from one digest group, or fails the test.
func digestFindItem(t *testing.T, items []digestItem, id string) digestItem {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("digest has no item %s in %+v", id, items)
	return digestItem{}
}

func TestDigestShowsNotebookHandOffsWithReviewStateOnlyToTheSender(t *testing.T) {
	window := digestTestWindow(t)
	inWeek := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	completed := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	const waitingJob = "abcdef12-0000-4000-8000-000000000001"
	const keptJob = "99999999-0000-4000-8000-000000000002"
	summaries := []restjobs.ThreadSummary{
		{ID: "nb-waiting", Status: restjobs.ThreadStatusDone, Submitter: "admin", Repository: "plan", Title: "Plan the bathroom", CreatedAt: inWeek, UpdatedAt: inWeek, CompletedAt: &completed},
		{ID: "nb-kept", Status: restjobs.ThreadStatusDone, Submitter: "admin", Repository: "plan", Title: "Plan the garden", CreatedAt: inWeek, UpdatedAt: inWeek, CompletedAt: &completed},
		{ID: "nb-answer", Status: restjobs.ThreadStatusNeedsAnswer, Submitter: "admin", Repository: "plan", Title: "Which room?", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "nb-working", Status: restjobs.ThreadStatusInProgress, Submitter: "admin", Repository: "plan", Title: "Draft the hall", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "project", Status: restjobs.ThreadStatusDone, Submitter: "admin", Repository: "widget", Title: "Fix footer", CreatedAt: inWeek, UpdatedAt: inWeek, CompletedAt: &completed},
		{ID: "alice-thread", Status: restjobs.ThreadStatusDone, Submitter: "alice", Repository: "plan", Title: "Alice's plan", CreatedAt: inWeek, UpdatedAt: inWeek, CompletedAt: &completed},
	}
	jobs := map[string][]restjobs.Snapshot{
		"nb-waiting":   {{ID: waitingJob, Submitter: "admin", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "plan"}}},
		"nb-kept":      {{ID: keptJob, Submitter: "admin", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "plan"}}},
		"project":      {{ID: "widget-job", Submitter: "admin", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "widget"}}},
		"alice-thread": {{ID: "alice-job", Submitter: "alice", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "plan"}}},
	}
	notebooks := &digestNotebooks{Names: []string{"plan"}, Waiting: map[string]map[string]bool{"plan": {"abcdef12": true}}}

	operator, err := buildDigest(restserver.Principal{ID: "admin", Role: "operator"}, window, summaries, notebooks, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(jobs))
	if err != nil {
		t.Fatal(err)
	}
	waiting := digestFindItem(t, operator.Finished, "nb-waiting")
	if waiting.Notebook != "plan" || waiting.ReviewJobID != waitingJob || waiting.Project != "" {
		t.Errorf("waiting hand-off = %+v, want notebook plan with review job %s and no project", waiting, waitingJob)
	}
	if kept := digestFindItem(t, operator.Finished, "nb-kept"); kept.Notebook != "plan" || kept.ReviewJobID != "" {
		t.Errorf("kept hand-off = %+v, want notebook plan without a review", kept)
	}
	if project := digestFindItem(t, operator.Finished, "project"); project.Project != "widget" || project.Notebook != "" || project.ReviewJobID != "" {
		t.Errorf("project request = %+v, want project widget and no notebook fields", project)
	}
	if answer := digestFindItem(t, operator.NeedsAttention, "nb-answer"); answer.Notebook != "plan" || !answer.NeedsAnswer {
		t.Errorf("notebook question = %+v, want notebook plan that needs an answer", answer)
	}
	if working := digestFindItem(t, operator.InProgress, "nb-working"); working.Notebook != "plan" {
		t.Errorf("notebook working = %+v, want notebook plan", working)
	}
	// Another person's Thread, even one that names the notebook, is not labelled for the operator.
	if other := digestFindItem(t, operator.Finished, "alice-thread"); other.Notebook != "" || other.ReviewJobID != "" || other.Project != "" || other.Title != "Alice's plan" {
		t.Errorf("another person's thread = %+v, want only the public fields", other)
	}

	submitter, err := buildDigest(restserver.Principal{ID: "alice", Role: "submitter"}, window, summaries, notebooks, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(jobs))
	if err != nil {
		t.Fatal(err)
	}
	if own := digestFindItem(t, submitter.Finished, "alice-thread"); own.Notebook != "plan" {
		t.Errorf("submitter's own hand-off = %+v", own)
	}
	if other := digestFindItem(t, submitter.Finished, "nb-waiting"); other.Notebook != "" || other.ReviewJobID != "" || other.Project != "" || other.Title != "Plan the bathroom" {
		t.Errorf("another person's hand-off shown to submitter = %+v", other)
	}
}
