package restjobs

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

var limitSecret = ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"widget"}, ChangedBy: "root"}

// eachClaim runs a test with each way a run is handed out. Only a Worker that asks the Controller can be sandboxed.
func eachClaim(t *testing.T, run func(t *testing.T, store noticeAccessStore, db *sql.DB, sandboxed bool, claim func() (string, error))) {
	eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, db *sql.DB) {
		run(t, store, db, false, func() (string, error) {
			claim, err := store.ClaimNextAttempt()
			return claim.Job.ID, err
		})
	})
	for _, sandboxed := range []bool{false, true} {
		t.Run(fmt.Sprintf("PostgreSQL Worker, sandboxed %v", sandboxed), func(t *testing.T) {
			store, claims := postgresTicketStore(t), 0
			run(t, store, store.db, sandboxed, func() (string, error) {
				claims++
				claim, err := store.ClaimRemoteAttemptWithFolders(t.Context(), fmt.Sprintf("claim-%d", claims), "worker", "boot", []string{"secret", "widget"},
					FolderEligibility{Sandboxed: sandboxed}, false, []string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
				return claim.Job.ID, err
			})
		})
	}
}

// Access is lost while a run waits in the queue. The run is not handed out, says why, and holds up nothing.
func TestPostgresAndSQLiteClaimNeedsProjectAccess(t *testing.T) {
	const handedOut, refused, waits = "handed out", "refused", "waits"
	for _, test := range []struct {
		name, person, project string
		people                ProjectPeople
		change                *ProjectAccessChange
		want                  string // From a Worker with the sandbox.
	}{
		{"nothing limited", "bob", "secret", accounts(), nil, handedOut},
		{"another project limited", "bob", "widget", accounts(), &limitSecret, handedOut},
		{"member", "alice", "secret", rootAdmin, &limitSecret, handedOut},
		{"admin", "root", "secret", rootAdmin, &limitSecret, handedOut},
		{"lost access", "bob", "secret", rootAdmin, &limitSecret, refused},
		{"account removed", "alice", "secret", accounts("bob", "root"), &limitSecret, refused},
		{"admin disabled", "root", "secret", accounts("alice"), &limitSecret, refused},
		{"admin demoted", "root", "secret", ProjectPeople{IsAdmin: func(string) bool { return false }, IsEnabled: rootAdmin.IsEnabled}, &limitSecret, refused},
		// A Worker process with its own store cannot tell who the admin is.
		{"people unknown", "root", "secret", ProjectPeople{}, &limitSecret, waits},
	} {
		t.Run(test.name, func(t *testing.T) {
			eachClaim(t, func(t *testing.T, store noticeAccessStore, db *sql.DB, sandboxed bool, claim func() (string, error)) {
				if test.people.IsAdmin != nil {
					store.SetProjectPeople(test.people)
				}
				thread, _, err := store.AdmitThreadAs("first", test.person, Request{Repository: test.project, Task: "first"})
				noticeCheck(t, err)
				next, _, err := store.AdmitThreadAs("next", "bob", Request{Repository: "widget", Task: "next"})
				noticeCheck(t, err)
				first, behind, want := thread.Jobs[0].ID, next.Jobs[0].ID, test.want
				if want == handedOut && test.change != nil && test.project == "secret" && !sandboxed {
					want = waits
				}
				if test.change != nil {
					setAccess(t, store, *test.change)
				}

				_, err = db.Exec(`ALTER TABLE factory_project_members RENAME TO hidden_members`)
				noticeCheck(t, err)
				if id, err := claim(); err == nil || errors.Is(err, ErrNoQueuedJobs) {
					t.Errorf("claim = %s, %v without knowing who may open the project", id, err)
				}
				_, err = db.Exec(`ALTER TABLE hidden_members RENAME TO factory_project_members`)
				noticeCheck(t, err)
				for _, id := range []string{first, behind} {
					if job, err := store.Get(id); err != nil || job.Status != StatusQueued {
						t.Fatalf("a failed read left %s, %v", job.Status, err)
					}
				}

				got, err := claim()
				noticeCheck(t, err)
				if want == handedOut {
					if got != first {
						t.Errorf("claimed %s, want the first run %s", got, first)
					}
					return
				}
				if got != behind {
					t.Errorf("claimed %s, want the run behind it %s", got, behind)
				}
				job, err := store.Get(first)
				noticeCheck(t, err)
				if want == waits {
					if job.Status != StatusQueued {
						t.Errorf("run = %s, want it to wait", job.Status)
					}
				} else if job.Status != StatusFailed || job.Failure() != FailureAccess || job.Failure().Reason() != "The person this run was for can no longer open this project." {
					t.Errorf("run = %s, %q, want it refused with a reason", job.Status, job.Failure())
				}
				if id, err := claim(); !errors.Is(err, ErrNoQueuedJobs) {
					t.Errorf("claimed %s, %v, want nothing more", id, err)
				}
			})
		})
	}
}

// A refused run at the end of the queue stays refused, although the claim hands out nothing.
func TestPostgresClaimNoteComment(t *testing.T) {
	s := postgresTicketStore(t)
	s.SetProjectPeople(rootAdmin)
	ctx := t.Context()
	noticeCheck(t, s.CreateNotebook(ctx, "journal", "Journal"))
	ticket, _, err := s.AdmitSessionThreadAs("only", "bob", Request{Repository: "journal", Task: "only"})
	noticeCheck(t, err)
	_, err = s.Cancel(ticket.Jobs[0].ID)
	noticeCheck(t, err)
	_, err = s.CompleteThreadAs(ticket.Thread.ID, "bob", false)
	noticeCheck(t, err)
	_, err = s.AddComment(ctx, Comment{ThreadID: ticket.Thread.ID, Key: "ask", Author: "carol", Body: "@codex explain", Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex"}}}, Reply: &ReplyPolicy{Repository: "journal", ReadyAgents: []string{"codex"}}})
	noticeCheck(t, err)
	c, err := s.ClaimRemoteAttemptWithFolders(ctx, "comment", "worker", "boot", []string{"widget"}, FolderEligibility{WorkingNotes: true}, true, []string{"codex"}, []HarnessSelection{{Agent: "codex"}})
	noticeCheck(t, err)
	if !c.WorkingNotes || c.Job.Request.Reply == nil {
		t.Fatal("not a note reply")
	}
	_, _, _, err = s.WorkingCopy(ctx, c.Attempt, "")
	noticeCheck(t, err)
	if err = s.SubmitNotes(ctx, c.Attempt, NoteResult{}); err == nil {
		t.Fatal("reply changed notes")
	}
	noticeCheck(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: "answer"}))
}

func TestPostgresClaimDatabaseNotesAfterAccessRemoved(t *testing.T) {
	s := postgresTicketStore(t)
	s.SetProjectPeople(rootAdmin)
	noticeCheck(t, s.CreateNotebook(t.Context(), "secret", "Secret"))
	ticket, _, err := s.AdmitSessionThreadAs("only", "bob", Request{Repository: "secret", Task: "only"})
	noticeCheck(t, err)
	setAccess(t, s, limitSecret)
	_, err = s.ClaimRemoteAttemptWithFolders(t.Context(), "claim", "worker", "boot", []string{"widget"}, FolderEligibility{WorkingNotes: true, Sandboxed: true}, true, nil, []HarnessSelection{{}})
	if !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatal(err)
	}
	if job, err := s.Get(ticket.Jobs[0].ID); err != nil || job.Status != StatusFailed {
		t.Fatal(job.Status, err)
	}
}

func TestPostgresAndSQLiteClaimRefusesTheLastRun(t *testing.T) {
	eachClaim(t, func(t *testing.T, store noticeAccessStore, _ *sql.DB, _ bool, claim func() (string, error)) {
		store.SetProjectPeople(rootAdmin)
		thread, _, err := store.AdmitThreadAs("only", "bob", Request{Repository: "secret", Task: "only"})
		noticeCheck(t, err)
		setAccess(t, store, limitSecret)
		if id, err := claim(); !errors.Is(err, ErrNoQueuedJobs) {
			t.Errorf("claimed %s, %v", id, err)
		}
		setAccess(t, store, ProjectAccessChange{Alias: "secret", Revision: 1, ChangedBy: "root"})
		if job, err := store.Get(thread.Jobs[0].ID); err != nil || job.Status != StatusFailed {
			t.Errorf("run = %s, %v, want it refused", job.Status, err)
		}
		if id, err := claim(); !errors.Is(err, ErrNoQueuedJobs) {
			t.Errorf("claimed %s, %v after the access came back", id, err)
		}
	})
}

// A run of an open project reads its whole ticket, so a run of a limited project on it closes it. The same goes for an
// agent that answers a comment there.
func TestPostgresAndSQLiteClaimChecksTheWholeTicket(t *testing.T) {
	for _, reply := range []bool{false, true} {
		for _, person := range []string{"alice", "bob"} {
			t.Run(fmt.Sprintf("%s, reply %v", person, reply), func(t *testing.T) {
				eachClaim(t, func(t *testing.T, store noticeAccessStore, _ *sql.DB, _ bool, claim func() (string, error)) {
					if reply && strings.HasSuffix(t.Name(), "/PostgreSQL") {
						return // There only a Worker claims a run that names an agent.
					}
					store.SetProjectPeople(rootAdmin)
					holder := person
					if reply {
						holder = "carol" // A comment from the holder of a stopped ticket starts a run instead.
					}
					ticket, _, err := store.AdmitThreadAs("mixed", holder, Request{Repository: "widget", Task: "first"})
					noticeCheck(t, err)
					_, err = store.Cancel(ticket.Jobs[0].ID)
					noticeCheck(t, err)
					follow := func(key, repository string) string {
						_, run, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, key, holder, Request{Repository: repository, Task: key})
						noticeCheck(t, err)
						return run.ID
					}
					_, err = store.Cancel(follow("limited", "secret"))
					noticeCheck(t, err)
					if reply {
						_, err := store.AddComment(t.Context(), Comment{ThreadID: ticket.Thread.ID, Key: "ask", Author: person, Body: "@codex",
							Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex"}}}, Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex"}}})
						noticeCheck(t, err)
					} else {
						follow("open", "widget")
					}
					setAccess(t, store, limitSecret)
					id, err := claim()
					if person == "alice" && err != nil || person == "bob" && !errors.Is(err, ErrNoQueuedJobs) {
						t.Errorf("claimed %q, %v", id, err)
					}
				})
			})
		}
	}
}

func TestPostgresClaimLimitedDatabaseNotes(t *testing.T) {
	s := postgresTicketStore(t)
	s.SetProjectPeople(rootAdmin)
	noticeCheck(t, s.CreateNotebook(t.Context(), "secret", "Secret"))
	setAccess(t, s, limitSecret)
	ticket, _, err := s.AdmitSessionThreadAs("only", "root", Request{Repository: "secret", Task: "only"})
	noticeCheck(t, err)
	claim := func(id string, sandboxed bool) (AttemptClaim, error) {
		return s.ClaimRemoteAttemptWithFolders(t.Context(), id, "worker", "boot", []string{"widget"}, FolderEligibility{WorkingNotes: true, Sandboxed: sandboxed}, true, nil, []HarnessSelection{{}})
	}
	if _, err = claim("open", false); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatal("a Worker without a sandbox got limited notes:", err)
	}
	if job, err := s.Get(ticket.Jobs[0].ID); err != nil || job.Status != StatusQueued {
		t.Fatal(job.Status, err)
	}
	if got, err := claim("boxed", true); err != nil || !got.WorkingNotes {
		t.Fatal(got.WorkingNotes, err)
	}
}
