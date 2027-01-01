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

// Only a Worker that can use what the ticket asks for gets it, and a ticket it cannot use holds up nothing behind it.
func TestPostgresClaimNoteSources(t *testing.T) {
	const documents, research = 1, 2
	for _, test := range []struct {
		name    string
		request Request
		needs   int
	}{
		{"documents", Request{Sources: []string{"a.pdf"}}, documents},
		{"web research", Request{WebResearch: true}, research},
		{"both", Request{Sources: []string{"a.pdf", "b.txt"}, WebResearch: true}, documents | research},
	} {
		for can := range 4 {
			t.Run(fmt.Sprintf("%s, able %d", test.name, can), func(t *testing.T) {
				s := postgresTicketStore(t)
				noticeCheck(t, s.CreateNotebook(t.Context(), "journal", "Journal"))
				request := test.request
				request.Repository, request.Task = "journal", "first"
				first, _, err := s.AdmitSessionThreadAs("first", "alice", request)
				noticeCheck(t, err)
				next, _, err := s.AdmitSessionThreadAs("next", "alice", Request{Repository: "journal", Task: "next"})
				noticeCheck(t, err)
				take := func(key string, can int) (AttemptClaim, error) {
					return s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, FolderEligibility{WorkingNotes: true, NoteSources: can&documents != 0, NoteResearch: can&research != 0}, true, nil, []HarnessSelection{{}})
				}
				claim, err := take("claim", can)
				noticeCheck(t, err)
				if can&test.needs != test.needs {
					if claim.Job.ID != next.Jobs[0].ID {
						t.Fatal("a Worker got a ticket it cannot use")
					}
					return
				}
				if claim.Job.ID != first.Jobs[0].ID || !claim.WorkingNotes {
					t.Fatal("an able Worker did not get the ticket")
				}
				if again, err := take("claim", can); err != nil || again.Attempt.OwnerToken != claim.Attempt.OwnerToken {
					t.Fatal("repeated claim", err)
				}
				if _, err := take("claim", 0); !errors.Is(err, ErrRemoteClaimConflict) {
					t.Fatal("the Worker went back to an older version", err)
				}
			})
		}
	}
}

// What a run may read is what its own ticket names, whatever the Worker asks for.
func TestPostgresWorkingSourceIsTheTicketsOwn(t *testing.T) {
	s := postgresTicketStore(t)
	s.SetProjectPeople(rootAdmin)
	ctx := t.Context()
	for _, book := range []string{"secret", "widget"} {
		noticeCheck(t, s.CreateNotebook(ctx, book, book))
		for i, name := range []string{"named.txt", "other.txt", "gone.txt"} {
			file := NoteFile{Notebook: book, Kind: NoteSource, Name: name, MediaType: "text/plain", Size: 1, SHA256: strings.Repeat("a", 64)}
			if book == "widget" {
				file.Key = strings.Repeat(fmt.Sprint(i+4), 31) + "b"
			} else {
				file.Key = strings.Repeat(fmt.Sprint(i), 31) + "a"
			}
			noticeCheck(t, s.BeginNoteFile(ctx, file))
			noticeCheck(t, s.PublishNoteFile(ctx, file.Key))
			if name == "gone.txt" {
				noticeCheck(t, s.DeleteNoteFile(ctx, book, file.Key))
			}
		}
	}
	able := FolderEligibility{WorkingNotes: true, NoteSources: true, NoteResearch: true, Sandboxed: true}
	_, _, err := s.AdmitSessionThreadAs("ticket", "alice", Request{Repository: "secret", Task: "use it", Sources: []string{"named.txt", "gone.txt"}})
	noticeCheck(t, err)
	claim, err := s.ClaimRemoteAttemptWithFolders(ctx, "claim", "worker", "boot", []string{"widget"}, able, true, nil, []HarnessSelection{{}})
	noticeCheck(t, err)
	if file, err := s.WorkingSource(ctx, claim.Attempt, "named.txt"); err != nil || file.Notebook != "secret" {
		t.Fatal("the ticket's own document", file, err)
	}
	for _, name := range []string{"other.txt", "gone.txt", "missing.txt", ""} {
		if _, err := s.WorkingSource(ctx, claim.Attempt, name); err == nil {
			t.Errorf("read %q", name)
		}
	}
	if _, err := s.WorkingResearch(ctx, claim.Attempt); err == nil {
		t.Error("kept a web page that nobody asked for")
	}
	for _, change := range []func(*AttemptHandle){
		func(a *AttemptHandle) { a.OwnerToken = strings.Repeat("0", 64) },
		func(a *AttemptHandle) { a.WorkerID = "other" },
		func(a *AttemptHandle) { a.BootID = "other" },
		func(a *AttemptHandle) { a.Generation++ },
	} {
		stranger := claim.Attempt
		change(&stranger)
		if _, err := s.WorkingSource(ctx, stranger, "named.txt"); err == nil {
			t.Error("another Worker read the document")
		}
	}
	limited := limitSecret
	limited.Members = []string{"carol"}
	setAccess(t, s, limited)
	if _, err := s.WorkingSource(ctx, claim.Attempt, "named.txt"); err == nil {
		t.Error("read after the person lost access")
	}
}

// A result that waited to be combined when its notes moved is only in the old folder.
func TestPostgresClaimEndsOldCombine(t *testing.T) {
	s := postgresTicketStore(t)
	const result = "22222222-2222-4222-8222-222222222222"
	admit := func(key, project string) Snapshot {
		job, _, err := s.AdmitAs(key, "alice", Request{Repository: project, Task: "combine", Combine: &Combine{Result: result, Original: result, Request: "text"}})
		noticeCheck(t, err)
		return job
	}
	moved, moving, folder := admit("moved", "journal"), admit("moving", "garden"), admit("folder", "plan")
	noticeCheck(t, s.CreateNotebook(t.Context(), "journal", "Journal"))
	noticeCheck(t, s.CreateNotebook(t.Context(), "garden", "Garden"))
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state='copying' WHERE notebook='garden'`)
	noticeCheck(t, err)
	// Any Worker that asks for work ends it, also one that knows nothing of database notes.
	_, err = s.ClaimRemoteAttemptWithFolders(t.Context(), "claim", "worker", "boot", []string{"widget"}, FolderEligibility{}, true, nil, []HarnessSelection{{}})
	if !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatal(err)
	}
	job, err := s.Get(moved.ID)
	noticeCheck(t, err)
	if job.Status != StatusFailed || job.Failure() != FailureOldCombine || !strings.Contains(job.Failure().Reason(), "Ask for the change again") {
		t.Errorf("old combine = %s, %q", job.Status, job.Failure())
	}
	for _, other := range []string{moving.ID, folder.ID} {
		if job, err := s.Get(other); err != nil || job.Status != StatusQueued {
			t.Errorf("a combine in a folder = %s, %v", job.Status, err)
		}
	}
}
