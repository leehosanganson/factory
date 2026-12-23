package restjobs

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// Migration 0045 adds the live steer columns to a database that already has comments, a Thread and a
// Worker lease. The rows must keep their values, and the new columns must start empty or zero.
func TestSQLiteLiveSteerMigrationKeepsExistingRows(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "pre-live-steer.db")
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
	if filepath.Base(files[44]) != "0045_live_steer.sql" {
		t.Fatalf("migration 45 is %s, want 0045_live_steer.sql", files[44])
	}
	for index, name := range files[:44] {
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
		{`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence) VALUES('job-1',?,'running',?,?,1)`, []any{`{"repository":"widget","task":"work"}`, at, at}},
		{`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES('thread-1','alice',?,'job-1')`, []any{at}},
		{`INSERT INTO factory_thread_entries(id,thread_id,kind,author_kind,author,body,job_id,delivery,created_at,idempotency_key) VALUES('entry-1','thread-1','comment','person','alice','steer me','job-1','delivered',?,'key-1')`, []any{at}},
		{`INSERT INTO factory_worker_ownership(job_id,owner_token,generation,acquired_at,lease_until) VALUES('job-1','token',3,?,?)`, []any{at, at}},
	}
	for _, row := range seed {
		if _, err := db.Exec(row.sql, row.args...); err != nil {
			t.Fatalf("seed %s: %v", row.sql, err)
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
	var liveState sql.NullString
	var liveGeneration, liveBatch int64
	var delivery string
	if err := store.db.QueryRow(`SELECT live_state, live_generation, live_batch, delivery FROM factory_thread_entries WHERE id='entry-1'`).Scan(&liveState, &liveGeneration, &liveBatch, &delivery); err != nil {
		t.Fatal(err)
	}
	if liveState.Valid || liveGeneration != 0 || liveBatch != 0 || delivery != "delivered" {
		t.Fatalf("entry after migration live_state=%v live_generation=%d live_batch=%d delivery=%s; want no live state, zero counters and delivery unchanged", liveState, liveGeneration, liveBatch, delivery)
	}
	var notesGeneration, ownerGeneration int64
	if err := store.db.QueryRow(`SELECT live_notes_generation, generation FROM factory_worker_ownership WHERE job_id='job-1'`).Scan(&notesGeneration, &ownerGeneration); err != nil {
		t.Fatal(err)
	}
	if notesGeneration != 0 || ownerGeneration != 3 {
		t.Fatalf("ownership live_notes_generation=%d generation=%d; want 0 and the lease generation kept", notesGeneration, ownerGeneration)
	}
}
