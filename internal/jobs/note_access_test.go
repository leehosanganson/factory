package restjobs

import (
	"database/sql"
	"slices"
	"testing"
)

type noteAccessStore interface {
	noticeAccessStore
	liveSteerStore
}

// noteRun is a running run of the open project on a ticket of bob and alice that also held a run of the limited one.
func noteRun(t *testing.T, store noteAccessStore) (ticket string, claim AttemptClaim) {
	t.Helper()
	thread, _, err := store.AdmitThreadAs("ticket", "bob", Request{Repository: "widget", Task: "first"})
	noticeCheck(t, err)
	_, err = store.AssignThreadOwnerAs(thread.Thread.ID, "bob", false, "alice")
	noticeCheck(t, err)
	_, err = store.Cancel(thread.Jobs[0].ID)
	noticeCheck(t, err)
	_, run, _, err := store.AdmitThreadJobAs(thread.Thread.ID, "secret", "bob", Request{Repository: "secret", Task: "secret"})
	noticeCheck(t, err)
	_, err = store.Cancel(run.ID)
	noticeCheck(t, err)
	// Alice starts it, so both may steer it.
	_, _, _, err = store.AdmitThreadJobAs(thread.Thread.ID, "widget", "alice", Request{Repository: "widget", Task: "widget"})
	noticeCheck(t, err)
	claim, err = store.ClaimNextAttempt()
	noticeCheck(t, err)
	return thread.Thread.ID, claim
}

func write(t *testing.T, store noteAccessStore, comment Comment) {
	t.Helper()
	comment.Key = comment.Body
	_, err := store.AddComment(t.Context(), comment)
	noticeCheck(t, err)
}

func bodies(comments *TicketComments) []string {
	found := []string{}
	if comments != nil {
		for _, note := range comments.Notes {
			found = append(found, note.Body)
		}
	}
	return found
}

var noteAccess = []struct {
	name   string
	people ProjectPeople
	change *ProjectAccessChange
	bob    bool // Whether what bob wrote is used.
}{
	{"nothing limited", accounts(), nil, true},
	{"bob lost access", rootAdmin, &limitSecret, false},
	{"bob is a member", rootAdmin, &ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice", "bob"}, KnownAliases: []string{"widget"}, ChangedBy: "root"}, true},
	{"bob has no account", accounts("alice"), &ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice", "bob"}, KnownAliases: []string{"widget"}, ChangedBy: "root"}, false},
	{"bob is the admin", ProjectPeople{IsAdmin: func(id string) bool { return id == "bob" }, IsEnabled: rootAdmin.IsEnabled}, &limitSecret, true},
}

// unread runs a step while the project access cannot be read, which must change nothing.
func unread(t *testing.T, db *sql.DB, step func() error) {
	t.Helper()
	_, err := db.Exec(`ALTER TABLE factory_project_members RENAME TO hidden_members`)
	noticeCheck(t, err)
	if err := step(); err == nil {
		t.Error("it went ahead without knowing who may open the project")
	}
	_, err = db.Exec(`ALTER TABLE hidden_members RENAME TO factory_project_members`)
	noticeCheck(t, err)
}

// Someone stops a run and says what to do instead, or comments, and loses access before the next run is made.
func TestPostgresAndSQLiteNextRunNeedsAccessOfTheWriter(t *testing.T) {
	for _, test := range noteAccess {
		t.Run(test.name, func(t *testing.T) {
			eachNoticeAccessStore(t, func(t *testing.T, plain noticeAccessStore, db *sql.DB) {
				store := plain.(noteAccessStore)
				store.SetProjectPeople(test.people)
				ticket, claim := noteRun(t, store)
				for _, author := range []string{"bob", "alice"} {
					write(t, store, Comment{ThreadID: ticket, Author: author, Body: author + " stops", Stop: true, CanStart: true, SteerJobID: claim.Job.ID})
					write(t, store, Comment{ThreadID: ticket, Author: author, Body: author + " steers", SteerJobID: claim.Job.ID})
					write(t, store, Comment{ThreadID: ticket, Author: author, Body: author + " comments"})
				}
				if test.change != nil {
					setAccess(t, store, *test.change)
				}
				finish := func() error { return store.FinishAttempt(claim.Attempt, StatusCanceled) }
				unread(t, db, finish)
				if thread, err := store.GetThread(ticket); err != nil || len(thread.Jobs) != 3 {
					t.Fatalf("a failed read left %d runs, %v", len(thread.Jobs), err)
				}
				noticeCheck(t, finish())

				thread, err := store.GetThread(ticket)
				noticeCheck(t, err)
				person, used := "bob", []string{"bob steers", "bob comments", "alice stops", "alice steers", "alice comments"}
				if !test.bob {
					person, used = "alice", []string{"alice steers", "alice comments"}
				}
				if len(thread.Jobs) != 4 || thread.Jobs[3].Submitter != person || thread.Jobs[3].Request.Task != person+" stops" {
					t.Fatalf("runs = %+v, want one of %s", thread.Jobs[3:], person)
				}
				unread(t, db, func() error { _, err := store.ClaimNextAttempt(); return err })
				next, err := store.ClaimNextAttempt()
				noticeCheck(t, err)
				if got := bodies(next.Job.Comments); !slices.Equal(got, used) || next.Job.Comments.Omitted != 0 {
					t.Errorf("the run reads %+v, want %v", next.Job.Comments, used)
				}
				entries, err := store.ThreadComments(t.Context(), ticket)
				noticeCheck(t, err)
				if len(entries) != 6 {
					t.Errorf("the ticket keeps %d of 6 comments", len(entries))
				}
				for _, entry := range entries {
					if entry.Author == "bob" && !test.bob && (entry.DeliveredJobID != "" || entry.JobID != "" || entry.Delivery != "none" && entry.Delivery != "next_run") {
						t.Errorf("comment = %+v, want it kept and unused", entry)
					}
				}
			})
		})
	}
}

// A note to a run at work is not handed to it once its writer has lost access. A batch already on its way stays the same.
func TestPostgresAndSQLiteLiveNotesNeedAccessOfTheWriter(t *testing.T) {
	for _, test := range noteAccess {
		t.Run(test.name, func(t *testing.T) {
			eachNoticeAccessStore(t, func(t *testing.T, plain noticeAccessStore, db *sql.DB) {
				store := plain.(noteAccessStore)
				store.SetProjectPeople(test.people)
				ticket, claim := noteRun(t, store)
				noticeCheck(t, store.AnnounceLiveNotes(claim.Attempt))
				for _, author := range []string{"bob", "alice"} {
					write(t, store, Comment{ThreadID: ticket, Author: author, Body: author + " steers", SteerJobID: claim.Job.ID})
				}
				if test.change != nil {
					setAccess(t, store, *test.change)
				}
				want := []string{"bob steers", "alice steers"}
				if !test.bob {
					want = want[1:]
				}
				unread(t, db, func() error { _, err := store.TakeLiveNotes(claim.Attempt, true); return err })
				batch, err := store.TakeLiveNotes(claim.Attempt, true)
				noticeCheck(t, err)
				if got := bodies(&TicketComments{Notes: batch.Notes}); batch.Batch != 1 || !slices.Equal(got, want) {
					t.Fatalf("batch %d = %v, want %v", batch.Batch, got, want)
				}
				kept := liveEntries(t, store, ticket)["bob steers"]
				if state := map[bool]string{true: "waiting"}[test.bob]; kept.LiveState != state || kept.Delivery != "next_run" {
					t.Errorf("bob's note = %+v, want it kept with state %q", kept, state)
				}

				// The Worker asks again, after everyone but the admin lost access.
				revision := int64(0)
				if test.change != nil {
					revision = 1
				}
				setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Revision: revision, KnownAliases: []string{"widget"}, ChangedBy: "root"})
				again, err := store.TakeLiveNotes(claim.Attempt, true)
				noticeCheck(t, err)
				if got := bodies(&TicketComments{Notes: again.Notes}); again.Batch != 1 || !slices.Equal(got, want) {
					t.Errorf("asked again, batch %d = %v, want the same", again.Batch, got)
				}
				noticeCheck(t, store.AckLiveNotes(claim.Attempt, 1, true))
				if more, err := store.TakeLiveNotes(claim.Attempt, true); err != nil || more.Batch != 0 {
					t.Errorf("then %+v, %v, want nothing", more, err)
				}
			})
		})
	}
}

// The answer to a claim is lost, and a writer loses access before the Worker asks for the same claim again.
func TestPostgresClaimRetryNeedsAccessOfTheWriter(t *testing.T) {
	for _, test := range noteAccess {
		t.Run(test.name, func(t *testing.T) {
			store := postgresTicketStore(t)
			store.SetProjectPeople(test.people)
			ticket, first := noteRun(t, store)
			for _, author := range []string{"bob", "alice"} {
				write(t, store, Comment{ThreadID: ticket, Author: author, Body: author + " comments"})
			}
			noticeCheck(t, store.FinishAttempt(first.Attempt, StatusSucceeded))
			_, _, _, err := store.AdmitThreadJobAs(ticket, "again", "alice", Request{Repository: "widget", Task: "again"})
			noticeCheck(t, err)
			ask := func() (AttemptClaim, error) {
				return store.ClaimRemoteAttemptWithFolders(t.Context(), "claim", "worker", "boot", []string{"widget"}, FolderEligibility{Sandboxed: true}, false,
					[]string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
			}
			all := []string{"bob comments", "alice comments"}
			claim, err := ask()
			noticeCheck(t, err)
			if got := bodies(claim.Job.Comments); !slices.Equal(got, all) {
				t.Fatalf("the run reads %v, want %v", got, all)
			}
			want := all
			if test.change != nil {
				setAccess(t, store, *test.change)
			}
			if !test.bob {
				want = all[1:]
			}
			unread(t, store.db, func() error { _, err := ask(); return err })
			again, err := ask()
			noticeCheck(t, err)
			if got := bodies(again.Job.Comments); again.Attempt != claim.Attempt || !slices.Equal(got, want) || again.Job.Comments.Omitted != 0 {
				t.Errorf("asked again, the run reads %+v, want %v", again.Job.Comments, want)
			}
			// The admin is the only one left, so a retry has nothing from the others and says nothing about them.
			revision := int64(0)
			if test.change != nil {
				revision = 1
			}
			setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Revision: revision, KnownAliases: []string{"widget"}, ChangedBy: "root"})
			last, err := ask()
			noticeCheck(t, err)
			if test.name != "bob is the admin" && last.Job.Comments != nil {
				t.Errorf("without anyone's access the run reads %+v", last.Job.Comments)
			}
		})
	}
}

// A Worker process with its own store does not know the admin. It makes the next run, which is checked when it is handed
// out, so the instruction of an admin is not lost.
func TestPostgresAndSQLiteNextRunIsMadeWithoutPeople(t *testing.T) {
	eachNoticeAccessStore(t, func(t *testing.T, plain noticeAccessStore, _ *sql.DB) {
		store := plain.(noteAccessStore)
		ticket, claim := noteRun(t, store)
		write(t, store, Comment{ThreadID: ticket, Author: "bob", Body: "instead", Stop: true, CanStart: true, SteerJobID: claim.Job.ID})
		setAccess(t, store, limitSecret)
		noticeCheck(t, store.FinishAttempt(claim.Attempt, StatusCanceled))
		thread, err := store.GetThread(ticket)
		if err != nil || len(thread.Jobs) != 4 || thread.Jobs[3].Status != StatusQueued {
			t.Fatalf("runs = %+v, %v", thread.Jobs, err)
		}
		if _, err := store.ClaimNextAttempt(); err != ErrNoQueuedJobs {
			t.Errorf("claim = %v, want the run to wait", err)
		}
		store.SetProjectPeople(rootAdmin)
		if _, err := store.ClaimNextAttempt(); err != ErrNoQueuedJobs {
			t.Errorf("claim = %v", err)
		}
		if job, err := store.Get(thread.Jobs[3].ID); err != nil || job.Failure() != FailureAccess {
			t.Errorf("run = %s, %v, want it refused", job.Status, err)
		}
	})
}

// With nobody left who may open the ticket, no run is made, and what they wrote stays in it.
func TestPostgresAndSQLiteNextRunOfNobodyIsNotMade(t *testing.T) {
	eachNoticeAccessStore(t, func(t *testing.T, plain noticeAccessStore, _ *sql.DB) {
		store := plain.(noteAccessStore)
		store.SetProjectPeople(rootAdmin)
		ticket, claim := noteRun(t, store)
		write(t, store, Comment{ThreadID: ticket, Author: "bob", Body: "instead", Stop: true, CanStart: true, SteerJobID: claim.Job.ID})
		setAccess(t, store, limitSecret)
		noticeCheck(t, store.FinishAttempt(claim.Attempt, StatusCanceled))
		if thread, err := store.GetThread(ticket); err != nil || len(thread.Jobs) != 3 {
			t.Fatalf("%d runs, %v, want no new one", len(thread.Jobs), err)
		}
		if entries, err := store.ThreadComments(t.Context(), ticket); err != nil || len(entries) != 1 || entries[0].Delivery != "next_run" || entries[0].JobID != "" {
			t.Errorf("comments = %+v, %v", entries, err)
		}
	})
}
