package restjobs

import (
	"context"
	"path/filepath"
	"testing"
)

type requestStatusStore interface {
	Store
	ThreadStore
}

func TestMemoryJobListRequestStatus(t *testing.T) {
	runJobListRequestStatus(t, func(c Config) requestStatusStore { m := testManager(t, c); t.Cleanup(m.Close); return m })
}

func TestSQLiteJobListRequestStatus(t *testing.T) {
	runJobListRequestStatus(t, func(c Config) requestStatusStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "status.db"), c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.CloseStore() })
		return s
	})
}

func TestPostgresJobListRequestStatus(t *testing.T) {
	runJobListRequestStatus(t, func(c Config) requestStatusStore { return postgresTicketStoreWithConfig(t, c) })
}

// Only the newest run of a request carries the request's state, and that state is the one the Thread listing reports.
func runJobListRequestStatus(t *testing.T, open func(Config) requestStatusStore) {
	config := testConfig()
	config.QueueCapacity, config.MaxRecords = 8, 16
	store := open(config)
	ctx := context.Background()
	run := func(status Status, question string) {
		t.Helper()
		claim, err := store.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		evidence := VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{LimitationAgentNotVerdict}}
		if question != "" {
			evidence.AwaitingAnswer = &AwaitingAnswer{Question: question}
		}
		if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishAttempt(claim.Attempt, status); err != nil {
			t.Fatal(err)
		}
	}
	rows := func() map[string]JobSummary {
		t.Helper()
		page, err := store.ListJobs(ctx, 0, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		result := map[string]JobSummary{}
		for _, row := range page.Jobs {
			result[row.ID] = row
		}
		return result
	}
	expect := func(what, id string, status ThreadStatus, closed bool) {
		t.Helper()
		if row := rows()[id]; row.ID != id || row.RequestStatus != status || row.RequestClosed != closed {
			t.Fatalf("%s: row = %+v; want request status %q, closed %t", what, row, status, closed)
		}
	}
	thread, _, err := store.AdmitThreadAs("request", "alice", Request{Repository: "widget", Task: "change the form"})
	if err != nil {
		t.Fatal(err)
	}
	first := thread.Jobs[0].ID
	expect("waiting to start", first, ThreadStatusInProgress, false)
	run(StatusSucceeded, "Keep the old form?")
	expect("asked a question", first, ThreadStatusNeedsAnswer, false)

	_, second, _, err := store.AdmitThreadJobAs(thread.Thread.ID, "answer", "alice", Request{Repository: "widget", Task: "yes, keep it"})
	if err != nil {
		t.Fatal(err)
	}
	expect("answered run", first, "", false)
	expect("follow-up waiting", second.ID, ThreadStatusInProgress, false)
	run(StatusSucceeded, "")
	expect("older run after the follow-up", first, "", false)
	expect("ready to review", second.ID, ThreadStatusDone, false)

	if _, err := store.CompleteLatestThreadAs(thread.Thread.ID, "alice", false, first); err == nil {
		t.Fatal("completed a newer request with a stale approval")
	}
	if _, err := store.CompleteLatestThreadAs(thread.Thread.ID, "alice", false, NoRun); err == nil {
		t.Fatal("completed a request with runs as one without")
	}
	expect("stale approval", second.ID, ThreadStatusDone, false)
	if _, err := store.CompleteLatestThreadAs(thread.Thread.ID, "alice", false, second.ID); err != nil {
		t.Fatal(err)
	}
	expect("closed request", second.ID, ThreadStatusDone, true)

	single, _, err := store.AdmitAs("no-request", "alice", Request{Repository: "widget", Task: "scheduled work"})
	if err != nil {
		t.Fatal(err)
	}
	run(StatusSucceeded, "")
	expect("run outside a request", single.ID, "", false)

	page, err := store.ListJobs(ctx, 0, 0, 1)
	if err != nil || len(page.Jobs) != 1 || !page.HasMore || page.Jobs[0].ID != first {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	next, err := store.ListJobs(ctx, page.NextSequence, page.SnapshotSequence, 1)
	if err != nil || len(next.Jobs) != 1 || next.Jobs[0].RequestStatus != ThreadStatusDone || !next.Jobs[0].RequestClosed {
		t.Fatalf("second page = %+v, %v", next, err)
	}
}
