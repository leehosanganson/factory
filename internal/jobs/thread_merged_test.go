package restjobs

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestPostgresCompleteApprovedThread(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		store := threads.(requestStatusStore)
		thread, _, err := store.AdmitThreadAs("approval", "alice", Request{Repository: "widget", Task: "approve"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		id, run := thread.Thread.ID, thread.Jobs[0].ID
		approval := ApprovedReview{JobID: "missing", Number: 21, Record: ReviewRecord{State: "merged", Head: "abc1234", By: "fern"}}
		if _, err := store.CompleteApprovedThreadAs(id, "alice", false, run, approval); err == nil {
			t.Fatal("saved a review for a missing job")
		}
		if current, err := store.GetThread(id); err != nil || current.Thread.CompletedAt != nil {
			t.Fatalf("failed save left ticket done: %v, %v", current.Thread.CompletedAt, err)
		}
		approval.JobID = run
		if done, err := store.CompleteApprovedThreadAs(id, "alice", false, run, approval); err != nil || done.Thread.CompletedBy != "alice" {
			t.Fatalf("approval: %v, %v", done.Thread.CompletedAt, err)
		}
		if saved, err := threads.(ReviewStore).SavedReview(t.Context(), run, 21); err != nil || saved != approval.Record {
			t.Fatalf("saved review: %+v, %v", saved, err)
		}
	})
}

func TestPostgresCompleteMergedThread(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		store := threads.(requestStatusStore)
		admit := func(key string, criteria ...string) (string, string) {
			t.Helper()
			thread, _, err := store.AdmitThreadAs(key, "alice", Request{Repository: "widget", Task: key, InitialCriteria: criteria})
			if err != nil {
				t.Fatal(err)
			}
			return thread.Thread.ID, thread.Jobs[0].ID
		}
		finish := func(status Status, question bool) {
			t.Helper()
			claim, err := store.ClaimNextAttempt()
			if err != nil {
				t.Fatal(err)
			}
			if question {
				evidence := VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: &AwaitingAnswer{Question: "Keep it?"}}
				if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.FinishAttempt(claim.Attempt, status); err != nil {
				t.Fatal(err)
			}
		}
		stale := func(id, job string) {
			t.Helper()
			if _, err := store.CompleteMergedThread(id, job); !errors.Is(err, ErrNotFound) {
				t.Fatalf("stale merge: %v", err)
			}
			if current, err := store.GetThread(id); err != nil || current.Thread.CompletedAt != nil {
				t.Fatalf("expected open thread: %v, %v", current.Thread.CompletedAt, err)
			}
		}
		blocked, run := admit("blocked")
		finish(StatusSucceeded, false)
		blocker, _ := admit("blocker")
		// Simulate a legacy link left in place after work began.
		var db *sql.DB
		switch s := threads.(type) {
		case *LocalManager:
			s.mu.Lock()
			s.threads[blocked].blockers = map[string]blockerEdge{blocker: {}}
			s.mu.Unlock()
		case *SQLiteStore:
			db = s.db
		case *PostgresStore:
			db = s.db
		}
		if db != nil {
			if _, err := db.Exec(`INSERT INTO factory_thread_blockers(thread_id,blocker_thread_id,relation_id,added_by,added_at) VALUES($1,$2,'legacy','alice',1)`, blocked, blocker); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.CompleteMergedThread(blocked, run); !errors.Is(err, ErrThreadBlocked) {
			t.Fatalf("blocked: %v", err)
		}
		finish(StatusSucceeded, false)
		id, first := admit("review", "Check it")
		stale(id, first)
		finish(StatusSucceeded, false)
		stale(id, first)
		lines, err := store.ThreadCriteria(t.Context(), id)
		if err != nil || len(lines) != 1 {
			t.Fatalf("criteria: %v, %v", lines, err)
		}
		checked := true
		if _, err := store.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: lines[0].ID, Revision: lines[0].Revision, Checked: &checked}); err != nil {
			t.Fatal(err)
		}
		_, latest, _, err := store.AdmitThreadJobAs(id, "again", "alice", Request{Repository: "widget", Task: "again"})
		if err != nil {
			t.Fatal(err)
		}
		finish(StatusSucceeded, false)
		stale(id, first)
		stale(id, "")
		watch := watchChanges(t, threads.(ThreadChangeStore))
		closed, err := store.CompleteMergedThread(id, latest.ID)
		if err != nil || closed.Thread.CompletedAt == nil || closed.Thread.CompletedBy != "" || closed.Thread.KeptJobID != "" {
			t.Fatalf("merge: %+v, %v", closed.Thread, err)
		}
		watch.expect("merged", id)
		if !closed.Thread.UpdatedAt.Equal(closed.Thread.CompletedAt.Truncate(time.Microsecond)) || closed.Thread.UpdatedBy != (Changer{}) {
			t.Fatalf("last update = %v by %+v, completed at %v", closed.Thread.UpdatedAt, closed.Thread.UpdatedBy, closed.Thread.CompletedAt)
		}
		if _, err := store.CompleteMergedThread(id, latest.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("duplicate merge: %v", err)
		}
		id, job := admit("question")
		finish(StatusSucceeded, true)
		stale(id, job)
		id, job = admit("failed")
		finish(StatusFailed, false)
		stale(id, job)
		id, job = admit("reopen")
		finish(StatusSucceeded, false)
		if _, err := store.FinishKeptThreadAs(id, "alice", false, job, job); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CompleteMergedThread(id, job); !errors.Is(err, ErrNotFound) {
			t.Fatalf("already kept: %v", err)
		}
		if _, err := store.ReopenKeptThreadAs(id, "alice", false, job); err != nil {
			t.Fatal(err)
		}
		stale(id, job)
	})
}
