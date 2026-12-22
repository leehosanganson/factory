package restjobs

import (
	"context"
	"errors"
	"os"
	"testing"
)

// A remote claim runs only the Jobs whose requested agent it reports ready, and the
// retry of a claim ID keeps the agent set it was first made with.
func TestPostgresRemoteClaimRunsOnlyTheRequestedAgent(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL requested-agent claim coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	db := scopedPostgresDB(t, admin, dsn)
	store, err := NewPostgresStore(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	automatic, _, err := store.Admit("agent-automatic", Request{Repository: "widget", Task: "automatic work"})
	if err != nil {
		t.Fatal(err)
	}
	codex, _, err := store.Admit("agent-codex", Request{Repository: "widget", Task: "codex work", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repositories := []string{"widget"}
	claudeOnly := []HarnessSelection{{Agent: "claude", Revision: 1, Provider: "local", Model: "claude-model"}}
	first, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-agent-claude", "worker-agent", "boot-agent", repositories, false, []string{"claude"}, claudeOnly)
	if err != nil {
		t.Fatal(err)
	}
	if first.Job.ID != automatic.ID || first.Harness.Agent != "claude" || first.Job.ClaimedAgent != "claude" {
		t.Fatalf("automatic Job claim = job %s agent %q claimed %q, want %s on claude", first.Job.ID, first.Harness.Agent, first.Job.ClaimedAgent, automatic.ID)
	}
	if _, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-agent-claude-2", "worker-agent", "boot-agent", repositories, false, []string{"claude"}, claudeOnly); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("claude-only Worker claimed a codex Job: %v", err)
	}
	retry, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-agent-claude", "worker-agent", "boot-agent", repositories, false, []string{"claude"}, claudeOnly)
	if err != nil || retry.Job.ID != automatic.ID || retry.Attempt.OwnerToken != first.Attempt.OwnerToken {
		t.Fatalf("claim retry = %+v err=%v, want the same attempt", retry, err)
	}
	// A replay after the ready set grew still returns the saved assignment, not a conflict.
	grown, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-agent-claude", "worker-agent", "boot-agent", repositories, false, []string{"claude", "codex"}, []HarnessSelection{claudeOnly[0], {Agent: "codex", Revision: 1, Provider: "local", Model: "codex-model"}})
	if err != nil || grown.Job.ID != automatic.ID || grown.Attempt.OwnerToken != first.Attempt.OwnerToken || grown.Harness.Agent != "claude" {
		t.Fatalf("replay with a grown agent set = %+v err=%v, want the original claude assignment", grown, err)
	}
	codexOnly := []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "codex-model"}}
	second, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-agent-codex", "worker-agent-2", "boot-agent-2", repositories, false, []string{"codex"}, codexOnly)
	if err != nil {
		t.Fatal(err)
	}
	if second.Job.ID != codex.ID || second.Harness.Agent != "codex" || second.Job.ClaimedAgent != "codex" {
		t.Fatalf("codex Job claim = job %s agent %q, want %s on codex", second.Job.ID, second.Harness.Agent, codex.ID)
	}
	if _, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-agent-none", "worker-agent-3", "boot-agent-3", repositories, false, []string{"claude"}, nil); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("Worker with no ready agent claimed work: %v", err)
	}
	evidence := VerificationEvidence{Run: &RunSummary{Service: "spoofed", Model: "spoofed-model", Isolation: IsolationSandbox}}
	for range 2 {
		if err := store.FinishRemoteAttempt(second.Attempt, StatusSucceeded, evidence); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := store.Get(codex.ID); err != nil || got.Verification == nil || got.Verification.Run == nil || *got.Verification.Run != (RunSummary{Service: "local", Model: "codex-model", Isolation: IsolationSandbox}) {
		t.Fatalf("run evidence = %+v err=%v", got.Verification, err)
	}
	// A server from before the model was recorded saved this result; its retry after the upgrade is still the same result.
	if _, err := store.db.Exec(`UPDATE factory_rest_remote_results SET evidence_json=replace(evidence_json,',"model":"codex-model"','') WHERE job_id=$1 AND evidence_json LIKE '%codex-model%'`, codex.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRemoteAttempt(second.Attempt, StatusSucceeded, evidence); err != nil {
		t.Fatalf("retry of a result saved without its model: %v", err)
	}
	evidence.Run.Isolation = IsolationProcess
	if err := store.FinishRemoteAttempt(second.Attempt, StatusSucceeded, evidence); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("different result = %v, want refused", err)
	}
	pending, _, err := store.Admit("agent-codex-2", Request{Repository: "widget", Task: "more codex work", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if attempt, err := store.ClaimNextAttemptForWorker("worker-local-agent", "boot-local-agent"); err == nil {
		t.Fatalf("local claim ran an agent-bound Job %s", attempt.Job.ID)
	}
	if got, err := store.Get(pending.ID); err != nil || got.Status != StatusQueued {
		t.Fatalf("agent-bound Job after local claim = %+v err=%v, want queued", got, err)
	}
}
