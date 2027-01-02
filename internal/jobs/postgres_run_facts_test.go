package restjobs

import (
	"context"
	"testing"
)

// What did a run is what the claim said. A repeated claim, a finish and a later run do not change it.
func TestPostgresRunFactsStayWithTheirRun(t *testing.T) {
	store := postgresTicketStore(t)
	old := RunFacts{WorkerProfile: "Linux", WorkerProfileVersion: "1.0.0", Program: "Claude Code", ProgramVersion: "2.1.358"}
	updated := RunFacts{WorkerProfile: "Mac", WorkerProfileVersion: "1.1.0", Program: "Claude Code", ProgramVersion: "2.2.0"}
	claim := func(key string, facts RunFacts) AttemptClaim {
		t.Helper()
		got, err := store.ClaimRemoteAttemptWithHarness(context.Background(), key, "worker", "boot", []string{"widget"}, true, []string{"claude"},
			[]HarnessSelection{{Agent: "claude", Revision: 1, Provider: "anthropic", Model: "opus", RunFacts: facts}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	finish := func(claim AttemptClaim, status Status) {
		t.Helper()
		said := VerificationEvidence{Run: &RunSummary{Isolation: IsolationProcess, RunFacts: RunFacts{Program: "spoofed", WorkerProfile: "spoofed"}}}
		if err := store.FinishRemoteAttempt(claim.Attempt, status, said); err != nil {
			t.Fatal(err)
		}
	}
	want := func(job string, facts RunFacts) {
		t.Helper()
		got, err := store.Get(job)
		if err != nil || got.Verification == nil || got.Verification.Run == nil || got.Verification.Run.RunFacts != facts {
			t.Fatalf("run = %+v, %v, want %+v", got.Verification, err, facts)
		}
	}
	ticket, _, err := store.AdmitSessionThreadAs("first", "alice", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	first := claim("claim-first", old)
	if again := claim("claim-first", updated); again.Attempt != first.Attempt || again.Harness.RunFacts != old {
		t.Fatalf("repeated claim = %+v, want the facts of the first", again.Harness)
	}
	finish(first, StatusFailed)
	want(first.Job.ID, old)

	// The repair runs after the agent was updated, and the next run on a Worker that says nothing.
	for i, facts := range []RunFacts{updated, {}} {
		if _, _, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, string(rune('a'+i)), "alice", Request{Repository: "widget", Task: "again"}); err != nil {
			t.Fatal(err)
		}
		next := claim("claim-"+string(rune('a'+i)), facts)
		finish(next, StatusFailed)
		want(next.Job.ID, facts)
	}
	want(first.Job.ID, old)

	// A server that did not know the facts took this result, for example during an update. Its retry is the same result.
	if changed, err := store.db.Exec(`UPDATE factory_rest_remote_results SET evidence_json=replace(evidence_json,',"worker_profile":"Linux","worker_profile_version":"1.0.0","program":"Claude Code","program_version":"2.1.358"','') WHERE job_id=$1 AND evidence_json LIKE '%"program"%'`, first.Job.ID); err != nil {
		t.Fatal(err)
	} else if count, _ := changed.RowsAffected(); count != 1 {
		t.Fatal("the saved result has no facts")
	}
	finish(first, StatusFailed)
}
