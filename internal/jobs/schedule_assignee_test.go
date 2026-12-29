package restjobs

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteScheduleAssignee(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "schedule.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkScheduleAssignee(t, store)
}

func TestPostgresScheduleAssignee(t *testing.T) { checkScheduleAssignee(t, postgresTicketStore(t)) }

func checkScheduleAssignee(t *testing.T, store interface {
	ScheduleStore
	ScheduleBatchDispatcher
	ThreadStore
	NotificationStore
	SetScheduleDirectory(ScheduleDirectory)
}) {
	enabled := true
	store.SetScheduleDirectory(ScheduleDirectory{Assignable: func(id string) bool { return enabled && id == "bob" }})
	input := ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "Check inventory", Assignee: &ScheduleAssignee{Kind: "person", Owner: "bob"}}
	schedule, _, err := store.CreateSchedule("alice", "assigned", input)
	if err != nil {
		t.Fatal(err)
	}
	input.Assignee = nil
	schedule, err = store.MutateSchedule(schedule.ID, "alice", schedule.Revision, ScheduleEdit, &input)
	if err != nil || schedule.Assignee.Owner != "bob" {
		t.Fatalf("edit without assignee: %+v %v", schedule, err)
	}
	first := schedule.NextOccurrence()
	// Race two dispatchers, then fire again with the first ticket still open.
	for _, at := range []time.Time{first, first.Add(time.Minute)} {
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- store.DispatchDueScheduleOccurrences(t.Context(), at, 1) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
	}
	page, err := store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, 0, 10)
	if err != nil || len(page.Runs) != 2 || page.Runs[0].ThreadID == page.Runs[1].ThreadID {
		t.Fatalf("runs %+v %v", page, err)
	}
	for _, run := range page.Runs {
		ticket, err := store.GetThreadForPrincipal(run.ThreadID, "bob")
		if err != nil || run.JobID != "" || ticket.Thread.Submitter != "alice" || ticket.Thread.Owner != "bob" || ticket.Thread.Status != ThreadStatusTodo || len(ticket.Jobs) != 0 {
			t.Fatalf("ticket %+v %v", ticket, err)
		}
	}
	notices, err := store.ListNotificationsForPrincipal(t.Context(), "bob", OpenProjects{All: true}, 0, 10)
	if err != nil || len(notices.Notifications) != 2 {
		t.Fatalf("notices %+v %v", notices, err)
	}
	enabled = false
	now, err := store.RunScheduleNow(schedule.ID, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := store.GetThread(now.ThreadID)
	if err != nil || ticket.Thread.Owner != "" || ticket.Thread.Status != ThreadStatusTodo {
		t.Fatalf("removed owner %+v %v", ticket, err)
	}
	input.Cron = "0 9 * * 1"
	input.Assignee = &ScheduleAssignee{Kind: "agent", Agent: "claude"}
	schedule, err = store.MutateSchedule(schedule.ID, "alice", schedule.Revision, ScheduleEdit, &input)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DispatchDueScheduleOccurrences(t.Context(), schedule.NextOccurrence(), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunScheduleNow(schedule.ID, "alice", false); err != nil {
		t.Fatal(err)
	}
	page, err = store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, 0, 2)
	if err != nil || len(page.Runs) != 2 || !page.HasMore {
		t.Fatalf("mixed runs %+v %v", page, err)
	}
	for _, run := range page.Runs {
		job, err := store.Get(run.JobID)
		if err != nil || job.Request.Agent != "claude" {
			t.Fatalf("agent %+v %v", job, err)
		}
	}
	older, err := store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, page.NextBefore, 1)
	if err != nil || len(older.Runs) != 1 || older.Runs[0].ThreadID != now.ThreadID {
		t.Fatalf("older %+v %v", older, err)
	}
}

type scheduleKindStore interface {
	ScheduleStore
	ScheduleKindDispatcher
	ThreadStore
	NotificationStore
	Cancel(id string) (Snapshot, error)
	SetScheduleDirectory(ScheduleDirectory)
}

func bobDirectory(sessions bool) ScheduleDirectory {
	return ScheduleDirectory{Assignable: func(id string) bool { return id == "bob" }, Sessions: sessions}
}

func personSchedule(t *testing.T, store ScheduleStore, key string) Schedule {
	t.Helper()
	schedule, _, err := store.CreateSchedule("alice", key, ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "Check inventory", Assignee: &ScheduleAssignee{Kind: "person", Owner: "bob"}})
	if err != nil {
		t.Fatal(err)
	}
	return schedule
}

func scheduleRunCount(t *testing.T, store ScheduleStore, id string) int {
	t.Helper()
	page, err := store.ListScheduleRuns(id, "alice", false, OpenProjects{All: true}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Runs)
}

// While no agent can take work, only a teammate's ticket is created. The agent's occurrence is still due later.
func checkScheduleKinds(t *testing.T, store scheduleKindStore) {
	store.SetScheduleDirectory(bobDirectory(false))
	person := personSchedule(t, store, "person")
	agent, _, err := store.CreateSchedule("alice", "agent", ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "Update dependencies", Assignee: &ScheduleAssignee{Kind: "agent", Agent: "claude"}})
	if err != nil {
		t.Fatal(err)
	}
	due := agent.NextOccurrence()
	if person.NextOccurrence().After(due) {
		due = person.NextOccurrence()
	}
	for _, step := range []struct {
		kinds         []string
		person, agent int
	}{{[]string{"person"}, 1, 0}, {[]string{"person", "agent"}, 1, 1}} {
		if err := store.DispatchDueScheduleKinds(t.Context(), due, 8, step.kinds); err != nil {
			t.Fatal(err)
		}
		if p, a := scheduleRunCount(t, store, person.ID), scheduleRunCount(t, store, agent.ID); p != step.person || a != step.agent {
			t.Fatalf("kinds %v: person runs=%d agent runs=%d, want %d and %d", step.kinds, p, a, step.person, step.agent)
		}
	}
	// The agent stays away: its first run waits, and later occurrences are skipped, not queued behind it.
	for minute := 1; minute <= 2; minute++ {
		if err := store.DispatchDueScheduleKinds(t.Context(), due.Add(time.Duration(minute)*time.Minute+30*time.Second), 8, []string{"person", "agent"}); err != nil {
			t.Fatal(err)
		}
	}
	waiting, err := store.GetSchedule(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	skipped := waiting.SkippedOccurrences()
	if p, a := scheduleRunCount(t, store, person.ID), scheduleRunCount(t, store, agent.ID); p != 3 || a != 1 || skipped == nil || skipped.Count != 2 || waiting.PendingOccurrence() != nil {
		t.Fatalf("while the agent is away: person runs=%d agent runs=%d schedule %+v", p, a, waiting)
	}
	page, err := store.ListScheduleRuns(agent.ID, "alice", false, OpenProjects{All: true}, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if ticket, err := store.GetThread(page.Runs[0].ThreadID); err != nil || ticket.Thread.Owner != "" || ticket.Thread.OwnerChangedAt != nil {
		t.Fatalf("inactive schedule maker became ticket owner: %+v, %v", ticket.Thread, err)
	}
	if _, err := store.Cancel(page.Runs[0].JobID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompleteThreadAs(page.Runs[0].ThreadID, "alice", false); err != nil {
		t.Fatal(err)
	}
	if err := store.DispatchDueScheduleKinds(t.Context(), due.Add(3*time.Minute), 8, []string{"agent"}); err != nil {
		t.Fatal(err)
	}
	if a := scheduleRunCount(t, store, agent.ID); a != 2 {
		t.Fatalf("agent runs=%d after the ticket of the waiting one was closed, want 2", a)
	}
}

func TestSQLiteScheduleKinds(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "kinds.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkScheduleKinds(t, store)
}

func TestPostgresScheduleKinds(t *testing.T) { checkScheduleKinds(t, postgresTicketStore(t)) }

// A failure after the ticket and its notice were written must leave neither, and the retry creates exactly one.
func checkScheduleTicketRollback(t *testing.T, store scheduleKindStore, db *sql.DB, inject, remove string) {
	store.SetScheduleDirectory(bobDirectory(true))
	schedule := personSchedule(t, store, "rollback")
	count := func(want int) {
		t.Helper()
		for _, table := range []string{"factory_threads", "factory_thread_notifications", "factory_schedule_runs"} {
			var got int
			if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&got); err != nil || got != want {
				t.Fatalf("%s rows=%d err=%v, want %d", table, got, err, want)
			}
		}
	}
	if _, err := db.Exec(inject); err != nil {
		t.Fatal(err)
	}
	if err := store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds); err == nil {
		t.Fatal("dispatch succeeded, want the injected failure")
	}
	count(0)
	if _, err := db.Exec(remove); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.DispatchDueScheduleKinds(t.Context(), schedule.NextOccurrence(), 1, allScheduleKinds); err != nil {
			t.Fatal(err)
		}
	}
	count(1)
}

func TestSQLiteScheduleTicketRollsBackAndRetriesOnce(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "rollback.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkScheduleTicketRollback(t, store, store.db,
		`CREATE TRIGGER fail_run BEFORE INSERT ON factory_schedule_runs BEGIN SELECT RAISE(ABORT, 'injected'); END`,
		`DROP TRIGGER fail_run`)
}

func TestPostgresScheduleTicketRollsBackAndRetriesOnce(t *testing.T) {
	store := postgresTicketStore(t)
	checkScheduleTicketRollback(t, store, store.db,
		`ALTER TABLE factory_schedule_runs ADD CONSTRAINT fail_run CHECK (thread_id IS NULL)`,
		`ALTER TABLE factory_schedule_runs DROP CONSTRAINT fail_run`)
	var sessions bool
	if err := store.db.QueryRow(`SELECT thread_sessions FROM factory_threads`).Scan(&sessions); err != nil || !sessions {
		t.Fatalf("thread_sessions=%v err=%v, want the ticket marked for HTTP Workers", sessions, err)
	}
}

// Two servers share one database and dispatch the same occurrences at the same time.
func TestPostgresTwoServersCreateOneTicketPerOccurrence(t *testing.T) {
	first := postgresTicketStore(t)
	second, err := NewPostgresStore(postgresDBForSchema(t, os.Getenv("FACTORY_TEST_POSTGRES_URL"), currentTestSchema(t, first.db)), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer second.CloseStore()
	first.SetScheduleDirectory(bobDirectory(false))
	second.SetScheduleDirectory(bobDirectory(false))
	schedule := personSchedule(t, first, "two-servers")
	const occurrences = 5
	at := schedule.NextOccurrence()
	for range occurrences {
		start, results := make(chan struct{}), make(chan error, 4)
		for _, store := range []*PostgresStore{first, second, first, second} {
			go func() {
				<-start
				results <- store.DispatchDueScheduleOccurrences(t.Context(), at, 1)
			}()
		}
		close(start)
		for range 4 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		at = at.Add(time.Minute)
	}
	var tickets int
	if err := first.db.QueryRow(`SELECT COUNT(*) FROM factory_threads`).Scan(&tickets); err != nil || tickets != occurrences || scheduleRunCount(t, first, schedule.ID) != occurrences {
		t.Fatalf("tickets=%d err=%v, want %d tickets and runs", tickets, err, occurrences)
	}
}

const (
	oldScheduleAt = "2026-03-04T05:06:07Z"
	oldJob        = `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) VALUES('job-1','{"repository":"widget","task":"work"}','succeeded','` + oldScheduleAt + `','` + oldScheduleAt + `',1,'alice')`
	oldSchedule   = `INSERT INTO factory_schedules(id,owner,cron,repository,task,status,revision,created_at,updated_at,next_occurrence_at) VALUES('schedule-1','alice','0 9 * * *','widget','work','active',1,'` + oldScheduleAt + `','` + oldScheduleAt + `','2099-01-01T09:00:00Z')`
	oldRun        = `INSERT INTO factory_schedule_runs(schedule_id,occurrence_at,schedule_revision,job_id) VALUES('schedule-1','` + oldScheduleAt + `',1,'job-1')`
)

func checkMigratedSchedule(t *testing.T, store ScheduleStore) {
	t.Helper()
	schedule, err := store.GetSchedule("schedule-1")
	if err != nil || schedule.Assignee != (ScheduleAssignee{Kind: "automatic"}) {
		t.Fatalf("migrated schedule=%+v err=%v, want automatic", schedule, err)
	}
	page, err := store.ListScheduleRuns("schedule-1", "alice", false, OpenProjects{All: true}, 0, 10)
	if err != nil || len(page.Runs) != 1 || page.Runs[0].JobID != "job-1" || page.Runs[0].ThreadID != "" || page.Runs[0].Status != StatusSucceeded {
		t.Fatalf("migrated runs=%+v err=%v", page, err)
	}
}

func TestSQLiteScheduleAssigneeMigrationKeepsRuns(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "old.db")
	dsn, err := sqliteDSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	statements := []string{`CREATE TABLE factory_schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`}
	files, err := MigrationNames()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if filepath.Base(name) == "0047_schedule_assignee.sql" {
			break
		}
		payload, err := migrationFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		statements = append(statements, string(payload), `INSERT INTO factory_schema_migrations SELECT COUNT(*)+1,'`+filepath.Base(name)+`','`+oldScheduleAt+`' FROM factory_schema_migrations`)
	}
	for _, statement := range append(statements, oldJob, oldSchedule, oldRun) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkMigratedSchedule(t, store)
}

func TestPostgresScheduleAssigneeMigrationKeepsRuns(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL schedule migration coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	db := scopedPostgresDB(t, admin, dsn)
	statements := []string{`CREATE TABLE factory_rest_schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`}
	files, err := postgresMigrationNames()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if name == "0048_schedule_assignee.sql" {
			break
		}
		payload, err := postgresMigrationFiles.ReadFile("postgres_migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		statements = append(statements, string(payload), `INSERT INTO factory_rest_schema_migrations(version,name) SELECT COUNT(*)+1,'`+name+`' FROM factory_rest_schema_migrations`)
	}
	for _, statement := range append(statements, oldJob, oldSchedule, oldRun) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	store, err := NewPostgresStore(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	checkMigratedSchedule(t, store)
}
