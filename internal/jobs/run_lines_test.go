package restjobs

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func forEachLineStore(t *testing.T, run func(t *testing.T, store ThreadStore)) {
	forEachWorkStore(t, run)
	t.Run("postgres", func(t *testing.T) { run(t, postgresTicketStoreWithConfig(t, workConfig())) })
}

// lineTicket is a ticket with runs in several lines of work.
type lineTicket struct {
	*workTickets
	id string
}

func newLineTicket(t *testing.T, store ThreadStore) *lineTicket {
	w := &workTickets{t: t, store: store, names: map[string]string{}}
	return &lineTicket{w, w.add("ticket", "bakery", "anna", "")}
}

// begin queues a run in this line of work, as an agent task will.
func (l *lineTicket) begin(line string) string {
	l.t.Helper()
	request := Request{Repository: "bakery", Task: "Do " + line, Agent: "codex", line: line}
	if m, ok := l.store.(*LocalManager); ok {
		m.mu.Lock()
		defer m.mu.Unlock()
		job, err := m.admitMemberLocked(m.threads[l.id], "anna", request)
		if err != nil {
			l.t.Fatal(err)
		}
		return job.ID
	}
	db, store := (*sql.DB)(nil), l.store.(commentStore)
	switch s := l.store.(type) {
	case *SQLiteStore:
		db = s.db
	case *PostgresStore:
		db = s.db
	}
	tx, err := db.BeginTx(l.t.Context(), nil)
	if err != nil {
		l.t.Fatal(err)
	}
	defer tx.Rollback()
	var runs int
	if err = tx.QueryRow(`SELECT count(*) FROM factory_thread_jobs WHERE thread_id=$1`, l.id).Scan(&runs); err != nil {
		l.t.Fatal(err)
	}
	id, err := store.admitMemberTx(l.t.Context(), tx, l.id, "anna", "anna", request, runs+1)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		l.t.Fatal(err)
	}
	return id
}

// play does one event for each word: "a:done", "a:failed", "a:asks", "a:running", "a:queued" or "a:canceled".
func (l *lineTicket) play(events string) {
	l.t.Helper()
	for _, event := range strings.Fields(events) {
		line, what, _ := strings.Cut(event, ":")
		if line == "-" {
			line = ""
		}
		l.begin(line)
		switch what {
		case "queued":
		case "running":
			l.claim()
		case "asks":
			l.end(StatusSucceeded, "Question of "+line+"?")
		case "failed":
			l.end(StatusFailed, "")
		case "canceled":
			l.end(StatusCanceled, "")
		default:
			l.end(StatusSucceeded, "")
		}
	}
}

func (l *lineTicket) snapshot() ThreadSnapshot {
	l.t.Helper()
	snapshot, err := l.store.GetThread(l.id)
	if err != nil {
		l.t.Fatal(err)
	}
	return snapshot
}

func (l *lineTicket) row() ThreadSummary {
	l.t.Helper()
	page, err := l.store.ListThreads(l.t.Context(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		l.t.Fatalf("tickets: %+v %v", page, err)
	}
	return page.Threads[0]
}

// told is what the inbox of anna got, oldest first.
func (l *lineTicket) told() string {
	l.t.Helper()
	page, err := l.store.(NotificationStore).ListNotificationsForPrincipal(l.t.Context(), "anna", OpenProjects{All: true}, 0, 50)
	if err != nil {
		l.t.Fatal(err)
	}
	var told []string
	for _, n := range slices.Backward(page.Notifications) {
		told = append(told, string(n.Status))
	}
	return strings.Join(told, " ")
}

// Every reader gives the same answer, from the line of work that speaks for the ticket. "-" is the ticket's own line.
func TestPostgresRunLines(t *testing.T) {
	for _, c := range []struct {
		events   string
		speaks   string
		status   ThreadStatus
		state    ThreadState
		told     string
		question string
	}{
		// One line of work, as all tickets have today.
		{"-:done", "-", ThreadStatusDone, ThreadStateReview, "done", ""},
		{"-:failed", "-", ThreadStatusDone, ThreadStateFailed, "done", ""},
		{"-:failed -:done", "-", ThreadStatusDone, ThreadStateReview, "done done", ""},
		{"-:failed -:running", "-", ThreadStatusInProgress, ThreadStateWorking, "done", ""},
		{"-:asks -:done", "-", ThreadStatusDone, ThreadStateReview, "needs_answer done", ""},
		{"-:done -:asks", "-", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "done needs_answer", "Question of ?"},
		{"-:canceled", "-", ThreadStatusDone, ThreadStateStopped, "done", ""},
		// Two lines of work.
		{"a:asks b:done", "a", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "needs_answer", "Question of a?"},
		{"a:asks b:running", "a", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "needs_answer", "Question of a?"},
		{"a:asks b:failed", "a", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "needs_answer done", "Question of a?"},
		{"a:asks b:asks", "a", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "needs_answer needs_answer", "Question of a?"},
		{"a:asks b:asks a:done", "b", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "needs_answer needs_answer", "Question of b?"},
		{"a:failed b:running", "a", ThreadStatusInProgress, ThreadStateFailed, "done", ""},
		{"a:failed b:done", "a", ThreadStatusDone, ThreadStateFailed, "done done", ""},
		{"a:failed b:done a:done", "a", ThreadStatusDone, ThreadStateReview, "done done done", ""},
		{"a:failed b:failed", "a", ThreadStatusDone, ThreadStateFailed, "done done", ""},
		{"a:failed b:asks", "b", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "done needs_answer", "Question of b?"},
		{"a:done b:running", "b", ThreadStatusInProgress, ThreadStateWorking, "done", ""},
		{"a:running b:queued", "a", ThreadStatusInProgress, ThreadStateWorking, "", ""},
		{"a:canceled b:running", "b", ThreadStatusInProgress, ThreadStateWorking, "done", ""},
		{"a:canceled b:done", "a", ThreadStatusDone, ThreadStateStopped, "done done", ""},
		{"a:done b:done", "b", ThreadStatusDone, ThreadStateReview, "done done", ""},
		{"-:asks b:done", "-", ThreadStatusNeedsAnswer, ThreadStateNeedsYou, "needs_answer", "Question of ?"},
	} {
		t.Run(c.events, func(t *testing.T) {
			forEachLineStore(t, func(t *testing.T, store ThreadStore) {
				l := newLineTicket(t, store)
				l.play(c.events)
				snapshot, row := l.snapshot(), l.row()
				if c.speaks == "-" {
					c.speaks = ""
				}
				jobs := snapshot.Current().Jobs
				last := jobs[len(jobs)-1]
				if last.Line != c.speaks || snapshot.Thread.Status != c.status || DeriveThreadState(SummarizeThread(snapshot)) != c.state {
					t.Errorf("ticket: line %q, %s, %s", last.Line, snapshot.Thread.Status, DeriveThreadState(SummarizeThread(snapshot)))
				}
				if row.LatestJob != last.ID || row.Status != c.status || DeriveThreadState(row) != c.state || row.Question != c.question {
					t.Errorf("Board: job of line %q, %s, %s, question %q", snapshot.lineOf(row.LatestJob), row.Status, DeriveThreadState(row), row.Question)
				}
				if got := l.told(); got != c.told {
					t.Errorf("inbox got %q, want %q", got, c.told)
				}
				// The Job listing has the status of the ticket on its latest run, and never reads the runs itself.
				list, err := store.(interface {
					ListJobs(context.Context, uint64, uint64, int) (JobPage, error)
				}).ListJobs(t.Context(), 0, 0, 50)
				if err != nil {
					t.Fatal(err)
				}
				shown := ""
				for _, job := range list.Jobs {
					shown += string(job.RequestStatus)
				}
				if shown != string(c.status) {
					t.Errorf("Job listing: %q", shown)
				}
				// Work for me finds a ticket that waits behind a later run.
				work, err := store.ListThreadWork(t.Context(), ThreadWorkQuery{Person: "anna", Open: everyProject, Limit: 10, FinishedLimit: 10})
				if err != nil {
					t.Fatal(err)
				}
				waits := c.state != ThreadStateWorking && c.state != ThreadStateQueued
				if got := len(work.Waiting.Threads) == 1; got != waits {
					t.Errorf("waiting %v, want %v", got, waits)
				}
			})
		})
	}
}

// An answer starts a run in the line of work that asked. The next question is then the one to answer.
func TestPostgresAnswerGoesToTheRunThatAsked(t *testing.T) {
	forEachLineStore(t, func(t *testing.T, store ThreadStore) {
		l := newLineTicket(t, store)
		l.play("a:asks b:asks c:running")
		for i, want := range []string{"a", "b"} {
			entry, err := store.(EntryStore).AddComment(t.Context(), Comment{ThreadID: l.id, Author: "anna", Key: fmt.Sprint("answer-", i), Body: "Yes", CanStart: true, Agent: "codex"})
			if err != nil || entry.JobID == "" {
				t.Fatalf("answer %d: %+v %v", i, entry, err)
			}
			if got := l.snapshot().lineOf(entry.JobID); got != want {
				t.Errorf("answer %d went to line %q, want %q", i, got, want)
			}
		}
		if got := l.snapshot(); got.Thread.Status != ThreadStatusInProgress || len(got.lines()) != 3 {
			t.Errorf("after the answers: %s, lines %q", got.Thread.Status, got.lines())
		}
	})
	// The same with a new run instead of a comment.
	forEachLineStore(t, func(t *testing.T, store ThreadStore) {
		l := newLineTicket(t, store)
		l.play("a:asks b:done")
		snapshot, job, _, err := store.AdmitThreadJobAs(l.id, "answer", "anna", Request{Repository: "bakery", Task: "Yes"})
		if err != nil || snapshot.lineOf(job.ID) != "a" {
			t.Fatalf("answer went to line %q, %v", snapshot.lineOf(job.ID), err)
		}
		replay, again, replayed, err := store.AdmitThreadJobAs(l.id, "answer", "anna", Request{Repository: "bakery", Task: "Yes"})
		if err != nil || !replayed || again.ID != job.ID || len(replay.Jobs) != 3 {
			t.Errorf("replay: %v %q, %d runs, %v", replayed, again.ID, len(replay.Jobs), err)
		}
	})
}

// A comment follows the line of work the Board shows, also when that line lost its Worker. It waits for the next run
// there, and starts nothing in a line that failed.
func TestPostgresCommentFollowsAnInterruptedRun(t *testing.T) {
	check := func(t *testing.T, l *lineTicket, lost string) {
		t.Helper()
		if row := l.row(); row.LatestJob != lost || row.Status != ThreadStatusNeedAttention {
			t.Fatalf("Board: run %q, %s, want %q", row.LatestJob, row.Status, lost)
		}
		entry, err := l.store.(EntryStore).AddComment(t.Context(), Comment{ThreadID: l.id, Author: "anna", Key: "go-on", Body: "Go on", CanStart: true, Agent: "codex"})
		if err != nil || entry.JobID != "" || entry.Delivery != "next_run" {
			t.Errorf("comment: run %q, %s, %v", entry.JobID, entry.Delivery, err)
		}
		if got := len(l.snapshot().Jobs); got != 2 {
			t.Errorf("%d runs, want 2", got)
		}
	}
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(privateSQLiteDir(t), "jobs.db")
		store, err := OpenSQLiteStore(path, workConfig())
		if err != nil {
			t.Fatal(err)
		}
		l := newLineTicket(t, store)
		l.play("b:failed")
		lost := l.begin("a")
		l.claim()
		store.Close()
		store, err = OpenSQLiteStore(path, workConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(store.Close)
		l.store = store
		check(t, l, lost)
	})
	t.Run("postgres", func(t *testing.T) {
		store := postgresTicketStoreWithConfig(t, workConfig())
		l := newLineTicket(t, store)
		l.play("b:failed")
		lost := l.begin("a")
		l.claim()
		if _, err := store.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=now()-interval '1 minute' WHERE job_id=$1`, lost); err != nil {
			t.Fatal(err)
		}
		check(t, l, lost)
	})
}

// An instruction that stops a run starts the next run in the line of the stopped one, not in the line that asks.
func TestPostgresStopInstructionStaysInItsLine(t *testing.T) {
	forEachLineStore(t, func(t *testing.T, store ThreadStore) {
		l := newLineTicket(t, store)
		l.play("a:asks")
		stopped := l.begin("b")
		attempt := l.claim()
		if _, err := store.(EntryStore).AddComment(t.Context(), Comment{ThreadID: l.id, Author: "anna", Key: "stop", Body: "Instead", CanStart: true, Stop: true, SteerJobID: stopped, Agent: "codex"}); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishAttempt(attempt, StatusCanceled); err != nil {
			t.Fatal(err)
		}
		jobs := l.snapshot().Jobs
		if last := jobs[len(jobs)-1]; len(jobs) != 3 || last.Line != "b" {
			t.Errorf("%d runs, the last in line %q", len(jobs), last.Line)
		}
	})
}

// The status PostgreSQL derives itself is the status of decide, for each state of three runs in two lines of work, with
// and without GitHub checks. A running Job without a Worker lease is interrupted.
func TestPostgresStatusIsTheRule(t *testing.T) {
	store := postgresTicketStoreWithConfig(t, workConfig())
	l := newLineTicket(t, store)
	ids := []string{l.begin(""), l.begin("a"), l.begin("a")}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	compare := func(about string) {
		t.Helper()
		tx, err := store.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		got, err := postgresLineMoment(t.Context(), tx, l.id, "a")
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := store.threadSnapshotTx(t.Context(), tx, l.id, "")
		if err != nil {
			t.Fatal(err)
		}
		work := snapshot.inLine("a").lineStatus(func(id string) bool { return store.recoveryNeededWithQuery(t.Context(), tx, id) })
		if got.ticket != snapshot.Thread.Status || got.work != work {
			t.Errorf("%s: SQL %s and %s, Go %s and %s", about, got.ticket, got.work, snapshot.Thread.Status, work)
		}
	}
	states := []string{"queued", "running", "succeeded", "asked", "failed", "canceled"}
	for _, gate := range []string{"", "waiting", "failed", "passed"} {
		if gate == "waiting" {
			exec(`INSERT INTO factory_ticket_steps(job_id,kind,builder,checker,round) VALUES($1,'build','codex','claude',1)`, ids[0])
		}
		if gate != "" {
			exec(`UPDATE factory_ticket_steps SET github_checks=jsonb_build_object('state',$1::text)`, gate)
		}
		for n := range len(states) * len(states) * len(states) {
			about := gate
			exec(`DELETE FROM factory_job_verification_evidence`)
			for i, id := range ids {
				state := states[n/[]int{1, 6, 36}[i]%6]
				about += " " + state
				status := state
				if state == "asked" {
					status = "succeeded"
					exec(`INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES($1,'{"awaiting_answer":{"question":"Which?"}}',now())`, id)
				}
				exec(`UPDATE factory_jobs SET status=$1 WHERE id=$2`, status, id)
			}
			compare(about)
		}
	}
}

// The one known difference: an automatic pull request update of a ticket with steps is work in the Job listing and for
// notices, and no turn on the Board.
func TestPostgresStatusCountsAnUpdate(t *testing.T) {
	store := postgresTicketStoreWithConfig(t, workConfig())
	l := newLineTicket(t, store)
	l.play("-:done")
	built := l.snapshot().Jobs[0].ID
	if _, err := store.db.Exec(`INSERT INTO factory_ticket_steps(job_id,kind,builder,checker,round,finished) VALUES($1,'build','codex','@skip',1,true)`, built); err != nil {
		t.Fatal(err)
	}
	update := l.begin("")
	if _, err := store.db.Exec(`UPDATE factory_jobs SET request_json=jsonb_set(request_json::jsonb,'{update_of}',to_jsonb($2::text))::text WHERE id=$1`, update, built); err != nil {
		t.Fatal(err)
	}
	if row := l.row(); row.Status != ThreadStatusDone || row.LatestJob != built {
		t.Errorf("Board: %s, run %q", row.Status, row.LatestJob)
	}
	list, err := store.ListJobs(t.Context(), 0, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	shown := ""
	for _, job := range list.Jobs {
		shown += string(job.RequestStatus)
	}
	if shown != string(ThreadStatusInProgress) {
		t.Errorf("Job listing: %q", shown)
	}
	if _, err := store.Cancel(update); err != nil {
		t.Fatal(err)
	}
	if got := l.told(); got != "done done" {
		t.Errorf("inbox got %q", got)
	}
}

// A pull request stays on the ticket, and can be updated, while another line of work speaks for it.
func TestPullRequestOfAnotherLine(t *testing.T) {
	pr := &ProviderOutcome{URL: "https://github.com/o/r/pull/7", Number: 7}
	s := ThreadSnapshot{Jobs: []Snapshot{{ID: "1", Line: "a", Status: StatusSucceeded, Provider: pr}, {ID: "2", Line: "b", Status: StatusFailed}}}
	got := SummarizeThread(s)
	if got.LatestJob != "2" || got.PullRequest == nil || got.PullRequest.Number != 7 {
		t.Errorf("summary shows run %q and pull request %+v", got.LatestJob, got.PullRequest)
	}
	if !s.CanUpdate("1") || s.CanUpdate("2") || s.followupLine("1") != "a" || s.followupLine("") != "b" {
		t.Error("an update does not join the line of its pull request")
	}
	if d := s.ReviewDecision(); d.LatestID != "2" {
		t.Errorf("approval is for run %q", d.LatestID)
	}
}

// An agent assigned to the ticket starts the ticket's own line, also when an agent already ran in another.
func TestPostgresAssignmentAfterAnotherLine(t *testing.T) {
	forEachLineStore(t, func(t *testing.T, store ThreadStore) {
		l := newLineTicket(t, store)
		l.play("a:done")
		got, err := store.AssignThreadAgentAs(l.id, "", "root", true, "codex", true)
		if err != nil || got.Job == nil || got.Thread.lineOf(got.Job.ID) != "" {
			t.Errorf("assignment: %+v %v", got.Job, err)
		}
	})
}

// The status of one ticket, read when a run ends, can use an index for every table. Without this setting PostgreSQL
// reads the nearly empty tables of a test as a whole, so this does not show the plan for a real history.
func TestPostgresLineStatusCanUseIndexes(t *testing.T) {
	store := postgresTicketStoreWithConfig(t, workConfig())
	l := newLineTicket(t, store)
	l.play("a:asks b:done")
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SET LOCAL enable_seqscan=off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(`EXPLAIN `+postgresMomentSQL, l.id, "a")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(line, "Seq Scan") {
			t.Errorf("no index for: %s", line)
		}
	}
}
