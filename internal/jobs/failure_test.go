package restjobs

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostgresFailedThreadEvidence(t *testing.T) {
	t.Run("memory", func(t *testing.T) { checkFailedThread(t, testManager(t, testConfig())) })
	t.Run("sqlite", func(t *testing.T) {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "failures.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseStore()
		checkFailedThread(t, s)
	})
	t.Run("postgres", func(t *testing.T) { checkFailedThread(t, postgresTicketStore(t)) })
}

func checkFailedThread(t *testing.T, s ThreadStore) {
	snap, _, err := s.AdmitThreadAs("failed", "alice", Request{Repository: "widget", Task: "Check links"})
	if err != nil {
		t.Fatal(err)
	}
	e := VerificationEvidence{Failure: FailureNoChanges, Reply: "The links work.", Checks: []VerificationCheck{}, Limitations: []string{}}
	if pg, ok := s.(*PostgresStore); ok {
		claim, err := pg.ClaimRemoteAttempt(context.Background(), "remote-failed", "worker", "boot", []string{"widget"}, false)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := pg.FinishRemoteAttempt(claim.Attempt, StatusFailed, e); err != nil {
				t.Fatal(err)
			}
		}
		changed := e
		changed.Reply = "Changed"
		if err := pg.FinishRemoteAttempt(claim.Attempt, StatusFailed, changed); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("changed retry: %v", err)
		}
	} else {
		claim, err := s.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordVerificationEvidenceForAttempt(claim.Attempt, e); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := s.GetThread(snap.Thread.ID)
	if err != nil || detail.Jobs[0].Failure() != FailureNoChanges || detail.Jobs[0].Verification.Reply != e.Reply {
		t.Fatalf("detail: %+v %v", detail, err)
	}
	page, err := s.ListThreads(context.Background(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 || page.Threads[0].Failure != FailureNoChanges {
		t.Fatalf("page: %+v %v", page, err)
	}
}

func TestLegacyFailure(t *testing.T) {
	job := Snapshot{Status: StatusFailed}
	if job.Failure() != FailureUnknown {
		t.Fatal(job.Failure())
	}
	job.Verification = &VerificationEvidence{Checks: []VerificationCheck{{Name: "tests", Outcome: VerificationFailed}}}
	if job.Failure() != FailureChecks || job.Verification.Failure != "" {
		t.Fatal(job.Failure())
	}
}

func TestCopiedEvidenceKeepsEmptyLists(t *testing.T) {
	for _, evidence := range []VerificationEvidence{
		{Checks: []VerificationCheck{}, Limitations: []string{}, Failure: FailureWorker},
		{Checks: []VerificationCheck{{Name: "test", Outcome: VerificationPassed}}, Limitations: []string{"limited"}},
	} {
		want, err := json.Marshal(evidence)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(cloneVerificationEvidence(evidence))
		if err != nil || string(got) != string(want) {
			t.Fatalf("copy = %s, %v; want %s", got, err, want)
		}
	}
}

func TestPublicJobKeepsEmptyCheckList(t *testing.T) {
	data, err := json.Marshal(Snapshot{Verification: &VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{}}})
	if err != nil || !strings.Contains(string(data), `"checks":[]`) {
		t.Fatalf("public job = %s, %v", data, err)
	}
}

func TestQuotaAndServiceFailureMessages(t *testing.T) {
	if got, want := FailureQuota.Reason(), "The AI service's limit is reached. Try again later or choose another agent."; got != want {
		t.Fatalf("FailureQuota.Reason() = %q, want %q", got, want)
	}
	if got, want := FailureService.Reason(), "The AI service refused the request."; got != want {
		t.Fatalf("FailureService.Reason() = %q, want %q", got, want)
	}
}
