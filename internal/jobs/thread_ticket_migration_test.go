package restjobs

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// The 0034 migration rebuilds factory_threads with foreign key enforcement off. A version-33
// database with a row in every child table must keep every row and column, end with a nullable
// initial_job_id, and enforce foreign keys again.
func TestSQLiteTicketMigrationRebuildsThreadsWithoutLosingChildren(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "pre-v34.db")
	dsn, err := sqliteDSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE factory_schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	files, err := MigrationNames()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(files[33]) != "0034_tickets.sql" {
		t.Fatalf("migration 34 is %s, want 0034_tickets.sql", files[33])
	}
	for index, name := range files[:33] {
		payload, err := migrationFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(payload)); err != nil {
			t.Fatalf("apply SQLite migration %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO factory_schema_migrations(version,name,applied_at) VALUES(?,?,?)`, index+1, filepath.Base(name), "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}

	const at = "2026-03-04T05:06:07Z"
	seed := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence) VALUES(?,?,'queued',?,?,?)`, []any{"job-1", `{"repository":"widget","task":"first"}`, at, at, 1}},
		{`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence) VALUES(?,?,'queued',?,?,?)`, []any{"job-2", `{"repository":"widget","task":"follow-up"}`, at, at, 2}},
		{`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence) VALUES(?,?,'queued',?,?,?)`, []any{"job-3", `{"repository":"widget","task":"second thread"}`, at, at, 3}},
		{`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id,completed_at,completed_by,done_cycle,owner,owner_changed_by,owner_changed_at,due_date) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			[]any{"thread-full", "alice", at, "job-1", at, "alice", 2, "bob", "alice", at, "2026-04-01"}},
		{`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES(?,?,?,?)`, []any{"thread-bare", "carol", at, "job-3"}},
		{`INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES(?,?,?,?)`, []any{"thread-full", "job-1", 1, at}},
		{`INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES(?,?,?,?)`, []any{"thread-full", "job-2", 2, at}},
		{`INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES(?,?,?,?)`, []any{"thread-bare", "job-3", 1, at}},
		{`INSERT INTO factory_thread_idempotency(principal_id,key,thread_id,request_json) VALUES(?,?,?,?)`, []any{"alice", "create-key", "thread-full", `{"repository":"widget","task":"first"}`}},
		{`INSERT INTO factory_thread_job_idempotency(principal_id,thread_id,key,job_id,request_json) VALUES(?,?,?,?,?)`, []any{"alice", "thread-full", "follow-key", "job-2", `{"repository":"widget","task":"follow-up"}`}},
		{`INSERT INTO factory_thread_notifications(thread_id,done_cycle,owner,status,created_at) VALUES(?,?,?,?,?)`, []any{"thread-full", 1, "alice", "done", at}},
		{`INSERT INTO factory_thread_notifications(thread_id,done_cycle,owner,status,created_at) VALUES(?,?,?,?,?)`, []any{"thread-full", 2, "alice", "needs_answer", at}},
		{`INSERT INTO factory_github_issue_webhook_deliveries(delivery_id,body_sha256,thread_id,created_at) VALUES(?,?,?,?)`, []any{"delivery-1", strings.Repeat("a", 64), "thread-bare", at}},
		{`INSERT INTO factory_goals(id,project,name,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?)`, []any{"goal-1", "widget", "Launch", "alice", at, at}},
		{`INSERT INTO factory_goal_threads(thread_id,goal_id,attached_by,attached_at) VALUES(?,?,?,?)`, []any{"thread-full", "goal-1", "alice", at}},
	}
	for _, row := range seed {
		if _, err := db.Exec(row.sql, row.args...); err != nil {
			t.Fatalf("seed %s: %v", row.sql, err)
		}
	}

	children := threadChildTables(t, db)
	want := []string{"factory_github_issue_webhook_deliveries", "factory_goal_threads", "factory_thread_idempotency", "factory_thread_job_idempotency", "factory_thread_jobs", "factory_thread_notifications"}
	if !reflect.DeepEqual(children, want) {
		t.Fatalf("version-33 child tables of factory_threads = %v, want %v; seed the new table in this test", children, want)
	}
	before := map[string][]string{}
	columns := map[string][]string{}
	for _, table := range append([]string{"factory_threads", "factory_goals"}, children...) {
		columns[table] = tableColumns(t, db, table)
		before[table] = dumpRows(t, db, table, columns[table])
		if len(before[table]) == 0 {
			t.Fatalf("seed has no rows in %s", table)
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
	var version int
	if err := store.db.QueryRow(`SELECT MAX(version) FROM factory_schema_migrations`).Scan(&version); err != nil || version != latestVersion(t, MigrationNames) {
		t.Fatalf("migrated SQLite schema version=%d err=%v; want the latest", version, err)
	}
	for table, rows := range before {
		if got := dumpRows(t, store.db, table, columns[table]); !reflect.DeepEqual(got, rows) {
			t.Errorf("%s rows after migration = %v, want %v", table, got, rows)
		}
	}
	if got := dumpRows(t, store.db, "factory_threads", []string{"id", "task", "repository", "agent", "list_sequence"}); !reflect.DeepEqual(got, []string{"thread-bare||||<nil>", "thread-full||||<nil>"}) {
		t.Errorf("new Thread columns after migration = %v, want empty task, repository and agent and no list position", got)
	}

	var notNull int
	if err := store.db.QueryRow(`SELECT "notnull" FROM pragma_table_info('factory_threads') WHERE name='initial_job_id'`).Scan(&notNull); err != nil || notNull != 0 {
		t.Fatalf("initial_job_id notnull=%d err=%v; want nullable", notNull, err)
	}
	if _, err := store.db.Exec(`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES('ticket-thread','alice',?,NULL)`, at); err != nil {
		t.Fatalf("insert a Thread with no initial Job after migration: %v", err)
	}

	if _, err := store.db.Exec(`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence) VALUES('job-free',?,'queued',?,?,9)`, `{"repository":"widget","task":"unattached"}`, at, at); err != nil {
		t.Fatal(err)
	}
	var enforced int
	if err := store.db.QueryRow(`PRAGMA foreign_keys`).Scan(&enforced); err != nil || enforced != 1 {
		t.Fatalf("foreign_keys=%d err=%v after migration; want 1", enforced, err)
	}
	for _, bad := range []string{
		`INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES('missing-thread','job-free',1,'` + at + `')`,
		`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES('bad-thread','alice','` + at + `','missing-job')`,
		`INSERT INTO factory_goal_threads(thread_id,goal_id,attached_by,attached_at) VALUES('missing-thread','goal-1','alice','` + at + `')`,
	} {
		if _, err := store.db.Exec(bad); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
			t.Errorf("%s: err=%v, want a foreign key failure", bad, err)
		}
	}
	rows, err := store.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	violation := rows.Next()
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if violation {
		t.Fatal("PRAGMA foreign_key_check reports a violation after migration")
	}

	snapshot, err := store.GetThread("thread-full")
	if err != nil || len(snapshot.Jobs) != 2 || snapshot.Thread.Owner != "bob" || snapshot.Thread.DueDate != "2026-04-01" || snapshot.Thread.CompletedAt == nil {
		t.Fatalf("migrated Thread = %+v err=%v; want both Jobs, its owner, due date and completion", snapshot, err)
	}
}

// threadChildTables lists the tables whose foreign keys reference factory_threads.
func threadChildTables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT DISTINCT m.name FROM sqlite_master m, pragma_foreign_key_list(m.name) f WHERE m.type='table' AND f."table"='factory_threads' ORDER BY m.name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return tables
}

func tableColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}

// dumpRows renders every row of table over columns as one string, sorted, so two dumps compare
// every value regardless of row order.
func dumpRows(t *testing.T, db *sql.DB, table string, columns []string) []string {
	t.Helper()
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = `"` + column + `"`
	}
	rows, err := db.Query(`SELECT ` + strings.Join(quoted, ",") + ` FROM ` + table)
	if err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	defer rows.Close()
	var dump []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(values))
		for i, value := range values {
			if bytes, ok := value.([]byte); ok {
				value = string(bytes)
			}
			parts[i] = fmt.Sprint(value)
		}
		dump = append(dump, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(dump)
	return dump
}
