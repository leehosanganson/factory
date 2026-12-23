package restjobs

import (
	"os"
	"slices"
	"testing"
)

// A PostgreSQL store reopened while a batch is sending under an expired lease reads it uncertain, the
// same as SQLite does after a restart.
func TestPostgresLiveSteerBatchSentBeforeRestartReadsUncertain(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL live steer restart coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	db := scopedPostgresDB(t, admin, dsn)
	store, err := NewPostgresStore(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	threadID, jobID, claim := liveFixture(t, store, true)
	addLiveSteer(t, store, threadID, jobID, "kept")
	if _, err := store.TakeLiveNotes(claim.Attempt, true); err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	store.expireLeaseForTest(jobID)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopenedDB := postgresDBForSchema(t, dsn, schema)
	reopened, err := newPostgresStore(reopenedDB, testConfig(), true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.CloseStore() })
	if got := liveEntries(t, reopened, threadID)["kept"]; got.LiveState != "uncertain" || got.Delivery != "next_run" {
		t.Fatalf("batch after PostgreSQL restart = %+v, want uncertain and next_run", got)
	}
}

// Migration 0046 adds the live steer columns to a PostgreSQL database that already has comments, a
// Thread and a Worker lease. The rows keep their values and the new columns start empty or zero.
func TestPostgresLiveSteerMigrationKeepsExistingRows(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL live steer migration coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	db := scopedPostgresDB(t, admin, dsn)
	files, err := postgresMigrationNames()
	if err != nil {
		t.Fatal(err)
	}
	steer := slices.Index(files, "0046_live_steer.sql")
	if steer < 0 {
		t.Fatal("0046_live_steer.sql is missing from the PostgreSQL migrations")
	}
	if _, err := db.Exec(`CREATE TABLE factory_rest_schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatal(err)
	}
	for index, name := range files[:steer] {
		payload, err := postgresMigrationFiles.ReadFile("postgres_migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(payload)); err != nil {
			t.Fatalf("apply PostgreSQL migration %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO factory_rest_schema_migrations(version,name) VALUES($1,$2)`, index+1, name); err != nil {
			t.Fatal(err)
		}
	}
	const at = "2026-03-04T05:06:07Z"
	seed := []string{
		`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) VALUES('job-1','{"repository":"widget","task":"work"}','running',$1,$1,1,'alice')`,
		`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES('thread-1','alice',$1,'job-1')`,
		`INSERT INTO factory_thread_entries(id,thread_id,kind,author_kind,author,body,job_id,delivery,created_at,idempotency_key) VALUES('entry-1','thread-1','comment','person','alice','steer me','job-1','delivered',$1,'key-1')`,
		`INSERT INTO factory_rest_worker_ownership(job_id,owner_token,generation,lease_until) VALUES('job-1','0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef',3,$1)`,
	}
	for _, sql := range seed {
		if _, err := db.Exec(sql, at); err != nil {
			t.Fatalf("seed %s: %v", sql, err)
		}
	}
	store, err := NewPostgresStore(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	var liveState *string
	var liveGeneration, liveBatch int64
	var delivery string
	if err := db.QueryRow(`SELECT live_state, live_generation, live_batch, delivery FROM factory_thread_entries WHERE id='entry-1'`).Scan(&liveState, &liveGeneration, &liveBatch, &delivery); err != nil {
		t.Fatal(err)
	}
	if liveState != nil || liveGeneration != 0 || liveBatch != 0 || delivery != "delivered" {
		t.Fatalf("entry after migration live_state=%v live_generation=%d live_batch=%d delivery=%s; want no live state, zero counters and delivery unchanged", liveState, liveGeneration, liveBatch, delivery)
	}
	var notesGeneration, ownerGeneration int64
	if err := db.QueryRow(`SELECT live_notes_generation, generation FROM factory_rest_worker_ownership WHERE job_id='job-1'`).Scan(&notesGeneration, &ownerGeneration); err != nil {
		t.Fatal(err)
	}
	if notesGeneration != 0 || ownerGeneration != 3 {
		t.Fatalf("ownership live_notes_generation=%d generation=%d; want 0 and the lease generation kept", notesGeneration, ownerGeneration)
	}
}
