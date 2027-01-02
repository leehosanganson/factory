package restjobs

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

type changeStore interface {
	replyContractStore
	GoalStore
}

// A status write in the same microsecond supersedes the field author, even when the
// Worker is not known. A later run in the same tick wins over the earlier run.
func TestLastThreadChangeSameTick(t *testing.T) {
	at := time.UnixMicro(1234567)
	field := threadChange{at: at, by: Changer{ChangerPerson, "alice"}}
	started := Snapshot{Status: StatusRunning, statusChangedAt: at}
	field.noteThread(Thread{}, []Snapshot{started}, "")
	if field.by != (Changer{}) {
		t.Fatalf("started by %+v", field.by)
	}
	finished := Snapshot{Status: StatusSucceeded, statusChangedAt: at, ClaimedAgent: "pi"}
	field.noteThread(Thread{}, []Snapshot{started, finished}, "")
	if field.by != (Changer{ChangerAgent, "pi"}) {
		t.Fatalf("finished by %+v", field.by)
	}
}

func TestLastThreadChangeMemory(t *testing.T) {
	manager := testManager(t, testConfig())
	t.Cleanup(manager.Close)
	runLastThreadChange(t, manager)
}

func TestLastThreadChangeSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "changed.db")
	store := openBoardSQLite(t, path)
	id := runLastThreadChange(t, store)
	want, err := store.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openBoardSQLite(t, path).GetThread(id)
	if err != nil || !reopened.Thread.UpdatedAt.Equal(want.Thread.UpdatedAt) || reopened.Thread.UpdatedBy != want.Thread.UpdatedBy {
		t.Fatalf("after a restart=(%s %+v, %v), want %s %+v", reopened.Thread.UpdatedAt, reopened.Thread.UpdatedBy, err, want.Thread.UpdatedAt, want.Thread.UpdatedBy)
	}
}

func TestLastThreadChangePostgres(t *testing.T) {
	runLastThreadChange(t, postgresTicketStore(t))
}

// runLastThreadChange changes one ticket in every way. Each change that counts moves its time and names who made it, in
// the ticket and in the list; everything else leaves both as they were.
func runLastThreadChange(t *testing.T, store changeStore) string {
	ctx := context.Background()
	id := boardTicket(t, store, "changed")
	other := boardTicket(t, store, "other")
	read := func() Thread {
		t.Helper()
		got, err := store.GetThread(id)
		if err != nil {
			t.Fatal(err)
		}
		page, err := store.ListThreads(ctx, 0, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Threads {
			if row.ID == id && (!row.UpdatedAt.Equal(got.Thread.UpdatedAt) || row.UpdatedBy != got.Thread.UpdatedBy) {
				t.Fatalf("the list says %s %+v and the ticket %s %+v", row.UpdatedAt, row.UpdatedBy, got.Thread.UpdatedAt, got.Thread.UpdatedBy)
			}
		}
		return got.Thread
	}
	last := read()
	if last.UpdatedBy != (Changer{ChangerPerson, "alice"}) {
		t.Fatalf("a new ticket was changed by %+v", last.UpdatedBy)
	}
	change := func(what string, by Changer, do func() error) {
		t.Helper()
		before := time.Now().Truncate(time.Microsecond)
		if err := do(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		now := read()
		if !now.UpdatedAt.After(last.UpdatedAt) || now.UpdatedAt.Before(before) || now.UpdatedBy != by {
			t.Fatalf("after %s=%s %+v, want a time from %s by %+v", what, now.UpdatedAt, now.UpdatedBy, before, by)
		}
		last = now
	}
	same := func(what string, do func() error) {
		t.Helper()
		if err := do(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if now := read(); !now.UpdatedAt.Equal(last.UpdatedAt) || now.UpdatedBy != last.UpdatedBy {
			t.Fatalf("%s moved %s %+v to %s %+v", what, last.UpdatedAt, last.UpdatedBy, now.UpdatedAt, now.UpdatedBy)
		}
	}
	alice, bob := Changer{ChangerPerson, "alice"}, Changer{ChangerPerson, "bob"}
	// Each way to change a field runs twice: the second time gives the same value, so nothing changed.
	field := func(what string, by Changer, do func() error) {
		t.Helper()
		change(what, by, do)
		same(what+" to the same value", do)
	}

	same("reading", func() error {
		if _, err := store.ThreadComments(ctx, id); err != nil {
			return err
		}
		_, err := store.ThreadCriteria(ctx, id)
		return err
	})
	field("the assignee", alice, func() error { _, err := store.AssignThreadOwnerAs(id, "alice", false, "bob"); return err })
	field("the priority", bob, func() error { _, err := store.SetThreadPriorityAs(id, "bob", false, "high"); return err })
	field("the labels", alice, func() error {
		_, err := store.SetThreadLabelsAs(id, "alice", false, []string{"paint"})
		return err
	})
	start := "2027-01-02"
	field("the dates", bob, func() error { _, err := store.AssignThreadDatesAs(id, "bob", false, "2027-01-05", &start); return err })
	same("a place on the board", func() error { _, err := store.MoveThreadAs(id, "alice", false, other, "", nil); return err })
	goal, err := store.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Spring"})
	if err != nil {
		t.Fatal(err)
	}
	field("the goal", alice, func() error { return store.SetThreadGoal("alice", id, goal.ID, "widget", false) })
	field("no goal", bob, func() error { return store.SetThreadGoal("bob", id, "", "widget", false) })

	comment := func(key, author, via string) func() error {
		return func() error {
			_, err := store.AddComment(ctx, Comment{ThreadID: id, Key: key, Author: author, Via: via, Body: key})
			return err
		}
	}
	field("a comment", bob, comment("one", "bob", ""))
	change("a comment of a connected agent", Changer{ChangerVia, "Claude"}, comment("two", "alice", "Claude"))

	text, yes := "Two coats", true
	var line Criterion
	change("a new criterion", alice, func() (err error) {
		line, err = store.ChangeCriterionAs(id, "alice", false, CriterionChange{Text: &text})
		return err
	})
	field("a ticked criterion", bob, func() error {
		got, err := store.ChangeCriterionAs(id, "bob", false, CriterionChange{ID: line.ID, Checked: &yes, Revision: line.Revision})
		line = got
		return err
	})
	change("a deleted criterion", alice, func() error {
		_, err := store.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: line.ID, Revision: line.Revision, Delete: true})
		return err
	})

	change("working on it", bob, func() error { _, err := store.SetThreadWorkingAs(id, "bob", false, true); return err })

	// A run counts when it starts and ends, and not while it works.
	change("a new run", Changer{}, func() error {
		_, _, _, err := store.AdmitThreadJobAs(id, "run", "alice", Request{Repository: "widget", Task: "go", Agent: "pi"})
		return err
	})
	attempts := store.(interface {
		ClaimNextAttempt() (AttemptClaim, error)
		HeartbeatAttempt(AttemptHandle) error
		RecordProgressForAttempt(AttemptHandle, ProgressSummary) error
		FinishAttempt(AttemptHandle, Status) error
	})
	var claim AttemptClaim
	change("a started run", Changer{}, func() (err error) {
		if postgres, ok := store.(*PostgresStore); ok { // It gives a run that names an agent only to a Worker with that agent.
			claim, err = postgres.ClaimRemoteAttemptWithHarness(ctx, "claim", "worker", "boot", []string{"widget"}, false, []string{"pi"}, []HarnessSelection{{Agent: "pi", Revision: 1, Provider: "local", Model: "m"}})
			return err
		}
		claim, err = attempts.ClaimNextAttempt()
		return err
	})
	same("a heartbeat", func() error { return attempts.HeartbeatAttempt(claim.Attempt) })
	same("progress", func() error {
		return attempts.RecordProgressForAttempt(claim.Attempt, ProgressSummary{Stage: "implement", State: "started"})
	})
	change("a result", Changer{ChangerAgent, "pi"}, func() error { return attempts.FinishAttempt(claim.Attempt, StatusSucceeded) })
	change("done", alice, func() error { _, err := store.CompleteThreadAs(id, "alice", false); return err })
	same("a change to another ticket", func() error { _, err := store.SetThreadPriorityAs(other, "alice", false, "low"); return err })
	return id
}

// Who changed a schedule is the person of its newest revision. A run is not a change.
func TestPostgresLastScheduleChange(t *testing.T) {
	stores := map[string]func(*testing.T) ScheduleStore{
		"sqlite": func(t *testing.T) ScheduleStore {
			return openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "s.db"))
		},
		"postgres": func(t *testing.T) ScheduleStore { return postgresTicketStore(t) },
	}
	for name, open := range stores {
		t.Run(name, func(t *testing.T) {
			store := open(t)
			made, _, err := store.CreateSchedule("alice", "daily", ScheduleInput{Cron: "0 9 * * *", Repository: "widget", Task: "Sweep"})
			if err != nil {
				t.Fatal(err)
			}
			want := func(what string, answer Schedule, by string) Schedule {
				t.Helper()
				got, err := store.GetSchedule(made.ID)
				if err != nil || got.UpdatedBy != by || answer.UpdatedBy != by || !got.UpdatedAt.Truncate(time.Microsecond).Equal(answer.UpdatedAt.Truncate(time.Microsecond)) {
					t.Fatalf("%s: stored %s by %q (%v), answered %s by %q, want %q", what, got.UpdatedAt, got.UpdatedBy, err, answer.UpdatedAt, answer.UpdatedBy, by)
				}
				return got
			}
			before := want("a new schedule", made, "alice")
			if _, err := store.RunScheduleNow(made.ID, "bob", true); err != nil {
				t.Fatal(err)
			}
			want("a run", before, "alice")
			same, err := store.MutateScheduleAs(made.ID, "bob", true, before.Revision, ScheduleEdit, &ScheduleInput{Cron: " 0 9 * * * ", Repository: "widget", Task: "Sweep"})
			if err != nil || same.Revision != before.Revision || !same.UpdatedAt.Equal(before.UpdatedAt) {
				t.Fatalf("unchanged save: revision %d at %v, err %v", same.Revision, same.UpdatedAt, err)
			}
			want("unchanged settings", same, "alice")
			paused, err := store.MutateScheduleAs(made.ID, "bob", true, before.Revision, SchedulePause, nil)
			if err != nil || !paused.UpdatedAt.After(before.UpdatedAt) {
				t.Fatalf("pause=(%s,%v), want after %s", paused.UpdatedAt, err, before.UpdatedAt)
			}
			want("a pause", paused, "bob")
			listed, err := store.ListRecentSchedules(5)
			if err != nil || len(listed) != 1 || listed[0].UpdatedBy != "bob" {
				t.Fatalf("list=(%+v,%v), want it changed by bob", listed, err)
			}
		})
	}
}
