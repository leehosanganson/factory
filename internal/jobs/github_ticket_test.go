package restjobs

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestGitHubTaskLists(t *testing.T) {
	report := GitHubIssue{Body: "1. [x] first\n   1) [ ] nested\n      - [X] deep\n\nExamples:\n\n    1. [ ] example\n\n~~~~\n1. [ ] example\n~~~\n2) [ ] example\n~~~~"}
	lines := report.Criteria()
	if len(lines) != 3 || lines[0].Text != "first" || !lines[0].Checked || lines[1].Text != "nested" || lines[1].Checked || lines[2].Text != "deep" || !lines[2].Checked {
		t.Fatalf("criteria: %+v", lines)
	}
}

func raceGitHubTicket(t *testing.T, store ThreadStore) string {
	t.Helper()
	report := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", Body: "old", State: "open"}
	results := make(chan ThreadSnapshot, 2)
	for _, person := range []string{"alice", "bob"} {
		go func() {
			s, _, err := store.CreateTicketAs("import-"+person, person, Ticket{Repository: "widget", Backlog: true, Task: "quoted", GitHub: &report})
			if err != nil {
				t.Error(err)
			}
			results <- s
		}()
	}
	a, b := <-results, <-results
	if a.Thread.ID == "" || a.Thread.ID != b.Thread.ID || a.Thread.GitHub == nil || !a.Thread.Backlog || a.Thread.Owner != "" || len(a.Jobs) != 0 || SnapshotTitle(a) != "Fix" {
		t.Fatal("expected one idle ticket")
	}
	github := store.(GitHubTicketStore)
	ids, err := github.DueGitHubTickets(t.Context(), time.Now().Add(time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != a.Thread.ID {
		t.Fatalf("due: %v %v", ids, err)
	}
	next := report
	next.Title = "Edited"
	next.Version = "revision"
	next.State = "closed"
	if err := github.RefreshGitHubTicket(t.Context(), a.Thread.ID, report, next, "new quoted"); err != nil {
		t.Fatal(err)
	}
	if err := github.RefreshGitHubTicket(t.Context(), a.Thread.ID, report, report, "stale"); err != nil {
		t.Fatal(err)
	}
	checkGitHubTicket(t, store, a.Thread.ID)
	return a.Thread.ID
}
func checkGitHubTicket(t *testing.T, store ThreadStore, id string) {
	t.Helper()
	projects, err := store.(GitHubTicketStore).GitHubTicketProjects(t.Context())
	if err != nil || projects["widget"] != "octo/widget" {
		t.Fatalf("lost reserved name: %v %v", projects, err)
	}
	s, err := store.GetThread(id)
	if err != nil || s.Thread.GitHub == nil || s.Thread.GitHub.State != "closed" || SnapshotTitle(s) != "Edited" || s.Thread.Task != "new quoted" {
		t.Fatalf("missing update: %v", err)
	}
}
func TestPostgresGitHubIssueSteps(t *testing.T) {
	for _, action := range []string{"start", "check again", "send back", "replace checker", "board"} {
		t.Run(action, func(t *testing.T) {
			s := postgresTicketStore(t)
			ctx := t.Context()
			issue := GitHubIssue{ID: 123, Number: 42, Repository: "octo/widget", Title: "Fix", Body: "- [ ] old", State: "open", Version: "v1"}
			ticket, _, err := s.CreateTicketAs("import", "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: &issue, Sessions: true})
			must(t, err)
			id := ticket.Thread.ID
			attempt := 0
			claim := func(agent string) AttemptClaim {
				attempt++
				c, err := s.ClaimRemoteAttemptWithFolders(ctx, fmt.Sprintf("claim-%d", attempt), "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
				must(t, err)
				return c
			}
			if action != "start" {
				_, err = s.StartTicketSteps(id, "pair", "alice", false, "builder", "tester", (&ShownAssignment{}).WithIssueReview(issue.Version))
				must(t, err)
				if action == "check again" || action == "send back" {
					build := claim("builder")
					must(t, s.FinishRemoteAttempt(build.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built", Changes: []ChangedFile{{Path: "note.md", Added: 1}}}))
					check := claim("tester")
					must(t, s.FinishRemoteAttempt(check.Attempt, StatusSucceeded, VerificationEvidence{Reply: `{"answer":"good","results":[{"id":"github-0","passed":true,"proof":"Saw note"}]}`}))
					snap, err := s.GetThread(id)
					must(t, err)
					if snap.ReviewDecision().JobID != build.Job.ID {
						t.Fatal("passing check did not allow approval")
					}
				}
			}
			updated := issue
			updated.Version, updated.Body, updated.Changed = "v2", "- [ ] revised", true
			must(t, s.RefreshGitHubTicket(ctx, id, issue, updated, "revised quote"))
			snap, err := s.GetThread(id)
			must(t, err)
			if snap.ReviewDecision().JobID != "" {
				t.Fatal("approval survived a report edit")
			}
			act := func(version string) error {
				shown := (&ShownAssignment{Agent: snap.Thread.Agent, Owner: snap.Thread.Owner, Step: snap.activeStep(), Revision: snap.Thread.OwnerRevision()}).WithIssueReview(version)
				var err error
				switch action {
				case "send back":
					_, err = s.StartTicketStepsWithFeedback(id, "next", "alice", false, "builder", "tester", "Fix the note", shown)
				case "start":
					_, err = s.StartTicketSteps(id, "next", "alice", false, "builder", "tester", shown)
				case "check again":
					_, _, _, err = s.AdmitThreadJobAs(id, "next", "alice", Request{Repository: "widget", Task: "revised quote", IssueVersion: version})
				case "replace checker":
					_, err = s.ChangeTicketStep(ctx, id, "alice", false, shown.Step, "check", "tester", "other", shown)
				case "board":
					_, err = s.AssignTicketAs(id, "next", "alice", false, "other", true, AssignmentChange{Shown: shown})
				}
				return err
			}
			for _, version := range []string{"", issue.Version} {
				if err := act(version); !errors.Is(err, ErrIssueChanged) {
					t.Fatalf("review %q: %v", version, err)
				}
			}
			must(t, act(updated.Version))
			later := updated
			later.Version, later.Body = "v3", "- [ ] later"
			must(t, s.RefreshGitHubTicket(ctx, id, updated, later, "later quote"))
			agent := "builder"
			if action == "board" {
				agent = "other"
			} else if action == "check again" {
				agent = "tester"
			}
			c := claim(agent)
			want := "revised quote"
			if action == "replace checker" {
				want = "quoted"
			} else if action == "send back" {
				want += "\n\nFollow-up:\nFix the note"
			}
			if c.Job.Request.Agent != agent || c.Job.Request.WorkerTask() != want {
				t.Fatalf("got %s: %s", c.Job.Request.Agent, c.Job.Request.WorkerTask())
			}
		})
	}
}

// A plain comment starts nothing while a person has the check, so neither a
// changed nor a closed issue may hold it back.
func TestPostgresGitHubIssueCommentOnPersonsTurn(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	issue := GitHubIssue{ID: 123, Number: 42, Repository: "octo/widget", Title: "Fix", Body: "- [ ] old", State: "open", Version: "v1"}
	ticket, _, err := s.CreateTicketAs("import", "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: &issue, Sessions: true})
	must(t, err)
	id := ticket.Thread.ID
	_, err = s.StartTicketSteps(id, "pair", "alice", false, "builder", "tester", (&ShownAssignment{}).WithIssueReview(issue.Version))
	must(t, err)
	snap, err := s.GetThread(id)
	must(t, err)
	shown := (&ShownAssignment{Agent: snap.Thread.Agent, Owner: snap.Thread.Owner, Step: snap.activeStep(), Revision: snap.Thread.OwnerRevision()}).WithIssueReview(issue.Version)
	_, err = s.ChangeTicketStep(ctx, id, "alice", false, shown.Step, "check", "tester", OwnerStep, shown)
	must(t, err)
	comment := func(key string) Comment {
		return Comment{ThreadID: id, Key: key, Author: "alice", Body: "Looks close.", Agent: "builder", CanStart: true, IssueVersion: issue.Version}
	}
	snap, err = s.GetThread(id)
	must(t, err)
	if !comment("").ReachesAgent(snap) {
		t.Fatal("a comment during the build is read by the next run")
	}
	build, err := s.ClaimRemoteAttemptWithFolders(ctx, "claim", "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{"builder"}, []HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
	must(t, err)
	must(t, s.FinishRemoteAttempt(build.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built", Changes: []ChangedFile{{Path: "note.md", Added: 1}}}))
	closed := issue
	closed.Version, closed.State, closed.Changed = "v2", "closed", true
	must(t, s.RefreshGitHubTicket(ctx, id, issue, closed, "quoted"))
	snap, err = s.GetThread(id)
	must(t, err)
	if snap.StepTurn() != PersonTurn || comment("").ReachesAgent(snap) {
		t.Fatalf("turn %q, comment reaches an agent: %v", snap.StepTurn(), comment("").ReachesAgent(snap))
	}
	entry, err := s.AddComment(ctx, comment("plain"))
	must(t, err)
	after, err := s.GetThread(id)
	must(t, err)
	if entry.Delivery != "none" || len(after.Jobs) != len(snap.Jobs) {
		t.Fatalf("delivery %q, jobs %d then %d", entry.Delivery, len(snap.Jobs), len(after.Jobs))
	}
}

func TestPostgresGitHubTicketAssignmentChecksLockedVersion(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		initial := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", State: "open", Version: "v1"}
		ticket, _, err := store.CreateTicketAs("issue", "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: &initial})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Thread.ID
		updated := initial
		updated.Version = "v2"
		updated.Changed = true
		if err := store.(GitHubTicketStore).RefreshGitHubTicket(t.Context(), id, initial, updated, "updated"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true, initial.Version); err != ErrIssueChanged {
			t.Fatalf("stale start: %v", err)
		}
		assignment, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true, updated.Version)
		if err != nil || assignment.Job == nil || assignment.Job.Request.Task != "updated" || assignment.Thread.Thread.GitHub.Changed || len(assignment.Thread.Jobs) != 1 {
			t.Fatalf("current start: %v", err)
		}
	})
}

func TestPostgresGitHubTicketReconnected(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		ctx := t.Context()
		github := store.(GitHubTicketStore)
		report := GitHubIssue{ID: 123, Repository: "Octo/widget", Number: 42, Title: "Fix", State: "open", Version: "v1"}
		ticket := Ticket{Repository: "widget", Task: "quoted", GitHub: &report}
		s, _, err := store.CreateTicketAs("issue", "alice", ticket)
		if err != nil {
			t.Fatal(err)
		}
		id := s.Thread.ID
		projects, err := github.GitHubTicketProjects(ctx)
		if err != nil || projects["widget"] != "octo/widget" {
			t.Fatalf("reserved names: %v %v", projects, err)
		}
		report.Repository = "octo/Widget"
		replayed, replay, err := store.CreateTicketAs("again", "bob", ticket)
		if err != nil || !replay || replayed.Thread.ID != id {
			t.Fatalf("duplicate import: %v", err)
		}
		start, err := store.AssignThreadAgentAs(id, "fresh", "alice", false, "codex", true, report.Version)
		if err != nil || start.Job == nil || start.Job.Request.Repository != "widget" {
			t.Fatalf("reconnected start: %v", err)
		}
		if _, err := store.GetThreadForRepositories(id, []string{"widget-2"}); err != ErrNotFound {
			t.Fatal("historical job exposed report")
		}
		page, err := store.ListThreadsForRepositories(ctx, []string{"widget"}, OpenProjects{Aliases: []string{"widget"}}, 0, 0, 10)
		if err != nil || len(page.Threads) != 1 {
			t.Fatalf("missing ticket for project reader: %v", err)
		}
	})
}

func TestPostgresGitHubTicketCancelsWaitingStart(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		ctx := t.Context()
		report := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", State: "open", Version: "v1"}
		ticket, _, err := store.CreateTicketAs("issue", "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: &report})
		if err != nil {
			t.Fatal(err)
		}
		blocker, _, err := store.CreateTicketAs("check", "alice", Ticket{Repository: "widget", Task: "Check"})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Thread.ID
		if err := store.SetBlockerAs(id, blocker.Thread.ID, "alice", false, true); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true, report.Version); err != nil {
			t.Fatal(err)
		}
		if err := store.SetBlockerAs(id, blocker.Thread.ID, "alice", false, false); err != nil {
			t.Fatal(err)
		}
		ready, err := store.ReadyStarts(ctx)
		if err != nil || len(ready) != 1 {
			t.Fatalf("waiting starts: %v, %v", ready, err)
		}
		closed := report
		closed.State = "closed"
		github := store.(GitHubTicketStore)
		if err := github.RefreshGitHubTicket(ctx, id, report, closed, "quoted"); err != nil {
			t.Fatal(err)
		}
		if err := github.RefreshGitHubTicket(ctx, id, closed, report, "quoted"); err != nil {
			t.Fatal(err)
		}
		if err := store.ReleaseStart(ready[0], ""); err != nil {
			t.Fatal(err)
		}
		snap, err := store.GetThread(id)
		if err != nil || len(snap.Jobs) != 0 {
			t.Fatalf("a reopened issue must not start from an earlier assignment: %v, %v", snap.Jobs, err)
		}
	})
}

func TestPostgresGitHubTicketActions(t *testing.T) {
	eachBlockerStoreWith(t, workConfig(), func(t *testing.T, s blockerTestStore) {
		ctx := t.Context()
		w := workTickets{store: s}
		number := 0
		for _, tc := range []struct{ state, action string }{
			{"todo", "work"}, {"todo", "start"}, {"working", "assign"}, {"question", "assign"}, {"question", "answer"},
			{"review", "send back"}, {"review", "approve"}, {"review", "assign"}, {"sent back", "assign"}, {"done", "comment"},
		} {
			for _, edited := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/edited=%t", tc.state, tc.action, edited), func(t *testing.T) {
					w.t = t
					number++
					i := GitHubIssue{ID: int64(number), Number: number, Repository: "octo/bakery", State: "open", Version: "v1", Title: "Fix"}
					made, _, err := s.CreateTicketAs(fmt.Sprint(number), "alice", Ticket{Repository: "bakery", Task: "quoted", GitHub: &i})
					if err != nil {
						t.Fatal(err)
					}
					id := made.Thread.ID
					var job string
					var running AttemptHandle
					if tc.state != "todo" {
						started, err := s.AssignThreadAgentAs(id, "first", "alice", false, "codex", true, i.Version)
						if err != nil {
							t.Fatal(err)
						}
						job = started.Job.ID
						switch tc.state {
						case "question":
							w.end(StatusSucceeded, "Which day?")
						case "working":
							running = w.claim()
						default:
							w.end(StatusSucceeded, "")
						}
					}
					if tc.state == "sent back" {
						if _, err := s.AddComment(ctx, Comment{ThreadID: id, Author: "alice", Body: "again", Key: "again", CanStart: true}); err != nil {
							t.Fatal(err)
						}
					}
					if tc.state == "done" {
						w.complete(id)
					}
					version := i.Version
					if edited {
						next := i
						next.Version, next.Body, next.Changed = "v2", "new report", true
						version = next.Version
						if err := s.(GitHubTicketStore).RefreshGitHubTicket(ctx, id, i, next, "edited"); err != nil {
							t.Fatal(err)
						}
					}
					act := func(v string) error {
						switch tc.action {
						case "work":
							_, err := s.SetThreadWorkingAs(id, "alice", false, true, (&ShownAssignment{}).WithIssueReview(v))
							return err
						case "assign", "start":
							_, err := s.AssignThreadAgentAs(id, "act", "alice", false, "claude", true, v)
							return err
						case "approve":
							_, err := s.CompleteLatestThreadAs(id, "alice", false, job, v)
							return err
						default:
							entry, err := s.AddComment(ctx, Comment{ThreadID: id, Key: "act", Author: "alice", Body: "Monday", CanStart: true, IssueVersion: v})
							wantStart := tc.action == "answer" || tc.action == "send back"
							if err == nil && (entry.JobID != "") != wantStart {
								t.Fatalf("unexpected job %q", entry.JobID)
							}
							return err
						}
					}
					if edited {
						if tc.state != "done" {
							if err := act(i.Version); err != ErrIssueChanged {
								t.Fatalf("stale review: %v", err)
							}
						}
						if tc.state == "question" || tc.state == "review" {
							_, err := s.AddComment(ctx, Comment{ThreadID: id, Key: "agent", Author: "alice", Via: "helper", Body: "Monday", CanStart: true, IssueVersion: version})
							if err != ErrIssueChanged {
								t.Fatalf("agent review: %v", err)
							}
						}
					}
					if err := act(version); err != nil {
						t.Fatal(err)
					}
					snap, err := s.GetThread(id)
					if err != nil || snap.Thread.GitHub.Changed != (edited && tc.state == "done") || snap.Thread.GitHub.Version != version {
						t.Fatalf("review: %+v %v", snap.Thread.GitHub, err)
					}
					if (snap.Thread.CompletedAt != nil) != (tc.action == "approve" || tc.state == "done") {
						t.Fatal("wrong completion")
					}
					if tc.state == "working" {
						if err := s.FinishAttempt(running, StatusSucceeded); err != nil {
							t.Fatal(err)
						}
					}
					if len(snap.Jobs) > 0 && snap.Jobs[len(snap.Jobs)-1].Status == StatusQueued {
						w.end(StatusSucceeded, "")
					}
					if snap.Thread.CompletedAt == nil {
						if _, _, _, err := s.AdmitThreadJobAs(id, "continue", "alice", Request{Repository: "bakery", Task: "continue"}); err != nil {
							t.Fatal(err)
						}
						w.end(StatusSucceeded, "")
					}
				})
			}
		}
	})
}

func TestPostgresGitHubTicketStarts(t *testing.T) {
	cfg := testConfig()
	cfg.MaxRecords, cfg.QueueCapacity = 100, 40
	eachBlockerStoreWith(t, cfg, func(t *testing.T, s blockerTestStore) {
		ctx := t.Context()
		pg, postgres := s.(*PostgresStore)
		sqlite, isSQLite := s.(*SQLiteStore)
		var number int
		for _, kind := range []string{"assignment", "handoff", "comment", "direct", "release", "retry", "schedule"} {
			if kind == "handoff" && !postgres || kind == "schedule" && !postgres && !isSQLite {
				continue
			}
			for _, state := range []string{"never", "reviewed", "changed", "closed"} {
				t.Run(kind+"/"+state, func(t *testing.T) {
					number++
					issue := GitHubIssue{ID: int64(number), Number: number, Repository: "octo/widget", State: "open", Version: "v1", Title: "Fix"}
					create := func(key string, report *GitHubIssue) string {
						ticket, _, err := s.CreateTicketAs(fmt.Sprintf("%s-%d", key, number), "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: report})
						if err != nil {
							t.Fatal(err)
						}
						return ticket.Thread.ID
					}
					id := create("issue", &issue)
					// A blocked assignment lets a person review without creating a first job.
					var waiting PendingStart
					if state != "never" || kind == "release" {
						blocker := create("blocker", nil)
						if err := s.SetBlockerAs(id, blocker, "alice", false, true); err != nil {
							t.Fatal(err)
						}
						var review []string
						if state != "never" {
							review = []string{issue.Version}
						}
						_, err := s.AssignThreadAgentAs(id, "review", "alice", false, "codex", true, review...)
						if state == "never" && errors.Is(err, ErrIssueChanged) {
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						if err := s.SetBlockerAs(id, blocker, "alice", false, false); err != nil {
							t.Fatal(err)
						}
						ready, err := s.ReadyStarts(ctx)
						if err != nil || len(ready) != 1 {
							t.Fatalf("waiting: %v %v", ready, err)
						}
						waiting = ready[0]
					}
					if kind != "release" {
						if _, err := s.AssignThreadAgentAs(id, "choose", "alice", false, "codex", false); err != nil {
							t.Fatal(err)
						}
					}
					if state == "changed" || state == "closed" {
						snap, err := s.GetThread(id)
						if err != nil {
							t.Fatal(err)
						}
						old := *snap.Thread.GitHub
						next := old
						if state == "changed" {
							next.Version = "v2"
						} else {
							next.State = "closed"
						}
						if err := s.(GitHubTicketStore).RefreshGitHubTicket(ctx, id, old, next, "edited"); err != nil {
							t.Fatal(err)
						}
					}
					var err error
					switch kind {
					case "assignment":
						_, err = s.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true)
					case "handoff":
						tx, e := pg.db.BeginTx(ctx, nil)
						if e != nil {
							t.Fatal(e)
						}
						defer tx.Rollback()
						reason, e := pg.giveTicketTx(ctx, tx, HandInAssignment{ThreadID: id, Actor: "alice", Repository: "widget", Agent: "codex", Name: "Builder"}, 0)
						if e != nil {
							t.Fatal(e)
						}
						if reason != "" && reason != "a person must start a GitHub issue" {
							t.Fatal(reason)
						}
						err = tx.Commit()
					case "comment":
						_, err = s.AddComment(ctx, Comment{ThreadID: id, Author: "alice", Via: "helper", Agent: "codex", Key: "comment", Body: "continue", CanStart: true})
					case "direct", "retry":
						req := Request{Repository: "widget", Task: "run"}
						_, _, _, err = s.AdmitThreadJobAs(id, "direct", "alice", req)
						if kind == "retry" {
							_, _, _, err = s.AdmitThreadJobAs(id, "direct", "alice", req)
						}
					case "release":
						err = s.ReleaseStart(waiting, "")
					case "schedule":
						// Schedules normally create a fresh ticket. Exercise their admission on an imported one.
						var store scheduleTickets
						var db *sql.DB
						if postgres {
							store, db = pg, pg.db
						} else {
							store, db = sqlite, sqlite.db
						}
						tx, e := db.BeginTx(ctx, nil)
						if e != nil {
							t.Fatal(e)
						}
						defer tx.Rollback()
						_, err = store.admitMemberTx(ctx, tx, id, "alice", "alice", ticketRequest("widget", "run", "codex"), 1)
						if err == nil {
							err = tx.Commit()
						} else {
							tx.Rollback()
						}
					}
					if err != nil && !errors.Is(err, ErrIssueChanged) {
						t.Fatal(err)
					}
					want := 0
					if state == "reviewed" {
						want = 1
					}
					snap, e := s.GetThread(id)
					if e != nil || len(snap.Jobs) != want {
						t.Fatalf("jobs=%d, want %d, admission=%v read=%v", len(snap.Jobs), want, err, e)
					}
				})
			}
		}
	})
}

func TestGitHubTicketMemory(t *testing.T) { raceGitHubTicket(t, testManager(t, testConfig())) }
func TestGitHubTicketSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "tickets.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	id := raceGitHubTicket(t, store)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	again, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer again.CloseStore()
	checkGitHubTicket(t, again, id)
}
func TestPostgresGitHubTicket(t *testing.T) { raceGitHubTicket(t, postgresTicketStore(t)) }
