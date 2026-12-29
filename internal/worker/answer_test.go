package restworker

import (
	"context"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestCoordinatorFailsAnswerOnlyAfterUncertainPush(t *testing.T) {
	manager := newTestManager(t, 4, 1)
	executor := attemptExecutorFunc(func(_ context.Context, job restjobs.Snapshot, a restjobs.AttemptHandle) ExecutionResult {
		if job.Request.Task == "change" {
			if err := manager.RecordProviderAttemptForAttempt(a, restjobs.ProviderAttempt{Generation: a.Generation, Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + job.ID, Commit: strings.Repeat("a", 40)}); err != nil {
				t.Error(err)
			}
			return ExecutionResult{Err: errExecutionFailed}
		}
		return ExecutionResult{Err: manager.RecordVerificationEvidenceForAttempt(a, restjobs.VerificationEvidence{Reply: "It works.", Checks: []restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationPassed}}})}
	})
	coordinator, err := New(manager, executor, CoordinatorConfig{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := coordinator.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	ticket, _, err := manager.AdmitThreadAs("first", "alice", restjobs.Request{Repository: "repo", Task: "change"})
	if err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, manager, ticket.Jobs[0].ID, restjobs.StatusFailed)
	_, answer, _, err := manager.AdmitThreadJobAs(ticket.Thread.ID, "second", "alice", restjobs.Request{Repository: "repo", Task: "question"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitForStatus(t, manager, answer.ID, restjobs.StatusFailed)
	if got.Verification == nil || got.Verification.Failure != restjobs.FailureNoChanges || got.Verification.Reply != "It works." {
		t.Fatalf("refused answer: %+v", got.Verification)
	}
}
