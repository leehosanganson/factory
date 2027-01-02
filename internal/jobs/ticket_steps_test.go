package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// Local stores do not start worker pairs. Seed an active pair to exercise
// their member admission paths independently of worker availability.
func TestTicketStepLocalAdmission(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var store ThreadStore
			if backend == "memory" {
				m := testManager(t, testConfig())
				defer m.Close()
				store = m
			} else {
				s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "steps.db"), testConfig())
				if err != nil {
					t.Fatal(err)
				}
				defer s.CloseStore()
				store = s
			}
			req := ticketRequest("widget", "Build", "builder")
			snap, _, err := store.AdmitThreadAs("ticket", "alice", req)
			if err != nil {
				t.Fatal(err)
			}
			id := snap.Thread.ID
			switch s := store.(type) {
			case *LocalManager:
				s.mu.Lock()
				s.threads[id].paired = true
				s.mu.Unlock()
			case *SQLiteStore:
				if _, err := s.db.Exec(`INSERT INTO factory_ticket_steps(job_id,kind,builder,checker,round) VALUES(?,'build','builder','tester',1)`, snap.Jobs[0].ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, _, err := store.AdmitThreadJobAs(id, "second", "alice", req); !errors.Is(err, ErrStepActive) {
				t.Fatalf("second admission: %v", err)
			}
			if _, err := store.Cancel(snap.Jobs[0].ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.AssignTicketAs(id, "assign", "alice", false, "tester", true, AssignmentChange{NoPublish: true}); !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("no_publish assignment after a step: %v", err)
			}
			req.NoPublish = true
			if _, _, _, err := store.AdmitThreadJobAs(id, "new", "alice", req); !errors.Is(err, ErrInvalidTransition) {
				t.Errorf("no_publish follow-up after a step: %v", err)
			}
		})
	}
}

func TestTicketStepProof(t *testing.T) {
	criteria := &criteriaRun{Lines: []criterionAtClaim{{ID: "first", Revision: 2}, {ID: "second", Revision: 1}}}
	first := `{"id":"first","passed":true,"proof":"go test"}`
	second := `{"id":"second","passed":false,"proof":"missing link"}`
	for _, tc := range []struct {
		answer, results string
		valid           bool
	}{
		{"good", "", false}, {"good", first, false}, {"good", first + "," + first, false}, {"good", first + "," + second, false}, {"needs_changes", second + "," + first, true}, {"maybe", second + "," + first, false}, {"needs_changes", strings.Replace(second, "missing link", strings.Repeat("x", 2049), 1) + "," + first, false},
	} {
		got := parseCheck(VerificationEvidence{Reply: fmt.Sprintf(`{"answer":%q,"results":[%s]}`, tc.answer, tc.results)}, criteria)
		if (got != nil) != tc.valid {
			t.Fatalf("%s %s: %+v", tc.answer, tc.results, got)
		}
	}
}

func TestTicketStepDuplicateFields(t *testing.T) {
	for _, reply := range []string{
		`{"answer":"needs_changes","answer":"good","results":[]}`,
		`{"answer":"needs_changes","Answer":"good","results":[]}`,
		`{"answer":"good","results":[null],"results":[]}`,
	} {
		if parseCheck(VerificationEvidence{Reply: reply}, nil) != nil {
			t.Errorf("accepted %s", reply)
		}
	}
	criteria := &criteriaRun{Lines: []criterionAtClaim{{ID: "one"}}}
	if parseCheck(VerificationEvidence{Reply: `{"answer":"good","results":[{"id":"one","passed":false,"p\u0061ssed":true,"proof":"yes"}]}`}, criteria) != nil {
		t.Error("accepted conflicting passes")
	}
}

func TestPostgresTicketStepUpgrade(t *testing.T) {
	check := func(t *testing.T, s discussionStore, db *sql.DB, ledger string, migrate func(context.Context) error) {
		id := boardTicket(t, s, "existing")
		for _, stmt := range append(rewindTicketSteps(ledger == "factory_rest_schema_migrations"), `DELETE FROM `+ledger+` WHERE name LIKE '%ticket_steps.sql'`) {
			_, err := db.Exec(stmt)
			must(t, err)
		}
		must(t, migrate(t.Context()))
		var count int
		must(t, db.QueryRow(`SELECT count(*) FROM factory_ticket_steps`).Scan(&count))
		snap, err := s.GetThread(id)
		must(t, err)
		if count != 0 || snap.Thread.Task != "existing" {
			t.Fatal("upgrade changed an existing ticket")
		}
	}
	t.Run("sqlite", func(t *testing.T) {
		s := openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "upgrade.db"))
		check(t, s, s.db, "factory_schema_migrations", s.migrate)
	})
	t.Run("postgres", func(t *testing.T) {
		s := postgresTicketStore(t)
		check(t, s, s.db, "factory_rest_schema_migrations", s.migrate)
	})
}

func TestPostgresTicketStepQueuedPairs(t *testing.T) {
	for _, build := range []string{strings.Repeat("a", 64), OwnerStep, SkipStep} {
		for _, check := range []string{"tester", OwnerStep, SkipStep} {
			for _, order := range [][2]string{{"build", "check"}, {"check", "build"}} {
				pair := build + "/" + check + "/" + order[0] + "-first"
				t.Run("sqlite/"+pair, func(t *testing.T) { checkSQLitePair(t, build, check, order) })
				t.Run("postgres/"+pair, func(t *testing.T) { checkQueuedPair(t, build, check, order) })
			}
		}
	}
}

func checkSQLitePair(t *testing.T, build, check string, order [2]string) {
	// SQLite persists choices but has no remote execution or step-edit API.
	s := openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "pairs.db"))
	snap, _, err := s.AdmitThreadAs("ticket", "alice", ticketRequest("widget", "Build", "builder"))
	must(t, err)
	_, err = s.db.Exec(`INSERT INTO factory_ticket_steps(job_id,kind,builder,checker,round) VALUES(?,'build','builder','checker',1)`, snap.Jobs[0].ID)
	must(t, err)
	for _, kind := range order {
		if kind == "build" {
			_, err = s.db.Exec(`UPDATE factory_ticket_steps SET builder=?`, build)
		} else {
			_, err = s.db.Exec(`UPDATE factory_ticket_steps SET checker=?`, check)
		}
		must(t, err)
	}
	if _, err = s.db.Exec(`UPDATE factory_ticket_steps SET builder='same',checker='same'`); err == nil {
		t.Fatal("accepted one agent for both steps")
	}
}

func checkQueuedPair(t *testing.T, build, check string, order [2]string) {
	s := postgresTicketStore(t)
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
	must(t, err)
	id := ticket.Thread.ID
	start, err := s.StartTicketSteps(id, "start", "alice", false, "builder", "checker")
	must(t, err)
	job := start.Job.ID
	if _, err = s.db.Exec(`UPDATE factory_ticket_steps SET checker=builder WHERE job_id=$1`, job); err == nil {
		t.Fatal("accepted one agent for both steps")
	}
	change := func(kind, old, next string) error {
		snap, err := s.GetThread(id)
		must(t, err)
		shown := &ShownAssignment{Agent: snap.Thread.Agent, Owner: snap.Thread.Owner, Step: snap.activeStep(), Revision: snap.Thread.OwnerRevision()}
		_, err = s.ChangeTicketStep(t.Context(), id, "alice", false, job, kind, old, next, shown)
		return err
	}
	if !errors.Is(change("check", "checker", "builder"), ErrStepPartner) {
		t.Fatal("expected a different agent")
	}
	for _, kind := range order {
		if kind == "build" {
			must(t, change("build", "builder", build))
		} else {
			must(t, change("check", "checker", check))
		}
	}
	snap, err := s.GetThread(id)
	must(t, err)
	page, err := s.ListThreads(t.Context(), 0, 0, 1)
	must(t, err)
	row := page.Threads[0]
	if snap.Thread.CompletedAt != nil || DeriveThreadState(row) != DeriveThreadState(SummarizeThread(snap)) || row.Owner != "alice" {
		t.Fatal("Board and ticket disagree or auto-approved")
	}
	agent, turn := build, "build"
	if build == SkipStep {
		agent, turn = check, "check"
	}
	if agent == OwnerStep || agent == SkipStep {
		want := ThreadStateWorking
		if agent == SkipStep {
			want = ThreadStateTodo
		}
		if len(snap.Jobs) != 0 || row.Agent != "" || row.ActiveStep != "" || DeriveThreadState(row) != want {
			t.Fatalf("got %s, jobs=%d; want %s with Complete, no run to restart", DeriveThreadState(row), len(snap.Jobs), want)
		}
		wantTurn := PersonTurn
		if agent == SkipStep {
			wantTurn = NobodyTurn
		}
		if len(snap.Steps) != 1 || snap.Steps[0].Builder != build || snap.Steps[0].Checker != check || row.StepTurn != wantTurn || snap.StepTurn() != wantTurn {
			t.Fatal("lost turn or choices")
		}
		canceled, err := s.Get(job)
		must(t, err)
		if canceled.Status != StatusCanceled {
			t.Fatal("still queued")
		}
		replay, err := s.StartTicketSteps(id, "start", "alice", false, "builder", "checker")
		must(t, err)
		if replay.Job != nil || len(replay.Thread.Jobs) != 0 {
			t.Fatal("replayed pair")
		}
		if agent == OwnerStep {
			moved, err := s.SetThreadWorkingAs(id, "alice", false, false)
			must(t, err)
			if DeriveThreadState(SummarizeThread(moved)) != ThreadStateTodo {
				t.Fatal("not in Todo")
			}
		}
		if agent == OwnerStep || order[0] == "build" {
			started, err := s.SetThreadWorkingAs(id, "alice", false, true)
			must(t, err)
			if started.Thread.StartedAt == nil {
				t.Fatal("not started")
			}
		}
		done, err := s.CompleteLatestThreadAs(id, "alice", false, NoRun)
		must(t, err)
		if done.Thread.CompletedAt == nil {
			t.Fatal("not complete")
		}
		return
	}
	if row.StepTurn != AgentTurn || DeriveThreadState(row) != ThreadStateQueued || row.Agent != agent || row.TicketTurn != turn || row.ActiveStep != job || snap.Steps[0].Builder != build || snap.Steps[0].Checker != check {
		t.Fatalf("want queued %s, got %s %s", turn, DeriveThreadState(row), row.TicketTurn)
	}
	take := func(key string) AttemptClaim {
		claim, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
		must(t, err)
		return claim
	}
	want := ThreadStateStopped
	if order[0] == "build" {
		_, err = s.Cancel(job)
	} else {
		want = ThreadStateFailed
		err = s.FinishRemoteAttempt(take("first").Attempt, StatusFailed, VerificationEvidence{})
	}
	must(t, err)
	stopped, err := s.GetThread(id)
	must(t, err)
	if DeriveThreadState(SummarizeThread(stopped)) != want {
		t.Fatal("real failure or stop lost")
	}
	retry, run, _, err := s.AdmitThreadJobAs(id, "retry", "alice", ticketRequest("widget", "Build", ""))
	must(t, err)
	if run.Request.Agent != agent || retry.Steps[1].Kind != turn {
		t.Fatal("wrong restart")
	}
	if turn == "check" && order[0] == "build" {
		job = run.ID
		must(t, change("check", agent, SkipStep))
		page, err := s.ListThreads(t.Context(), 0, 0, 1)
		must(t, err)
		if state := DeriveThreadState(page.Threads[0]); state != ThreadStateTodo {
			t.Fatalf("after skipping retry: %s", state)
		}
		_, err = s.SetThreadWorkingAs(id, "alice", false, true)
		must(t, err)
		_, err = s.CompleteLatestThreadAs(id, "alice", false, "")
		must(t, err)
		return
	}
	claim := take("retry-claim")
	if claim.Job.ID != run.ID || (claim.Review != nil) != (turn == "check") {
		t.Fatal("wrong Worker turn")
	}
	if turn == "check" {
		lines, err := s.ThreadCriteria(t.Context(), id)
		must(t, err)
		must(t, s.FinishRemoteAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{Reply: rejection(lines[0].ID)}))
		after, err := s.GetThread(id)
		must(t, err)
		if len(after.Jobs) != 2 || after.Thread.Agent != "" {
			t.Fatal("started skipped builder")
		}
	}
}

func TestPostgresTicketStepChange(t *testing.T) {
	for _, next := range []string{"other", SkipStep, OwnerStep} {
		t.Run(next, func(t *testing.T) {
			s := postgresTicketStore(t)
			ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
			must(t, err)
			id := ticket.Thread.ID
			s.db.SetMaxOpenConns(3) // The live watch holds a connection.
			watch := watchChanges(t, s)
			start, err := s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
			must(t, err)
			ctx := t.Context()
			change := func(actor, kind, old, agent string) error {
				current, err := s.GetThread(id)
				must(t, err)
				shown := &ShownAssignment{Agent: current.Thread.Agent, Owner: current.Thread.Owner, Step: start.Job.ID, Revision: current.Thread.OwnerRevision()}
				_, err = s.ChangeTicketStep(ctx, id, actor, false, start.Job.ID, kind, old, agent, shown)
				return err
			}
			if !errors.Is(change("bob", "check", "tester", next), ErrNotFound) {
				t.Fatal("non-owner changed a step")
			}
			previous := ticket.Thread.UpdatedAt
			assertUpdated := func() {
				t.Helper()
				snap, err := s.GetThread(id)
				must(t, err)
				if !snap.Thread.UpdatedAt.After(previous) {
					t.Errorf("step did not advance the ticket time: %v", previous)
				}
				previous = snap.Thread.UpdatedAt
				watch.expect("step change", id)
				page, err := s.ListThreads(ctx, 0, 0, 1)
				must(t, err)
				row := page.Threads[0]
				if !row.UpdatedAt.Equal(previous) || row.ActiveStep != snap.activeStep() || row.TicketTurn != SummarizeThread(snap).TicketTurn {
					t.Error("Board and ticket disagree on the latest step")
				}
			}
			assertUpdated()
			must(t, change("alice", "build", "builder", "carol"))
			assertUpdated()
			build, err := s.ClaimRemoteAttemptWithFolders(ctx, "claim", "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{"carol"}, []HarnessSelection{{Agent: "carol", Revision: 1, Provider: "local", Model: "test"}})
			must(t, err)
			if !errors.Is(change("alice", "build", "carol", next), ErrInvalidTransition) {
				t.Fatal("changed a running build")
			}
			assertUpdated()
			must(t, change("alice", "check", "tester", next))
			assertUpdated()
			if !errors.Is(change("alice", "check", "tester", "late"), ErrInvalidTransition) {
				t.Fatal("lost the newer choice")
			}
			must(t, s.FinishRemoteAttempt(build.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built"}))
			snap, err := s.GetThread(id)
			must(t, err)
			assertUpdated()
			if snap.Steps[0].Checker != next || snap.Thread.CompletedAt != nil {
				t.Fatal("choice lost or work auto-approved")
			}
			if next == OwnerStep {
				if snap.Thread.StartedAt == nil || DeriveThreadState(SummarizeThread(snap)) != ThreadStateWorking {
					t.Fatal("person did not start Check after Build")
				}
				_, err = s.CompleteLatestThreadAs(id, "alice", false, "")
				must(t, err)
			}
			if next != "other" {
				if len(snap.Jobs) != 1 || snap.Thread.Agent != "" {
					t.Fatal("check queued")
				}
				return
			}
			if len(snap.Jobs) != 2 || snap.Jobs[1].Request.Agent != next {
				t.Fatal("old checker queued")
			}
			changed, err := s.ChangeTicketStep(ctx, id, "alice", false, snap.Jobs[1].ID, "check", next, SkipStep)
			must(t, err)
			assertUpdated()
			if len(changed.Thread.Jobs) != 1 || changed.Thread.StepTurn() != NobodyTurn || changed.Thread.Steps[1].Checker != SkipStep || DeriveThreadState(SummarizeThread(changed.Thread)) != ThreadStateReview {
				t.Fatal("skipped check still queued")
			}
		})
	}
}

func TestPostgresTicketStepReaders(t *testing.T) {
	for _, queued := range []bool{true, false} {
		t.Run(map[bool]string{true: "queued", false: "planned"}[queued], func(t *testing.T) {
			ctx := t.Context()
			s := postgresTicketStore(t)
			ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Build [link](#asset/A-42)", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
			must(t, err)
			id := ticket.Thread.ID
			start, err := s.StartTicketSteps(id, "start", "alice", false, "builder", "tester")
			must(t, err)
			take := func() {
				current, err := s.GetThread(id)
				must(t, err)
				shown := &ShownAssignment{Agent: current.Thread.Agent, Owner: current.Thread.Owner, Step: current.activeStep(), Revision: current.Thread.OwnerRevision()}
				_, err = s.ChangeTicketStep(ctx, id, "alice", false, shown.Step, "check", "tester", OwnerStep, shown)
				must(t, err)
			}
			if !queued {
				take()
			}
			build, err := s.ClaimRemoteAttemptWithFolders(ctx, "claim", "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{"builder"}, []HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
			must(t, err)
			must(t, s.FinishRemoteAttempt(build.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built"}))
			if queued {
				take()
			}
			open := OpenProjects{All: true}
			notices, err := s.ListNotificationsForPrincipal(ctx, "alice", open, 0, 10)
			must(t, err)
			for _, notice := range notices.Notifications {
				if notice.Status == ThreadStatusDone {
					t.Error("Inbox received a Done notice for personal work")
				}
			}
			for _, target := range []int64{0, 42} {
				links, _, err := s.ThreadLinks(ctx, ThreadLinkQuery{Reader: "alice", Folders: []string{"widget"}, Open: open, Target: target, Limit: 10})
				must(t, err)
				if len(links) != 1 || links[0].Thread.Status != ThreadStatusTodo {
					t.Errorf("link target %d does not show personal work", target)
				}
			}
			ref := AssetRef{AssetTicket, id}
			numbers, err := s.AssetNumbers(ctx, []AssetRef{ref})
			must(t, err)
			assets, err := s.AssetsByNumber(ctx, []int64{numbers[ref]})
			must(t, err)
			if assets[numbers[ref]].Ticket.Thread.Status != ThreadStatusTodo {
				t.Error("asset shows Done")
			}
			jobs, err := s.ListJobs(ctx, 0, 0, 10)
			must(t, err)
			var status ThreadStatus
			for _, job := range jobs.Jobs {
				if job.ID == start.Job.ID {
					status = job.RequestStatus
				}
			}
			if status != ThreadStatusTodo {
				t.Errorf("Build shows ticket status %q, want todo", status)
			}
			yes := true
			if _, err := s.MoveThreadAs(id, "alice", false, "", "", &yes); !errors.Is(err, ErrNotPlain) {
				t.Fatal("moved a working ticket")
			}
			_, err = s.SetThreadWorkingAs(id, "alice", false, false)
			must(t, err)
			work, err := s.ListThreadWork(ctx, ThreadWorkQuery{Person: "alice", Open: open, Limit: 10, FinishedLimit: 10})
			must(t, err)
			if len(work.Next.Threads) != 1 || work.Next.Threads[0].ID != id {
				t.Error("missing from Up next")
			}
			moved, err := s.MoveThreadAs(id, "alice", false, "", "", &yes)
			if err != nil || !moved.Thread.Backlog {
				t.Errorf("move to Backlog: %v", err)
			}
			moved, err = s.AssignThreadOwnerWithBacklogAs(id, "alice", false, "alice", &yes)
			if err != nil || !moved.Thread.Backlog {
				t.Errorf("owner with Backlog: %v", err)
			}
			if queued {
				moved, _, _, err = s.AdmitThreadJobAs(id, "more", "alice", Request{Repository: "widget", Task: "More", Agent: "builder"})
			} else {
				var assigned AgentAssignment
				assigned, err = s.AssignThreadAgentAs(id, "more", "alice", false, "builder", true)
				moved = assigned.Thread
			}
			must(t, err)
			if moved.Thread.Backlog || moved.PersonalWork() || len(moved.Jobs) != 2 {
				t.Fatal("new run did not leave Backlog with history intact")
			}
			assets, err = s.AssetsByNumber(ctx, []int64{numbers[ref]})
			must(t, err)
			if assets[numbers[ref]].Ticket.Thread.Status != ThreadStatusInProgress {
				t.Error("asset still shows personal work after the new run")
			}
		})
	}
}

func TestPostgresTicketStepDifferentWorkers(t *testing.T) {
	s := postgresTicketStore(t)
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
	must(t, err)
	_, err = s.StartTicketSteps(ticket.Thread.ID, "start", "alice", false, "builder", "tester")
	must(t, err)
	claim := func(worker, agent string) AttemptClaim {
		c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), worker+agent, worker, "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
		must(t, err)
		return c
	}
	build := claim("first", "builder")
	out := testDelivery(build.Job.ID)
	_, err = s.BindRemotePublicationPolicy(build.Attempt, RemotePublicationPolicy{Provider: "github", Repository: out.Repository, BaseBranch: "main"})
	must(t, err)
	must(t, s.RecordRemotePublicationCommit(build.Attempt, out.Commit))
	result := VerificationCheck{Name: "tests", Outcome: VerificationPassed, Output: "all passed"}
	must(t, s.FinishRemotePublicationAttempt(build.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Built", Checks: []VerificationCheck{result}}, RemotePublicationResult{Outcome: &out}))
	assertActive := func(status Status) {
		t.Helper()
		if _, err := s.CompleteMergedThread(ticket.Thread.ID, build.Job.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("host merge during %s: %v", status, err)
		}
		snap, err := s.GetThread(ticket.Thread.ID)
		must(t, err)
		if snap.Thread.CompletedAt != nil || len(snap.Jobs) != 2 || snap.Jobs[1].Status != status {
			t.Fatal("host merge changed the active step")
		}
		if v := snap.Jobs[0].Verification; v == nil || len(v.Checks) != 1 || v.Checks[0] != result {
			t.Fatal("builder check result lost at handover")
		}
	}
	assertActive(StatusQueued)
	check := claim("second", "tester")
	assertActive(StatusRunning)
	head := strings.Repeat("c", 40)
	must(t, s.PinCheck(t.Context(), &check, func(context.Context, Snapshot) string { return head }))
	check = claim("second", "tester")
	if check.Review == nil || check.Review.PendingBuild != "" || check.Review.Commit != head || check.Review.Branch != out.Branch {
		t.Fatal("wrong review")
	}
	must(t, s.FinishRemoteAttempt(check.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Which title?", AwaitingAnswer: &AwaitingAnswer{Question: "Which title?"}}))
	_, _, _, err = s.AdmitThreadJobAs(ticket.Thread.ID, "answer", "alice", Request{Repository: "widget", Task: "The first one"})
	must(t, err)
	check = claim("third", "tester")
	must(t, s.PinCheck(t.Context(), &check, func(context.Context, Snapshot) string { return head }))
	lines, err := s.ThreadCriteria(t.Context(), ticket.Thread.ID)
	must(t, err)
	must(t, s.FinishRemoteAttempt(check.Attempt, StatusSucceeded, VerificationEvidence{Reply: rejection(lines[0].ID)}))
	snap, err := s.GetThread(ticket.Thread.ID)
	must(t, err)
	if r := snap.Steps[2].Report; r == nil || r.Commit != head {
		t.Fatal("report lost the claimed head")
	}
	if worker, err := s.FilesWorker(snap.Jobs[3].ID, false); err != nil || worker != "first" {
		t.Fatalf("return worker: %q %v", worker, err)
	}
	folders := FolderEligibility{TicketSteps: true, TicketStart: true, ReviewDestinations: map[string]RemotePublicationPolicy{"widget": {Provider: "github", Repository: out.Repository, BaseBranch: "main"}}}
	take := func() (AttemptClaim, error) {
		return s.ClaimRemoteAttemptWithFolders(t.Context(), "return", "third", "boot", []string{"widget"}, folders, true, []string{"builder"}, []HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
	}
	if _, err := take(); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("unmoved builder on checker computer: %v", err)
	}
	folders.MovedAgents = []string{"builder"}
	correction, err := take()
	must(t, err)
	if correction.Job.ID != snap.Jobs[3].ID || correction.TicketStart != 4 || correction.StepPrompt == "" || correction.Review != nil {
		t.Fatal("moved builder lost the correction or start record")
	}
}

func TestPostgresTicketStepClosedBeforeClaim(t *testing.T) {
	s := postgresTicketStore(t)
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Build", Repository: "widget", Sessions: true, Criteria: []string{"Works"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartTicketSteps(ticket.Thread.ID, "", "alice", false, "builder", "tester"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("keyless pair: %v", err)
	}
	if _, err := s.StartTicketSteps(ticket.Thread.ID, "start", "alice", false, "builder", "tester"); err != nil {
		t.Fatal(err)
	}
	closed, err := s.CompleteThreadAs(ticket.Thread.ID, "alice", false)
	if err != nil || len(closed.Jobs) != 1 || closed.Jobs[0].Status != StatusCanceled {
		t.Fatalf("queued step survived completion: %v %v", closed.Jobs, err)
	}
}

func rejection(id string) string {
	return fmt.Sprintf(`{"answer":"needs_changes","results":[{"id":%q,"passed":false,"proof":"Missing"}]}`, id)
}

func TestPostgresPairInterruptedRetry(t *testing.T) {
	s := postgresTicketStore(t)
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Document", Repository: "widget", Sessions: true, Criteria: []string{"Has title"}})
	must(t, err)
	id := ticket.Thread.ID
	start, err := s.StartTicketSteps(id, "first", "alice", false, "builder", "tester")
	must(t, err)
	_, err = s.db.Exec(`UPDATE factory_thread_jobs SET line='writer' WHERE job_id=$1`, start.Job.ID)
	must(t, err)
	claim := func(key string) AttemptClaim {
		c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{"builder"}, []HarnessSelection{{Agent: "builder", Revision: 1, Provider: "local", Model: "test"}})
		must(t, err)
		return c
	}
	must(t, s.FinishRemoteAttempt(claim("one").Attempt, StatusFailed, VerificationEvidence{Reply: "Failed"}))
	retry := func(key string) (AgentAssignment, error) {
		return s.StartTicketStepsWithFeedback(id, key, "alice", false, "builder", "tester", "Add the title", nil)
	}
	next, err := retry("try")
	must(t, err)
	lost := claim("two")
	_, err = s.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=now()-interval '1 minute' WHERE job_id=$1`, lost.Job.ID)
	must(t, err)
	again, err := retry("try")
	must(t, err)
	if !again.Replayed || again.Job.ID != next.Job.ID || again.Thread.Thread.Status != ThreadStatusNeedAttention {
		t.Fatal("lost answer did not replay the interrupted run")
	}
	if _, err := retry("fresh"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("fresh start over interrupted build: %v", err)
	}
	snap, err := s.GetThread(id)
	must(t, err)
	if len(snap.Jobs) != 2 || snap.Jobs[1].Line != "writer" {
		t.Fatal("retry must stay on the original line without a second start")
	}
}

// factoryAsked is for a question of Factory itself: it says what happened and offers answers that grant nothing.
func factoryAsked(t *testing.T, snap ThreadSnapshot, happened string) {
	t.Helper()
	asked := snap.Jobs[len(snap.Jobs)-1].Verification.AwaitingAnswer
	if asked == nil || !ValidAwaitingAnswer(asked) || asked.Factory == nil || !strings.Contains(asked.Factory.Happened, happened) || !strings.HasSuffix(asked.Question, asked.Factory.Need) || len(asked.Factory.Choices) < 2 {
		t.Fatalf("question of Factory: %+v", asked)
	}
}

// The questions that the scenarios of TestPostgresTicketSteps do not reach.
func TestPostgresFactoryQuestions(t *testing.T) {
	for name, happened := range map[string]string{"criteria": "The criteria changed during the check.", "no builder": "The check asked for changes.", "issue": "The issue changed."} {
		t.Run(name, func(t *testing.T) {
			s := postgresTicketStore(t)
			input := Ticket{Task: "Write", Repository: "widget", Sessions: true, Criteria: []string{"Works"}}
			issue := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", Body: "- [ ] Works", State: "open", Version: "v1"}
			if name == "issue" {
				input.GitHub = &issue
			}
			ticket, _, err := s.CreateTicketAs("ticket", "alice", input)
			must(t, err)
			id, shown := ticket.Thread.ID, (*ShownAssignment)(nil)
			if name == "issue" {
				shown = shown.WithIssueReview("v1")
			}
			started, err := s.StartTicketSteps(id, "start", "alice", false, "builder", "tester", shown)
			must(t, err)
			if name == "no builder" {
				_, err = s.ChangeTicketStep(t.Context(), id, "alice", false, started.Job.ID, "build", "builder", SkipStep)
				must(t, err)
			}
			finish := func(agent string, reply func(line Criterion) string) {
				t.Helper()
				c, err := s.ClaimRemoteAttemptWithFolders(t.Context(), agent, "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: true}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
				must(t, err)
				lines, err := s.ThreadCriteria(t.Context(), id)
				must(t, err)
				e := VerificationEvidence{Reply: reply(lines[0])}
				if agent == "builder" {
					e.Changes = []ChangedFile{{Path: "a", Added: 1}}
				}
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, e))
			}
			if name == "issue" {
				changed := issue
				changed.Version, changed.Changed = "v2", true
				must(t, s.RefreshGitHubTicket(t.Context(), id, issue, changed, "updated"))
			}
			if name != "no builder" {
				finish("builder", func(Criterion) string { return "Done" })
			}
			if name != "issue" {
				finish("tester", func(line Criterion) string {
					if name == "criteria" {
						text := "Works well"
						_, err := s.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: line.ID, Revision: line.Revision, Text: &text})
						must(t, err)
					}
					return rejection(line.ID)
				})
			}
			snap, err := s.GetThread(id)
			must(t, err)
			factoryAsked(t, snap, happened)
		})
	}
}

func TestPostgresTicketSteps(t *testing.T) {
	for _, scenario := range []string{"good", "unclear", "dispute", "answer dispute", "no change", "failed", "question", "reassigned", "stop", "closed", "criteria", "closed goal", "removed", "removed during check", "empty", "comment", "answer", "concurrent"} {
		t.Run(scenario, func(t *testing.T) {
			s := postgresTicketStore(t)
			ctx := t.Context()
			input := Ticket{Task: "Make a note", Repository: "widget", Sessions: true}
			if scenario != "empty" {
				input.Criteria = []string{"The note exists"}
			}
			ticket, _, err := s.CreateTicketAs("ticket", "alice", input)
			if err != nil {
				t.Fatal(err)
			}
			id := ticket.Thread.ID
			if _, err := s.StartTicketSteps(id, "key", "bob", false, "builder", "tester"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("member: %v", err)
			}
			if _, err := s.StartTicketSteps(id, "key", "alice", false, "builder", "builder"); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("self: %v", err)
			}
			start := func() AgentAssignment {
				a, err := s.StartTicketSteps(id, "key", "alice", false, "builder", "tester")
				if err != nil {
					t.Fatal(err)
				}
				return a
			}
			if scenario == "empty" {
				if _, err := s.StartTicketSteps(id, "key", "alice", false, "builder", "tester"); err == nil {
					t.Fatal("accepted empty check", err)
				}
				return
			}
			lines, err := s.ThreadCriteria(ctx, id)
			must(t, err)
			first := start()
			if again := start(); !again.Replayed || again.Job.ID != first.Job.ID {
				t.Fatal("duplicate start")
			}
			if _, err := s.StartTicketSteps(id, "other", "alice", false, "builder", "tester"); !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("concurrent start: %v", err)
			}
			claim := func(i int, agent string, capable bool) (AttemptClaim, error) {
				return s.ClaimRemoteAttemptWithFolders(ctx, fmt.Sprintf("claim-%d-%t-%s", i, capable, agent), "worker", "boot", []string{"widget"}, FolderEligibility{TicketSteps: capable}, true, []string{agent}, []HarnessSelection{{Agent: agent, Revision: 1, Provider: "local", Model: "test"}})
			}
			get := func() ThreadSnapshot {
				snap, err := s.GetThread(id)
				if err != nil {
					t.Fatal(err)
				}
				return snap
			}
			agents := []string{"builder", "tester", "builder", "tester", "builder", "tester"}
			if scenario == "unclear" {
				agents[2] = "tester"
			}
			if scenario == "no change" {
				agents[3] = "builder"
			}
			for i, agent := range agents {
				if _, err := claim(i, agent, false); !errors.Is(err, ErrNoQueuedJobs) {
					t.Fatalf("old Worker: %v", err)
				}
				if _, err := claim(i, "other", true); !errors.Is(err, ErrNoQueuedJobs) {
					t.Fatalf("missing agent: %v", err)
				}
				c, err := claim(i, agent, true)
				if err != nil {
					t.Fatal(err)
				}
				status := StatusSucceeded
				e := VerificationEvidence{Reply: "Made the note", Checks: []VerificationCheck{}, Limitations: []string{}}
				if i == 0 {
					switch scenario {
					case "closed":
						if _, err := s.CompleteThreadAs(id, "alice", false); err != nil {
							t.Fatal(err)
						}
					case "closed goal":
						goal, err := s.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Deliver"})
						if err != nil {
							t.Fatal(err)
						}
						if err := s.SetThreadGoal("alice", id, goal.ID, "widget", false); err != nil {
							t.Fatal(err)
						}
						closed := true
						if _, err := s.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Closed: &closed}); err != nil {
							t.Fatal(err)
						}
					case "good":
						for _, author := range []string{"alice", "bob"} {
							entry, err := s.AddComment(ctx, Comment{ThreadID: id, Author: author, Key: "comment", Body: "Remember the title"})
							if err != nil || entry.JobID != "" {
								t.Fatalf("comment: %+v %v", entry, err)
							}
						}
					case "removed":
						_, err = s.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: lines[0].ID, Revision: lines[0].Revision, Delete: true})
						must(t, err)
					case "question", "comment", "answer":
						e.AwaitingAnswer = &AwaitingAnswer{Question: "Which note?"}
					case "reassigned":
						if _, err := s.AssignThreadAgentAs(id, "move", "alice", false, "other", false); !errors.Is(err, ErrStepActive) {
							t.Fatal(err)
						}
					case "stop":
						if _, err := s.Cancel(c.Job.ID); err != nil {
							t.Fatal(err)
						}
						status = StatusCanceled
						e.Reply = ""
					}
				}
				if agent == "tester" {
					if c.Review == nil || !strings.Contains(c.StepPrompt, "Made the note") {
						t.Fatalf("missing review context: %s", c.StepPrompt)
					}
					if _, err := s.BeginHandIn(c.Attempt, 1); err == nil {
						t.Fatal("checker may write")
					}
					e.Reply = rejection(lines[0].ID)
					switch scenario {
					case "criteria", "good", "concurrent", "reassigned":
						lines, err := s.ThreadCriteria(ctx, id)
						if err != nil || len(lines) != 1 || !strings.Contains(c.StepPrompt, lines[0].Text) {
							t.Fatal("missing criterion", err)
						}
						e.Reply = fmt.Sprintf(`{"answer":"good","results":[{"id":%q,"passed":true,"proof":"Saw note"}]}`, lines[0].ID)
					case "removed during check":
						_, err = s.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: lines[0].ID, Revision: lines[0].Revision, Delete: true})
						must(t, err)
						e.AwaitingAnswer = &AwaitingAnswer{Question: "Which title?"}
						e.Reply = ""
					case "unclear":
						e.Reply = `{"answer":"needs_changes","answer":"good","results":[]}`
					case "failed":
						status = StatusFailed
						e.Reply = ""
					}
				} else if i >= 2 {
					if i > 2 && (!strings.Contains(c.StepPrompt, "new plan") || !strings.Contains(c.StepPrompt, "Made the note")) {
						t.Fatal("missing new plan or history")
					}
					if !strings.Contains(c.StepPrompt, "needs_changes") {
						t.Fatal("missing findings")
					}
					if scenario == "dispute" || scenario == "answer dispute" {
						e.Changes = []ChangedFile{{Path: "note.md", Added: 1}}
					}
				}
				if scenario == "concurrent" && i == 0 {
					other, err := NewPostgresStore(s.db, s.config)
					must(t, err)
					ready := make(chan struct{})
					done := make(chan error, 2)
					for _, controller := range []*PostgresStore{s, other} {
						go func() { <-ready; done <- controller.FinishRemoteAttempt(c.Attempt, status, e) }()
					}
					close(ready)
					must(t, <-done)
					must(t, <-done)
				}
				for attempt := range 2 {
					if (scenario == "good" && i == 0 || scenario == "dispute" && i == 3) && attempt == 1 {
						// Recreate the Controller over the same durable database between finish and retry.
						s, err = NewPostgresStore(s.db, s.config)
						if err != nil {
							t.Fatal(err)
						}
					}
					if err := s.FinishRemoteAttempt(c.Attempt, status, e); err != nil {
						t.Fatalf("step %d: %v", i, err)
					}
				}
				snap := get()
				if scenario == "good" || scenario == "dispute" || scenario == "question" {
					page, err := s.ListNotificationsForPrincipal(ctx, "alice", OpenProjects{All: true}, 0, 10)
					if err != nil {
						t.Fatal(err)
					}
					want := 0
					if len(snap.Jobs) == i+1 {
						want = 1
					}
					turnNotices := 0
					for _, notice := range page.Notifications {
						if notice.Status != NotificationComment {
							turnNotices++
						}
					}
					if turnNotices != want {
						t.Fatalf("after turn %d: got %d turn notices, want %d", i, turnNotices, want)
					}
				}
				if len(snap.Jobs) == i+1 {
					break
				}
				if len(snap.Jobs) != i+2 || snap.Thread.Agent != agents[i+1] {
					t.Fatal("bad handover")
				}
			}
			snap := get()
			want := map[string]int{"good": 2, "unclear": 3, "failed": 2, "dispute": 6, "answer dispute": 6, "no change": 4, "question": 1, "stop": 1, "reassigned": 2, "closed": 1, "criteria": 2, "closed goal": 1, "removed": 1, "removed during check": 2, "answer": 1, "comment": 1, "concurrent": 2}[scenario]
			if len(snap.Steps) != want {
				t.Fatalf("steps: %+v", snap.Steps)
			}
			question := scenario == "answer" || scenario == "comment" || scenario == "closed goal" || scenario == "unclear" || scenario == "dispute" || scenario == "question" || scenario == "no change" || scenario == "answer dispute"
			if snap.Jobs[want-1].AwaitingAnswer() != question {
				t.Fatalf("question: %+v", snap.Jobs[want-1].Verification)
			}
			if happened := map[string]string{"closed goal": "The goal is closed.", "unclear": "did not give a clear answer", "dispute": "Met 0 of 1", "answer dispute": "new plan did not help", "no change": "No files changed."}[scenario]; happened != "" {
				factoryAsked(t, snap, happened)
			} else if question && snap.Jobs[want-1].Verification.AwaitingAnswer.Factory != nil {
				t.Fatal("Factory speaks for the agent")
			}
			if scenario == "removed during check" {
				d := snap.ReviewDecision()
				if d.Restart || !d.CommentBack || d.JobID != snap.Jobs[0].ID {
					t.Fatalf("no ordinary review: %+v", d)
				}
			}
			if scenario == "good" || scenario == "dispute" {
				if again := start(); !again.Replayed || again.Job.ID != first.Job.ID || len(get().Jobs) != want {
					t.Fatal("delayed retry restarted pair")
				}
			}
			if scenario == "answer dispute" || scenario == "no change" {
				answer := ticketRequest("widget", "Try a table", "tester")
				answer.AgentOmitted = true
				after, job, replay, err := s.AdmitThreadJobAs(id, "answer", "alice", answer)
				must(t, err)
				if step := after.Steps[want]; replay || step.Kind != "build" || step.Round != 1 || step.NewPlan || job.Request.Agent != "builder" {
					t.Fatalf("answer did not restart build: %+v", step)
				}
				b, err := claim(want, "builder", true)
				must(t, err)
				if b.Job.Request.Task != answer.Task || !strings.Contains(b.StepPrompt, "Missing") {
					t.Fatal("builder did not get answer with findings")
				}
				must(t, s.FinishRemoteAttempt(b.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Fixed", Changes: []ChangedFile{{Path: "note.md", Added: 1}}}))
				c, err := claim(want+1, "tester", true)
				must(t, err)
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: rejection(lines[0].ID)}))
				after, again, replay, err := s.AdmitThreadJobAs(id, "answer", "alice", answer)
				must(t, err)
				if !replay || again.ID != job.ID || len(after.Jobs) != want+3 || after.Steps[want+2].Round != 2 {
					t.Fatal("lost allowance or duplicated answer")
				}
			}
			if scenario == "dispute" {
				a, err := s.StartTicketSteps(id, "human-retry", "alice", false, "builder", "tester")
				if err != nil || a.Job == nil || a.Thread.Steps[6].Round != 1 {
					t.Fatal("human restart", err)
				}
				b, err := claim(6, "builder", true)
				must(t, err)
				must(t, s.FinishRemoteAttempt(b.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Fixed", Changes: []ChangedFile{{Path: "note.md", Added: 1}}}))
				c, err := claim(7, "tester", true)
				must(t, err)
				must(t, s.FinishRemoteAttempt(c.Attempt, StatusSucceeded, VerificationEvidence{Reply: rejection(lines[0].ID)}))
				if after := get(); len(after.Jobs) != 9 || after.Steps[8].Round != 2 {
					t.Fatal("send back did not reset the allowance")
				}
			}
			if scenario == "answer" || scenario == "comment" {
				if scenario == "answer" {
					_, _, _, err = s.AdmitThreadJobAs(id, "answer", "alice", ticketRequest("widget", "The first", "builder"))
				} else {
					_, err = s.AddComment(ctx, Comment{ThreadID: id, Author: "alice", Key: "answer", Body: "The first", Agent: "builder", CanStart: true})
				}
				must(t, err)
				if after := get(); len(after.Steps) != 2 || after.Steps[1].Round != 1 || after.Steps[1].Kind != "build" {
					t.Fatal("lost step")
				}
				b, err := claim(1, "builder", true)
				must(t, err)
				must(t, s.FinishRemoteAttempt(b.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Made the note"}))
				c, err := claim(2, "tester", true)
				must(t, err)
				if c.Review == nil || len(get().Steps) != 3 {
					t.Fatal("missing check")
				}
			}
			if scenario == "criteria" {
				r := snap.Steps[1].Report
				if r == nil || r.Stale || len(r.Results) != 1 || r.Results[0].Proof != "Saw note" {
					t.Fatalf("proof: %+v", r)
				}
				changed := "The note has a title"
				if _, err := s.ChangeCriterionAs(id, "alice", false, CriterionChange{ID: r.Results[0].ID, Revision: r.Results[0].Revision, Text: &changed}); err != nil {
					t.Fatal(err)
				}
				if !get().Steps[1].Report.Stale {
					t.Fatal("old proof still current")
				}
			}
			if scenario == "good" && (snap.Steps[1].Report == nil || snap.Steps[1].Report.Answer != "good" || snap.Thread.CompletedAt != nil) {
				t.Fatal("expected proof awaiting human approval")
			}
			if scenario == "good" {
				send := func(body string) (AgentAssignment, error) {
					return s.StartTicketStepsWithFeedback(id, "send-back", "alice", false, "builder", "tester", body, nil)
				}
				if _, err := send(""); !errors.Is(err, ErrInvalidTransition) {
					t.Fatalf("empty send back: %v", err)
				}
				const feedback = "Add a title."
				sent, err := send(feedback)
				must(t, err)
				again, err := send(feedback)
				must(t, err)
				if !again.Replayed || again.Job.ID != sent.Job.ID || len(get().Jobs) != 3 {
					t.Fatal("retry started a second round")
				}
				if _, err := send("Different instructions"); !errors.Is(err, ErrIdempotencyConflict) {
					t.Fatalf("changed feedback: %v", err)
				}
				build, err := claim(2, "builder", true)
				must(t, err)
				if build.Job.Request.Task != feedback {
					t.Fatal("builder did not receive feedback")
				}
				must(t, s.FinishRemoteAttempt(build.Attempt, StatusSucceeded, VerificationEvidence{Reply: "Added title"}))
				check, err := claim(3, "tester", true)
				must(t, err)
				if check.Review == nil {
					t.Fatal("missing check after feedback")
				}
			}
		})
	}
}
