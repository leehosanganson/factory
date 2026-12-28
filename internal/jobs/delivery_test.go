package restjobs

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDeliveryRefused(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := context.Background()
	if _, _, err := s.Admit("publication-retry", Request{Repository: "widget", Task: "task"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.ClaimRemoteAttempt(ctx, "policy-claim", "remote-worker", "remote-boot", []string{"widget"}, false)
	if err != nil {
		t.Fatal(err)
	}
	id := a.Job.ID
	worker := a.Attempt.WorkerID
	p := RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	if _, err = s.BindRemotePublicationPolicy(a.Attempt, p); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	if err = s.RecordRemotePublicationCommit(a.Attempt, commit); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveDelivery(ctx, a.Attempt, commit, []byte(`{"title":"exact"}`)); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishRemotePublicationAttempt(a.Attempt, StatusFailed, VerificationEvidence{Failure: FailurePushRefused}, RemotePublicationResult{}); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- s.QueueDelivery(ctx, id, false) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal("want exactly one send")
	}
	if d, _ := s.TakeDelivery(ctx, "other"); d != nil {
		t.Fatal("wrong worker")
	}
	d, err := s.TakeDelivery(ctx, worker)
	if err != nil || d == nil || d.Check || d.Commit != commit || string(d.Text) != `{"title":"exact"}` {
		t.Fatal(d, err)
	}
	// A crash after dispatch loses the answer. The next Worker cannot repeat the write.
	if _, err = s.db.Exec("UPDATE factory_deliveries SET changed_at=$1", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if next, _ := s.TakeDelivery(ctx, worker); next != nil || s.QueueDelivery(ctx, id, false) == nil {
		t.Fatal("replayed uncertain write")
	}
	if err = s.QueueDelivery(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	check, err := s.TakeDelivery(ctx, worker)
	if err != nil || check == nil || !check.Check {
		t.Fatal(check, err)
	}
	if err = s.ResolveDelivery(ctx, id, worker, d.Version, nil, true); err == nil {
		t.Fatal("stale answer accepted")
	}
	out := ProviderOutcome{Provider: "github", Repository: p.Repository, Branch: "factory/job/" + id, Commit: commit, Number: 7, URL: "https://github.com/acme/widget/pull/7", State: "open"}
	if err = s.ResolveDelivery(ctx, id, worker, check.Version, &out, false); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get(id)
	if err != nil || j.Status != StatusSucceeded || j.Provider == nil || j.Provider.Number != 7 || s.QueueDelivery(ctx, id, false) == nil {
		t.Fatal(j, err)
	}
}
