package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/leehosanganson/factory/internal/postgrestest"
)

type stopStore interface {
	discussionStore
	SetStopRepositoryAllowed(func(string) bool)
}

func TestStopInstructionMemory(t *testing.T) {
	checkStopInstruction(t, func(t *testing.T) stopStore { return testManager(t, testConfig()) })
}
func TestStopInstructionMemoryRetention(t *testing.T) {
	config := testConfig()
	config.MaxRecords, config.QueueCapacity = 2, 2
	m := testManager(t, config)
	th, _, err := m.AdmitThreadAs("first", "alice", Request{Repository: "widget", Task: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(th.Jobs[0].ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	_, job, _, err := m.AdmitThreadJobAs(th.Thread.ID, "next", "alice", Request{Repository: "widget", Task: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	c := Comment{ThreadID: th.Thread.ID, Author: "alice", Key: "stop", Body: "instead", SteerJobID: job.ID, Stop: true, CanStart: true}
	if _, err := m.AddComment(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.AdmitThreadAs("other", "bob", Request{Repository: "widget", Task: "other"}); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("expected protected ticket, got %v", err)
	}
	for _, key := range []string{"one", "two"} {
		if _, err := m.AddComment(t.Context(), Comment{ThreadID: c.ThreadID, Key: key, Author: "bob", Body: "note"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Finish(job.ID, StatusCanceled); err != nil {
		t.Fatal(err)
	}
	if replay, err := m.AddComment(t.Context(), c); err != nil || replay.JobID == "" {
		t.Fatalf("lost stop %+v %v", replay, err)
	}
}

func TestStopInstructionSQLite(t *testing.T) {
	checkStopInstruction(t, func(t *testing.T) stopStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "stop.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.CloseStore() })
		return s
	})
}
func TestPostgresStopInstruction(t *testing.T) {
	checkStopInstruction(t, func(t *testing.T) stopStore { return postgresTicketStore(t) })
}

func TestPostgresRemoteStopInstruction(t *testing.T) {
	for _, status := range []Status{StatusCanceled, StatusSucceeded, StatusFailed} {
		t.Run(string(status), func(t *testing.T) {
			s := postgresTicketStore(t)
			th, _, err := s.AdmitThreadAs("initial", "alice", Request{Repository: "widget", Task: "original"})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := s.ClaimRemoteAttempt(t.Context(), "claim", "worker", "boot", []string{"widget"}, false)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.AddComment(t.Context(), Comment{ThreadID: th.Thread.ID, Key: "stop", Body: "instead", Author: "alice", CanStart: true, Stop: true, SteerJobID: claim.Job.ID})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := s.FinishRemoteAttempt(claim.Attempt, status, VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}}); err != nil {
					t.Fatal(err)
				}
			}
			th, err = s.GetThread(th.Thread.ID)
			if err != nil || len(th.Jobs) != 2 || th.Jobs[0].Status != status || th.Jobs[1].Request.Task != "instead" {
				t.Fatalf("remote result %+v %v", th, err)
			}
		})
	}
}

func checkStopInstruction(t *testing.T, open func(*testing.T) stopStore) {
	ctx := context.Background()
	setup := func(t *testing.T, s stopStore) (Comment, AttemptClaim) {
		t.Helper()
		th, _, err := s.AdmitThreadAs("initial", "alice", Request{Repository: "widget", Task: "original"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := s.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		return Comment{ThreadID: th.Thread.ID, Key: "stop", Body: "Use blue", Author: "alice", CanStart: true, Stop: true, SteerJobID: claim.Job.ID}, claim
	}
	post := func(t *testing.T, s stopStore, c Comment) ThreadEntry {
		t.Helper()
		e, err := s.AddComment(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	for _, status := range []Status{StatusCanceled, StatusFailed, StatusSucceeded} {
		t.Run(string(status), func(t *testing.T) {
			s := open(t)
			c, claim := setup(t, s)
			first := post(t, s, c)
			if first.Delivery != "pending" || !first.Stop || post(t, s, c).ID != first.ID {
				t.Fatalf("pending %+v", first)
			}
			before, err := s.GetThread(c.ThreadID)
			if err != nil || len(before.Jobs) != 1 || !before.Jobs[0].CancellationRequested {
				t.Fatalf("stop %+v %v", before, err)
			}
			cleared, err := s.AssignThreadOwnerAs(c.ThreadID, "alice", false, "")
			if err != nil || cleared.Thread.OwnerChangedAt == nil {
				t.Fatalf("clear during stop: %v", err)
			}
			later := c
			later.Body = "And green"
			later.Key = "second"
			post(t, s, later)
			if err := s.FinishAttempt(claim.Attempt, status); err != nil {
				t.Fatal(err)
			}
			replay := post(t, s, c)
			if replay.ID != first.ID || replay.JobID == "" {
				t.Fatalf("replay %+v", replay)
			}
			c.Stop = false
			if _, err := s.AddComment(ctx, c); !errors.Is(err, ErrIdempotencyConflict) {
				t.Fatalf("changed stop: %v", err)
			}
			th, err := s.GetThread(c.ThreadID)
			if err != nil || len(th.Jobs) != 2 || th.Jobs[0].Status != status || th.Jobs[1].ID != replay.JobID || th.Jobs[1].Request.Task != c.Body || th.Jobs[1].Submitter != c.Author || th.Jobs[1].Request.Repository != "widget" {
				t.Fatalf("follow-up %+v %v", th, err)
			}
			if th.Thread.Owner != "" || th.Thread.OwnerChangedAt == nil || !th.Thread.OwnerChangedAt.Equal(*cleared.Thread.OwnerChangedAt) {
				t.Error("follow-up replaced the owner change made while stopping")
			}
			next, err := s.ClaimNextAttempt()
			if err != nil || next.Job.ID != replay.JobID || next.Job.Comments == nil || len(next.Job.Comments.Notes) != 1 || next.Job.Comments.Notes[0].Body != later.Body {
				t.Fatalf("second note %+v %v", next, err)
			}
		})
	}
	t.Run("queued", func(t *testing.T) {
		s := open(t)
		th, _, err := s.AdmitThreadAs("initial", "alice", Request{Repository: "widget", Task: "original"})
		if err != nil {
			t.Fatal(err)
		}
		c := Comment{ThreadID: th.Thread.ID, Key: "stop", Body: "instead", Author: "alice", CanStart: true, Stop: true, SteerJobID: th.Jobs[0].ID, Agent: "codex"}
		e := post(t, s, c)
		th, err = s.GetThread(c.ThreadID)
		if err != nil || len(th.Jobs) != 2 || th.Jobs[0].Status != StatusCanceled || th.Jobs[1].ID != e.JobID || th.Jobs[1].Request.Agent != "codex" || e.AlreadyFinished {
			t.Fatalf("queued %+v %+v %v", e, th, err)
		}
	})
	t.Run("already ended", func(t *testing.T) {
		s := open(t)
		c, claim := setup(t, s)
		if err := s.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		if e := post(t, s, c); !e.AlreadyFinished || e.JobID == "" {
			t.Fatalf("immediate %+v", e)
		}
		c.Key = "late"
		if e := post(t, s, c); e.Delivery != "next_run" || e.JobID != "" {
			t.Fatalf("busy %+v", e)
		}
	})
	t.Run("permission", func(t *testing.T) {
		s := open(t)
		c, _ := setup(t, s)
		if _, err := s.AssignThreadOwnerAs(c.ThreadID, "alice", false, "bob"); err != nil {
			t.Fatal(err)
		}
		for _, author := range []string{"bob", "eve", "alice"} {
			c.Author = author
			c.CanStart = author != "alice"
			if _, err := s.AddComment(ctx, c); err == nil {
				t.Fatalf("allowed %s", author)
			}
		}
		th, err := s.GetThread(c.ThreadID)
		if err != nil || th.Jobs[0].CancellationRequested {
			t.Fatalf("unauthorized stop %v", err)
		}
		entries, err := s.ThreadComments(ctx, c.ThreadID)
		if err != nil || len(entries) != 0 {
			t.Fatalf("unexpected entries %+v %v", entries, err)
		}
	})
	for _, reason := range []string{"done", "repository", "reassigned", "limit"} {
		t.Run(reason, func(t *testing.T) {
			s := open(t)
			c, claim := setup(t, s)
			if reason == "reassigned" {
				if err := s.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
					t.Fatal(err)
				}
				if _, err := s.AssignThreadOwnerAs(c.ThreadID, "alice", false, "bob"); err != nil {
					t.Fatal(err)
				}
				c.Author = "bob"
				e := post(t, s, Comment{ThreadID: c.ThreadID, Key: "run", Body: "go", Author: "bob", CanStart: true})
				c.SteerJobID = e.JobID
				var err error
				claim, err = s.ClaimNextAttempt()
				if err != nil {
					t.Fatal(err)
				}
			}
			post(t, s, c)
			switch reason {
			case "done":
				if _, err := s.CompleteThreadAs(c.ThreadID, "alice", false); err != nil {
					t.Fatal(err)
				}
			case "repository":
				s.SetStopRepositoryAllowed(func(string) bool { return false })
			case "reassigned":
				if _, err := s.AssignThreadOwnerAs(c.ThreadID, "alice", false, ""); err != nil {
					t.Fatal(err)
				}
			case "limit":
				switch store := s.(type) {
				case *LocalManager:
					store.config.MaxTaskBytes = 3
				case *SQLiteStore:
					store.config.MaxTaskBytes = 3
				case *PostgresStore:
					store.config.MaxTaskBytes = 3
				}
			}
			if err := s.FinishAttempt(claim.Attempt, StatusCanceled); err != nil {
				t.Fatal(err)
			}
			th, err := s.GetThread(c.ThreadID)
			if err != nil || th.Jobs[len(th.Jobs)-1].Status != StatusCanceled {
				t.Fatalf("refused %+v %v", th, err)
			}
			entries, err := s.ThreadComments(ctx, c.ThreadID)
			if err != nil || entries[len(entries)-1].Delivery != "next_run" {
				t.Fatalf("notes %+v %v", entries, err)
			}
		})
	}
	t.Run("restart", func(t *testing.T) {
		s := open(t)
		c, _ := setup(t, s)
		c.Agent = "codex"
		post(t, s, c)
		var err error
		switch old := s.(type) {
		case *SQLiteStore:
			path := old.dbPath
			old.CloseStore()
			var reopened *SQLiteStore
			reopened, err = OpenSQLiteStore(path, testConfig())
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.CloseStore()
			s = reopened
		case *PostgresStore:
			var schema string
			if err := old.db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
				t.Fatal(err)
			}
			if _, err := old.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()`); err != nil {
				t.Fatal(err)
			}
			old.CloseStore()
			var reopened *PostgresStore
			reopened, err = NewPostgresStore(postgresDBForSchema(t, postgrestest.URL(t), schema), testConfig())
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.CloseStore()
			s = reopened
		default:
			t.Skip("memory has no restart")
		}
		for range 2 {
			if err := s.(interface {
				ResolveInterrupted(string, InterruptedDisposition) error
			}).ResolveInterrupted(c.SteerJobID, InterruptedDispositionCanceled); err != nil {
				t.Fatal(err)
			}
		}
		th, err := s.GetThread(c.ThreadID)
		if err != nil || len(th.Jobs) != 2 || th.Jobs[1].Request.Agent != "codex" || post(t, s, c).JobID != th.Jobs[1].ID {
			t.Fatalf("restart %+v %v", th, err)
		}
	})
}
