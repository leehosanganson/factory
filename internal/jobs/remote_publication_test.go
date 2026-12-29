package restjobs

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestPostgresRemotePublicationPolicyIsStable(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("PostgreSQL test URL required")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	if _, _, err := store.Admit("publication-policy", Request{Repository: "widget", Task: "task"}); err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRemoteAttempt(context.Background(), "policy-claim", "remote-worker", "remote-boot", []string{"widget"}, false)
	if err != nil {
		t.Fatal(err)
	}
	policy := RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
	wrong := claim.Attempt
	wrong.BootID = "wrong-boot"
	if _, err := store.BindRemotePublicationPolicy(wrong, policy); !errors.Is(err, ErrStaleAttempt) {
		t.Fatalf("wrong owner: %v", err)
	}
	got, err := store.BindRemotePublicationPolicy(claim.Attempt, policy)
	if err != nil || got != policy {
		t.Fatalf("bind: %+v %v", got, err)
	}
	intent := ProviderAttempt{Provider: "github", Repository: "wrong/widget", Branch: "factory/job/" + claim.Job.ID, Commit: strings.Repeat("a", 40), Generation: claim.Attempt.Generation}
	if err := store.RecordRemoteProviderIntent(claim.Attempt, intent); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("wrong publication target accepted: %v", err)
	}
	intent.Repository = policy.Repository
	if err := store.RecordRemotePublicationCommit(claim.Attempt, intent.Commit); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRemoteAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("required publication omitted: %v", err)
	}
	outcome := ProviderOutcome{Provider: "github", Repository: policy.Repository, Branch: intent.Branch, Commit: intent.Commit, Number: 7, URL: "https://github.com/acme/widget/pull/7", State: "open"}
	wrongOutcome := outcome
	wrongOutcome.Commit = strings.Repeat("b", 40)
	if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &wrongOutcome}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mismatched publication accepted: %v", err)
	}
	changed := RemotePublicationPolicy{Provider: "github", Repository: "different/widget", BaseBranch: "other"}
	got, err = store.BindRemotePublicationPolicy(claim.Attempt, changed)
	if err != nil || got != policy {
		t.Fatalf("config change replaced attempt policy: %+v %v", got, err)
	}
	if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &outcome}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &outcome}); err != nil {
		t.Fatalf("exact finish retry: %v", err)
	}
	outcome.Number = 8
	outcome.URL = "https://github.com/acme/widget/pull/8"
	if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}, RemotePublicationResult{Outcome: &outcome}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("conflicting publication retry: %v", err)
	}
	gotJob, err := store.Get(claim.Job.ID)
	if err != nil || gotJob.Status != StatusSucceeded || gotJob.Provider == nil || gotJob.Provider.Number != 7 {
		t.Fatalf("outcome not atomic: %+v %v", gotJob, err)
	}
	t.Run("wrong GitLab server", func(t *testing.T) {
		job, _, err := store.Admit("publication-gitlab", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimRemoteAttempt(context.Background(), "gitlab-claim", "remote-worker", "remote-boot", []string{"widget"}, false)
		if err != nil || claim.Job.ID != job.ID {
			t.Fatalf("claim: %+v %v", claim, err)
		}
		policy := RemotePublicationPolicy{Provider: ProviderGitLab, BaseURL: "https://one.example", Repository: "group/project", BaseBranch: "main"}
		if _, err := store.BindRemotePublicationPolicy(claim.Attempt, policy); err != nil {
			t.Fatal(err)
		}
		commit := strings.Repeat("d", 40)
		if err := store.RecordRemotePublicationCommit(claim.Attempt, commit); err != nil {
			t.Fatal(err)
		}
		outcome := ProviderOutcome{Provider: ProviderGitLab, Repository: policy.Repository, Branch: "factory/job/" + job.ID, Commit: commit, Number: 7, URL: "https://two.example/group/project/-/merge_requests/7", State: "open"}
		result := RemotePublicationResult{Outcome: &outcome}
		if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}, result); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("wrong GitLab server: %v", err)
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusRunning || got.Provider != nil {
			t.Fatalf("wrong-server finish changed job: %+v %v", got, err)
		}
		outcome.URL = policy.BaseURL + "/group/project/-/merge_requests/7"
		if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{}, result); err != nil {
			t.Fatalf("matching GitLab server: %v", err)
		}
	})
	t.Run("refused push", func(t *testing.T) {
		job, _, err := store.Admit("publication-refused", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimRemoteAttempt(t.Context(), "refused-claim", "remote-worker", "remote-boot", []string{"widget"}, false)
		if err != nil || claim.Job.ID != job.ID {
			t.Fatalf("claim: %v", err)
		}
		a := claim.Attempt
		if _, err := store.BindRemotePublicationPolicy(a, policy); err != nil {
			t.Fatal(err)
		}
		e := VerificationEvidence{Failure: "push_refused"}
		if err := store.FinishRemotePublicationAttempt(a, StatusFailed, e, RemotePublicationResult{}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("refusal without intent: %v", err)
		}
		if err := store.RecordRemotePublicationCommit(a, strings.Repeat("c", 40)); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishRemotePublicationAttempt(a, StatusFailed, e, RemotePublicationResult{Uncertain: true}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("contradictory finish: %v", err)
		}
		for range 2 {
			if err := store.FinishRemotePublicationAttempt(a, StatusFailed, e, RemotePublicationResult{}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusFailed || got.Provider != nil || got.Failure().Reason() != "The provider refused the push." {
			t.Fatalf("refusal: %q %v", got.Failure(), err)
		}
		attempt, err := store.ProviderAttempt(job.ID)
		if err != nil || attempt.Uncertain {
			t.Fatalf("refusal marked uncertain or missing: %v", err)
		}
	})
	t.Run("cancellation after recorded intent", func(t *testing.T) {
		job, _, err := store.Admit("publication-cancel", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimRemoteAttempt(context.Background(), "cancel-claim", "remote-worker", "remote-boot", []string{"widget"}, false)
		if err != nil || claim.Job.ID != job.ID {
			t.Fatalf("claim: %+v %v", claim, err)
		}
		if _, err := store.BindRemotePublicationPolicy(claim.Attempt, policy); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordRemotePublicationCommit(claim.Attempt, strings.Repeat("c", 40)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Cancel(job.ID); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusCanceled, VerificationEvidence{}, RemotePublicationResult{}); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("recorded intent discarded: %v", err)
		}
		if err := store.FinishRemotePublicationAttempt(claim.Attempt, StatusFailed, VerificationEvidence{}, RemotePublicationResult{Uncertain: true}); err != nil {
			t.Fatal(err)
		}
		got, err := store.Get(job.ID)
		if err != nil || got.Status != StatusFailed || got.Provider != nil {
			t.Fatalf("canceled intent did not finish conservatively: %+v %v", got, err)
		}
	})
	t.Run("question without a change", func(t *testing.T) {
		asked := VerificationEvidence{AwaitingAnswer: &AwaitingAnswer{Question: "Which date should I use?"}}
		claimed := func(t *testing.T, jobID, key string) AttemptHandle {
			t.Helper()
			claim, err := store.ClaimRemoteAttempt(context.Background(), key, "remote-worker", "remote-boot", []string{"widget"}, false)
			if err != nil || claim.Job.ID != jobID {
				t.Fatalf("claim: %+v %v", claim, err)
			}
			if _, err := store.BindRemotePublicationPolicy(claim.Attempt, policy); err != nil {
				t.Fatal(err)
			}
			return claim.Attempt
		}
		// Nobody can answer a question outside a Thread, so it does not replace the pull request.
		job, _, err := store.Admit("publication-question", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		attempt := claimed(t, job.ID, "question-claim")
		if err := store.FinishRemoteAttempt(attempt, StatusSucceeded, asked); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("required publication omitted outside a Thread: %v", err)
		}
		if err := store.FinishRemoteAttempt(attempt, StatusFailed, VerificationEvidence{}); err != nil {
			t.Fatal(err)
		}
		created, _, err := store.AdmitThreadAs("publication-question-thread", "alice", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		jobID := created.Jobs[0].ID
		attempt = claimed(t, jobID, "question-thread-claim")
		if err := store.FinishRemoteAttempt(attempt, StatusSucceeded, VerificationEvidence{}); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("required publication omitted: %v", err)
		}
		if err := store.FinishRemoteAttempt(attempt, StatusSucceeded, asked); err != nil {
			t.Fatalf("question refused: %v", err)
		}
		got, err := store.Get(jobID)
		if err != nil || got.Status != StatusSucceeded || got.Verification == nil || got.Verification.AwaitingAnswer == nil || got.Provider != nil {
			t.Fatalf("question not kept: %+v %v", got, err)
		}
		created, _, err = store.AdmitThreadAs("publication-answer-thread", "alice", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		attempt = claimed(t, created.Jobs[0].ID, "answer-thread-claim")
		answer := VerificationEvidence{Reply: "The title is clear."}
		withFiles := answer
		withFiles.Changes = []ChangedFile{{Path: "title", Added: 1}}
		if err := store.FinishRemoteAttempt(attempt, StatusSucceeded, withFiles); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("unpublished files accepted: %v", err)
		}
		for range 2 {
			if err := store.FinishRemoteAttempt(attempt, StatusSucceeded, answer); err != nil {
				t.Fatal(err)
			}
		}
		got, err = store.Get(attempt.JobID)
		if err != nil || got.Status != StatusSucceeded || got.Verification == nil || got.Verification.Reply != answer.Reply || got.Provider != nil {
			t.Fatalf("answer not kept: %+v %v", got, err)
		}
		// The Board, Inbox, Goals and Schedules all read this state.
		waiting, err := store.GetThread(created.Thread.ID)
		if err != nil || DeriveThreadState(SummarizeThread(waiting)) != ThreadStateReview {
			t.Fatalf("answer does not wait for review: %+v %v", waiting.Thread, err)
		}
		// New notes and tickets are a result of their own.
		created, _, err = store.AdmitThreadAs("publication-hand-in-thread", "alice", Request{Repository: "widget", Task: "task"})
		if err != nil {
			t.Fatal(err)
		}
		attempt = claimed(t, created.Jobs[0].ID, "hand-in-claim")
		if _, err := store.BeginHandIn(attempt, 1); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishRemoteAttempt(attempt, StatusSucceeded, VerificationEvidence{}); err != nil {
			t.Fatalf("hand-in refused: %v", err)
		}
	})
}
