package restjobs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/secretscan"
)

func TestPostgresReviewUpdate(t *testing.T) {
	s, first, thread := initialDelivery(t)
	out := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 3, URL: "https://github.com/acme/widget/pull/3", Branch: "factory/job/" + first.Job.ID, Commit: strings.Repeat("a", 40), State: "open"}
	must(t, s.FinishRemotePublicationAttempt(first.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}))
	_, err := s.AssignThreadOwnerAs(thread, "alice", false, "bob")
	must(t, err)
	request := Request{Repository: "widget", Task: "Update", UpdateOf: first.Job.ID}
	if _, _, _, err := s.AdmitThreadJobAs(thread, "key", "mallory", request); err != ErrNotFound {
		t.Fatal(err)
	}
	_, job, _, err := s.AdmitThreadJobAs(thread, "update", "alice", request)
	must(t, err)
	if _, same, replay, err := s.AdmitThreadJobAs(thread, "update", "alice", request); err != nil || !replay || same.ID != job.ID {
		t.Fatal("not replayed", err)
	}
	if _, _, _, err := s.AdmitThreadJobAs(thread, "second", "bob", request); err != ErrIdempotencyConflict {
		t.Fatal("accepted duplicate", err)
	}
	if job.Status != StatusQueued {
		t.Fatal("not queued while offline")
	}
	if _, err := s.ClaimRemoteAttempt(t.Context(), "old-claim", "old", "boot", []string{"widget"}, false); err != ErrNoQueuedJobs {
		t.Errorf("older worker took update: %v", err)
	}
	next, err := s.ClaimRemoteAttemptWithFolders(t.Context(), "update-claim", "remote-worker", "remote-boot", []string{"widget"}, FolderEligibility{ContinuePR: true}, false, nil, []HarnessSelection{{}})
	if err != nil || next.Job.Request.UpdateOf != first.Job.ID {
		t.Fatal("lost update", err)
	}
	must(t, s.FinishRemoteAttempt(next.Attempt, StatusFailed, VerificationEvidence{Failure: FailureReviewMoved}))
	_, retry, _, err := s.AdmitThreadJobAs(thread, "retry", "alice", request)
	if err != nil || retry.ID == job.ID || retry.Request.UpdateOf != first.Job.ID {
		t.Fatal("retry", err)
	}
}

func TestPostgresTicketContinuesGitHubReview(t *testing.T) {
	s, first, thread := initialDelivery(t)
	out := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 3, URL: "https://github.com/acme/widget/pull/3", Branch: "factory/job/" + first.Job.ID, Commit: strings.Repeat("a", 40), State: "open"}
	if err := s.FinishRemotePublicationAttempt(first.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"failed", "refused", "held", "correction", "again", "other"} {
		if _, _, _, err := s.AdmitThreadJobAs(thread, step, "alice", Request{Repository: "widget", Task: step}); err != nil {
			t.Fatal(err)
		}
		next, err := s.ClaimRemoteAttempt(t.Context(), "claim-"+step, "remote-worker", "remote-boot", []string{"widget"}, false)
		if err != nil {
			t.Fatal(err)
		}
		dest := RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"}
		if step == "other" {
			dest.Repository = "acme/other"
		}
		p, err := s.BindRemotePublicationPolicy(next.Attempt, dest)
		if err != nil {
			t.Fatal(err)
		}
		if step == "other" {
			if p != dest {
				t.Fatalf("leaked review: %+v", p)
			}
			continue
		}
		if p.Branch != out.Branch || p.PullNumber != out.Number || p.PreviousCommit != out.Commit {
			t.Fatalf("wrong continuation: %+v", p)
		}
		replay, err := s.BindRemotePublicationPolicy(next.Attempt, RemotePublicationPolicy{})
		if err != nil || replay != p {
			t.Fatalf("replay: %+v %v", replay, err)
		}
		if step == "failed" {
			if err := s.FinishRemoteAttempt(next.Attempt, StatusFailed, VerificationEvidence{Failure: FailureWorkspace}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if step == "held" {
			ctx, id := t.Context(), next.Job.ID
			h := HeldPublication{Commit: strings.Repeat("d", 40), Digest: strings.Repeat("e", 64), ReviewHead: strings.Repeat("b", 40), ReviewBase: strings.Repeat("c", 40), Result: secretscan.Incomplete()}
			must(t, s.FinishRemotePublicationAttempt(next.Attempt, StatusFailed, VerificationEvidence{Failure: FailureSecret}, RemotePublicationResult{Held: &h}))
			must(t, s.AllowDelivery(ctx, id, h.Commit, "alice"))
			task, err := s.TakeDelivery(ctx, "remote-worker", "remote-boot")
			var metadata HeldPublication
			if err != nil || task == nil || !task.Allowed || json.Unmarshal(task.Text, &metadata) != nil || metadata.ReviewHead != h.ReviewHead || metadata.ReviewBase != h.ReviewBase || metadata.Digest != h.Digest {
				t.Fatalf("approved correction lost its checkout: %v", err)
			}
			must(t, s.ResolveCheckedDelivery(ctx, id, "remote-worker", "remote-boot", task.OwnerToken, task.Version, nil, true, nil, FailureReviewChanged))
			continue
		}
		if step == "refused" {
			ctx := t.Context()
			id := next.Job.ID
			if err := s.RecordDeliveryIntent(next.Attempt, strings.Repeat("e", 40), []byte("{}")); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishRemotePublicationAttempt(next.Attempt, StatusFailed, VerificationEvidence{Failure: FailureReviewChanged}, RemotePublicationResult{}); err != nil {
				t.Fatal(err)
			}
			check := func(reason Failure) {
				rows, err := s.Deliveries(ctx, []string{id})
				if err != nil || !rows[id].Continuation || rows[id].State != "refused" || rows[id].Failure != reason {
					t.Fatalf("delivery: %+v %v", rows, err)
				}
			}
			check(FailureReviewChanged)
			if err := s.QueueDelivery(ctx, id, false); err != nil {
				t.Fatal(err)
			}
			if task, err := s.TakeWorkerDelivery(ctx, "remote-worker", "remote-boot", true, false); err != nil || task != nil {
				t.Fatal("older worker took correction")
			}
			task, err := s.TakeDelivery(ctx, "remote-worker", "remote-boot")
			if err != nil || task == nil {
				t.Fatal("missing retry")
			}
			if err := s.ResolveCheckedDelivery(ctx, id, "remote-worker", "remote-boot", task.OwnerToken, task.Version, nil, true, nil, FailureReviewPermission); err != nil {
				t.Fatal(err)
			}
			check(FailureReviewPermission)
			continue
		}
		out.Commit = strings.Repeat(step[:1], 40)
		if err := s.RecordRemotePublicationCommit(next.Attempt, out.Commit); err != nil {
			t.Fatal(err)
		}
		intent, err := s.ProviderAttempt(next.Job.ID)
		if err != nil || intent.Branch != out.Branch {
			t.Fatalf("intent: %+v %v", intent, err)
		}
		wrong := out
		wrong.Number = 4
		wrong.URL = "https://github.com/acme/widget/pull/4"
		if err := s.FinishRemotePublicationAttempt(next.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &wrong}); err == nil {
			t.Fatal("accepted a replacement")
		}
		if err := s.FinishRemotePublicationAttempt(next.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}); err != nil {
			t.Fatal(err)
		}
	}
}
