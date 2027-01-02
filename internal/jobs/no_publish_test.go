package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestPostgresNoPublishAnswer(t *testing.T) {
	forEachLineStore(t, func(t *testing.T, store ThreadStore) {
		l := newLineTicket(t, store)
		run, err := store.AssignTicketAs(l.id, "plan", "anna", false, "codex", true, AssignmentChange{NoPublish: true})
		if err != nil || run.Job == nil {
			t.Fatal("start", err)
		}
		evidence := VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{}, AwaitingAnswer: &AwaitingAnswer{Question: "Which colour?"}}
		if pg, ok := store.(*PostgresStore); ok {
			claim, err := pg.ClaimRemoteAttemptWithFolders(t.Context(), "plan", "worker", "boot", []string{"bakery"}, FolderEligibility{NoPublish: true}, false, []string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "one"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := pg.FinishRemoteAttempt(claim.Attempt, StatusSucceeded, evidence); err != nil {
				t.Fatal(err)
			}
		} else {
			l.end(StatusSucceeded, evidence.AwaitingAnswer.Question)
		}
		l.play("other:done")
		entry, err := store.(EntryStore).AddComment(t.Context(), Comment{ThreadID: l.id, Author: "anna", Key: "answer", Body: "Blue", CanStart: true, Agent: "codex"})
		if err != nil || entry.JobID == "" {
			t.Fatal("answer", err)
		}
		job, err := store.Get(entry.JobID)
		if err != nil || !job.Request.NoPublish {
			t.Errorf("lost choice on the line that asked: %v", err)
		}
	})
}

func TestNoPublishRestart(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "ticket.db")
	open := func() *SQLiteStore {
		s, err := OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	req := Request{Repository: "widget", Task: "Plan", NoPublish: true}
	thread, _, err := s.AdmitThreadAs("draft", "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseStore(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.CloseStore()
	job, err := s.Get(thread.Jobs[0].ID)
	if err != nil || !job.Request.NoPublish {
		t.Fatal("lost choice", err)
	}
	req.NoPublish = false
	if _, _, err := s.AdmitThreadAs("draft", "alice", req); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatal("changed choice", err)
	}
}

func TestPostgresNoPublishCancellation(t *testing.T) {
	s := postgresTicketStore(t)
	req := Request{Repository: "widget", Task: "Plan", NoPublish: true}
	thread, _, err := s.AdmitSessionThreadAs("draft", "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimRemoteAttemptWithFolders(context.Background(), "design", "worker-one", "boot-one", []string{"widget"}, FolderEligibility{NoPublish: true}, true, nil, []HarnessSelection{{}})
	if err != nil || claim.Job.ID != thread.Jobs[0].ID {
		t.Fatal("claim", err)
	}
	if _, err := s.BindRemotePublicationPolicy(claim.Attempt, RemotePublicationPolicy{Provider: "github", Repository: "octo/widget", BaseBranch: "main"}); err == nil {
		t.Fatal("bound a publication")
	}
	if err := s.RecordRemotePublicationCommit(claim.Attempt, "0123456789012345678901234567890123456789"); err == nil {
		t.Fatal("accepted a commit")
	}
	if _, err := s.Cancel(claim.Job.ID); err != nil {
		t.Fatal(err)
	}
	evidence := VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{}}
	if err := s.FinishRemoteAttempt(claim.Attempt, StatusSucceeded, evidence); err == nil {
		t.Fatal("ignored stop")
	}
	if err := s.FinishRemoteAttempt(claim.Attempt, StatusCanceled, evidence); err != nil {
		t.Fatal(err)
	}
}
