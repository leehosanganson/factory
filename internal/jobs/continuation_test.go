package restjobs

import (
	"strings"
	"testing"
)

func TestTicketContinuesGitHubReview(t *testing.T) {
	s, first, thread := initialDelivery(t)
	out := ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 3, URL: "https://github.com/acme/widget/pull/3", Branch: "factory/job/" + first.Job.ID, Commit: strings.Repeat("a", 40), State: "open"}
	if err := s.FinishRemotePublicationAttempt(first.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &out}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"failed", "correction", "again", "other"} {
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
