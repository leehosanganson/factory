package restjobs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseThreadDueDate(t *testing.T) {
	for _, valid := range []string{"2026-12-15", "2028-02-29", "1999-01-01"} {
		if got, err := ParseThreadDueDate(valid); err != nil || got != valid {
			t.Errorf("ParseThreadDueDate(%q) = (%q,%v), want the same date", valid, got, err)
		}
	}
	for _, invalid := range []string{"", "2026-02-29", "2026-13-01", "2026-00-10", "2026-12-00", "15/12/2026", "2026-1-5", "2026-12-15T00:00:00Z", "2026-12-15 ", "20261215"} {
		if _, err := ParseThreadDueDate(invalid); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ParseThreadDueDate(%q) error=%v, want ErrInvalidInput", invalid, err)
		}
	}
}

func runThreadDueDateStore(t *testing.T, store ThreadStore) {
	t.Helper()
	created, _, err := store.AdmitThreadAs("due-thread", "alice", Request{Repository: "widget", Task: "dated work"})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Thread.ID
	if created.Thread.DueDate != "" {
		t.Fatalf("new Thread due date=%q, want none", created.Thread.DueDate)
	}

	set, err := store.AssignThreadDatesAs(id, "alice", false, "2026-12-15", nil)
	if err != nil || set.Thread.DueDate != "2026-12-15" || set.Thread.Owner != created.Thread.Owner {
		t.Fatalf("submitter sets due date=(%+v,%v), want 2026-12-15 and no owner change", set.Thread, err)
	}
	if _, err := store.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AssignThreadDatesAs(id, "bob", false, "2027-01-04", nil); err != nil {
		t.Fatalf("owner sets due date: %v", err)
	}
	if _, err := store.AssignThreadDatesAs(id, "mallory", false, "2027-01-05", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger set error=%v, want ErrNotFound", err)
	}
	if _, err := store.AssignThreadDatesAs(id, "bob", false, "2027-02-30", nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("impossible date error=%v, want ErrInvalidInput", err)
	}
	if _, err := store.AssignThreadDatesAs(id, "ops", true, "2027-01-06", nil); err != nil {
		t.Fatalf("operator sets due date: %v", err)
	}
	fetched, err := store.GetThreadForPrincipal(id, "alice")
	if err != nil || fetched.Thread.DueDate != "2027-01-06" || fetched.Thread.Owner != "bob" {
		t.Fatalf("submitter view after edits=(%+v,%v), want due 2027-01-06 and owner bob", fetched.Thread, err)
	}
	summaries, err := store.ListThreadsForPrincipal(t.Context(), "alice", OpenProjects{All: true}, 0, 0, 10)
	if err != nil || len(summaries.Threads) != 1 || summaries.Threads[0].DueDate != "2027-01-06" {
		t.Fatalf("listing=(%+v,%v), want one row due 2027-01-06", summaries.Threads, err)
	}
	if _, err := store.AssignThreadDatesAs(id, "ops", true, "", nil); err != nil {
		t.Fatalf("operator clears due date: %v", err)
	}
	cleared, err := store.GetThread(id)
	if err != nil || cleared.Thread.DueDate != "" || cleared.Thread.Owner != "bob" {
		t.Fatalf("after clear=(%+v,%v), want no due date and owner bob kept", cleared.Thread, err)
	}
	if _, err := store.AssignThreadDatesAs("missing-thread", "ops", true, "2027-01-06", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Thread error=%v, want ErrNotFound", err)
	}
}

// The start date is saved in the same write as the due date, and never stands after it.
func runThreadStartDateStore(t *testing.T, store ThreadStore) {
	t.Helper()
	id := boardTicket(t, store, "started")
	day := func(value string) *string { return &value }
	for _, step := range []struct {
		name, actor, due string
		start            *string
		wantErr          error
		wantDue, want    string
	}{
		{name: "a start without a due date", actor: "alice", start: day("2026-12-28"), want: "2026-12-28"},
		{name: "a due date leaves the start", actor: "alice", due: "2026-12-30", wantDue: "2026-12-30", want: "2026-12-28"},
		{name: "a due date before the stored start", actor: "alice", due: "2026-12-27", wantErr: ErrStartAfterDue, wantDue: "2026-12-30", want: "2026-12-28"},
		{name: "a start after the due date", actor: "alice", due: "2026-12-30", start: day("2026-12-31"), wantErr: ErrStartAfterDue, wantDue: "2026-12-30", want: "2026-12-28"},
		{name: "one day", actor: "alice", due: "2026-12-30", start: day("2026-12-30"), wantDue: "2026-12-30", want: "2026-12-30"},
		{name: "both move", actor: "alice", due: "2026-02-28", start: day("2026-02-01"), wantDue: "2026-02-28", want: "2026-02-01"},
		{name: "no real day", actor: "alice", due: "2026-02-28", start: day("2026-02-29"), wantErr: ErrInvalidInput, wantDue: "2026-02-28", want: "2026-02-01"},
		{name: "somebody else", actor: "mallory", due: "2026-02-28", start: day("2026-02-02"), wantErr: ErrNotFound, wantDue: "2026-02-28", want: "2026-02-01"},
		{name: "somebody else with a wrong order", actor: "mallory", due: "2026-01-01", wantErr: ErrNotFound, wantDue: "2026-02-28", want: "2026-02-01"},
		{name: "no due date leaves the start", actor: "alice", wantDue: "", want: "2026-02-01"},
		{name: "no start", actor: "alice", due: "2026-02-28", start: day(""), wantDue: "2026-02-28"},
	} {
		saved, err := store.AssignThreadDatesAs(id, step.actor, false, step.due, step.start)
		if !errors.Is(err, step.wantErr) || step.wantErr == nil && (saved.Thread.DueDate != step.wantDue || saved.Thread.StartDate != step.want) {
			t.Fatalf("%s: (%q to %q, %v), want (%q to %q, %v)", step.name, saved.Thread.StartDate, saved.Thread.DueDate, err, step.want, step.wantDue, step.wantErr)
		}
		held, err := store.GetThreadForPrincipal(id, "alice")
		if err != nil || held.Thread.DueDate != step.wantDue || held.Thread.StartDate != step.want {
			t.Fatalf("%s: stored (%q to %q, %v), want (%q to %q)", step.name, held.Thread.StartDate, held.Thread.DueDate, err, step.want, step.wantDue)
		}
		page, err := store.ListThreads(t.Context(), 0, 0, 1)
		if err != nil || len(page.Threads) != 1 || page.Threads[0].StartDate != step.want {
			t.Fatalf("%s: listed %+v (%v), want start %q", step.name, page.Threads, err, step.want)
		}
	}
}

func TestThreadDueDateMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runThreadDueDateStore(t, manager)
	runThreadStartDateStore(t, manager)
}

func TestThreadDueDateSQLiteReopen(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "thread-due-date.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runThreadDueDateStore(t, store)
	runThreadStartDateStore(t, store)
	created, _, err := store.AdmitThreadAs("due-reopen", "alice", Request{Repository: "widget", Task: "reopen work"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AssignThreadDatesAs(created.Thread.ID, "alice", false, "2026-12-20", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	got, err := reopened.GetThread(created.Thread.ID)
	if err != nil || got.Thread.DueDate != "2026-12-20" {
		t.Fatalf("due date after reopen=(%+v,%v), want 2026-12-20", got.Thread, err)
	}
}

// A Thread written before the due date column existed reads back with no due date and accepts one afterwards.
func TestThreadDueDateSQLiteMigrationLeavesOldThreadsUndated(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "thread-due-date-old.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.AdmitThreadAs("old-dated", "alice", Request{Repository: "widget", Task: "older request"})
	if err != nil {
		t.Fatal(err)
	}
	rewindBoardMigration(t, store.db, false)
	for _, statement := range []string{
		`DROP TABLE factory_agent_replies`,
		`DROP TABLE factory_thread_entries`,
		`DELETE FROM factory_schema_migrations WHERE version IN (35,36,37,38,39)`,
		`DROP TABLE factory_thread_agent_idempotency`,
		`ALTER TABLE factory_threads DROP COLUMN list_sequence`,
		`ALTER TABLE factory_threads DROP COLUMN agent`,
		`DROP INDEX factory_github_ticket`,
		`DROP INDEX factory_github_due`,
		`ALTER TABLE factory_threads DROP COLUMN github_key`,
		`ALTER TABLE factory_threads DROP COLUMN github_issue`,
		`ALTER TABLE factory_threads DROP COLUMN github_checked`,
		`ALTER TABLE factory_threads DROP COLUMN repository`,
		`ALTER TABLE factory_threads DROP COLUMN task`,
		`DELETE FROM factory_schema_migrations WHERE version=34`,
		`DROP TABLE factory_live_page_steps`,
		`DROP TABLE factory_live_pages`,
		`DROP TABLE factory_live_delegations`,
		`DELETE FROM factory_schema_migrations WHERE version=33`,
		`ALTER TABLE factory_threads DROP COLUMN due_date`,
		`DELETE FROM factory_schema_migrations WHERE version=32`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatalf("rewind %q: %v", statement, err)
		}
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	got, err := reopened.GetThread(created.Thread.ID)
	if err != nil || got.Thread.DueDate != "" || got.Thread.StartDate != "" || got.Thread.Submitter != "alice" {
		t.Fatalf("migrated Thread=(%+v,%v), want no due date and submitter alice", got.Thread, err)
	}
	if _, err := reopened.AssignThreadDatesAs(created.Thread.ID, "alice", false, "2026-12-21", nil); err != nil {
		t.Fatalf("set after migration: %v", err)
	}
}

func TestPostgresThreadDueDate(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL Thread due date coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runThreadDueDateStore(t, store)
	runThreadStartDateStore(t, store)
}
