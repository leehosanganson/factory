package restjobs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func runThreadOwnerStore(t *testing.T, store ThreadStore) {
	t.Helper()
	created, _, err := store.AdmitThreadAs("owner-thread", "alice", Request{Repository: "widget", Task: "owned work"})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Thread.ID
	if created.Thread.Owner != "" || created.Thread.OwnerChangedBy != "" || created.Thread.OwnerChangedAt != nil {
		t.Fatalf("new Thread owner=%+v, want unassigned with no change record", created.Thread)
	}

	changed, err := store.AssignThreadOwnerAs(id, "alice", false, "bob")
	if err != nil {
		t.Fatalf("submitter assigns owner: %v", err)
	}
	if changed.Thread.Owner != "bob" || changed.Thread.OwnerChangedBy != "alice" || changed.Thread.OwnerChangedAt == nil {
		t.Fatalf("after submitter assignment owner=%+v, want bob changed by alice", changed.Thread)
	}
	if changed.Thread.Submitter != "alice" {
		t.Fatalf("submitter changed to %q, want alice", changed.Thread.Submitter)
	}

	if _, err := store.AssignThreadOwnerAs(id, "mallory", false, "mallory"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger assignment error=%v, want ErrNotFound", err)
	}
	if _, err := store.AssignThreadOwnerAs(id, "alice", false, "carol"); err != nil {
		t.Fatalf("submitter assigns again while owner is bob: %v", err)
	}
	if _, err := store.AssignThreadOwnerAs(id, "bob", false, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("former owner assignment error=%v, want ErrNotFound", err)
	}

	byCarol, err := store.AssignThreadOwnerAs(id, "carol", false, "dave")
	if err != nil || byCarol.Thread.Owner != "dave" || byCarol.Thread.OwnerChangedBy != "carol" {
		t.Fatalf("current owner assignment=(%+v,%v), want dave changed by carol", byCarol.Thread, err)
	}

	byOperator, err := store.AssignThreadOwnerAs(id, "ops", true, "alice")
	if err != nil || byOperator.Thread.Owner != "alice" || byOperator.Thread.OwnerChangedBy != "ops" {
		t.Fatalf("operator assignment=(%+v,%v), want alice changed by ops", byOperator.Thread, err)
	}

	before := byOperator.Thread
	again, err := store.AssignThreadOwnerAs(id, "ops", true, "alice")
	if err != nil || again.Thread.Owner != "alice" || again.Thread.OwnerChangedBy != before.OwnerChangedBy || again.Thread.OwnerChangedAt == nil || !again.Thread.OwnerChangedAt.Equal(*before.OwnerChangedAt) {
		t.Fatalf("same owner again=(%+v,%v), want the earlier change record kept", again.Thread, err)
	}

	cleared, err := store.AssignThreadOwnerAs(id, "alice", false, "")
	if err != nil || cleared.Thread.Owner != "" || cleared.Thread.OwnerChangedBy != "alice" || cleared.Thread.OwnerChangedAt == nil {
		t.Fatalf("submitter clear=(%+v,%v), want unassigned changed by alice", cleared.Thread, err)
	}
	clearedAt := *cleared.Thread.OwnerChangedAt
	if _, err := store.AssignThreadOwnerAs(id, "mallory", false, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger clear error=%v, want ErrNotFound", err)
	}
	clearedAgain, err := store.AssignThreadOwnerAs(id, "alice", false, "")
	if err != nil || clearedAgain.Thread.Owner != "" || clearedAgain.Thread.OwnerChangedBy != "alice" || clearedAgain.Thread.OwnerChangedAt == nil || !clearedAgain.Thread.OwnerChangedAt.Equal(clearedAt) {
		t.Fatalf("repeat clear=(%+v,%v), want the earlier change record kept", clearedAgain.Thread, err)
	}
	if _, err := store.AssignThreadOwnerAs(id, "alice", false, "  "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank owner error=%v, want ErrInvalidInput", err)
	}
	if _, err := store.AssignThreadOwnerAs("missing-thread", "alice", true, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Thread error=%v, want ErrNotFound", err)
	}

	if _, err := store.CompleteThreadAs(id, "alice"); err != nil {
		t.Fatalf("submitter still completes after owner change: %v", err)
	}
	if _, err := store.CompleteThreadAs(id, "alice"); err != nil {
		t.Fatalf("repeat completion: %v", err)
	}
	fetched, err := store.GetThreadForPrincipal(id, "alice")
	if err != nil || fetched.Thread.Owner != "" || fetched.Thread.Submitter != "alice" {
		t.Fatalf("submitter view=(%+v,%v), want unassigned owner and submitter alice", fetched.Thread, err)
	}
	runMergedCompletion(t, store)
}

// runMergedCompletion checks who may close a Thread after its pull request merged:
// the submitter, the current owner or an operator, and nobody else.
func runMergedCompletion(t *testing.T, store ThreadStore) {
	t.Helper()
	for index, actor := range []struct {
		id       string
		operator bool
	}{{"alice", false}, {"bob", false}, {"ops", true}} {
		created, _, err := store.AdmitThreadAs(fmt.Sprintf("merged-%d", index), "alice", Request{Repository: "widget", Task: "merged work"})
		if err != nil {
			t.Fatal(err)
		}
		id := created.Thread.ID
		if _, err := store.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CompleteMergedThreadAs(id, "mallory", false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("stranger merged completion error=%v, want ErrNotFound", err)
		}
		if _, err := store.CompleteThreadAs(id, "bob"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("owner plain completion error=%v, want ErrNotFound", err)
		}
		done, err := store.CompleteMergedThreadAs(id, actor.id, actor.operator)
		if err != nil || done.Thread.CompletedAt == nil || done.Thread.CompletedBy != actor.id || done.Thread.Submitter != "alice" {
			t.Fatalf("%s merged completion=(%+v,%v), want completed by %s", actor.id, done.Thread, err, actor.id)
		}
		again, err := store.CompleteMergedThreadAs(id, "alice", false)
		if err != nil || again.Thread.CompletedBy != actor.id || !again.Thread.CompletedAt.Equal(*done.Thread.CompletedAt) {
			t.Fatalf("repeat merged completion=(%+v,%v), want the first completion kept", again.Thread, err)
		}
	}
	if _, err := store.CompleteMergedThreadAs("missing-thread", "ops", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Thread error=%v, want ErrNotFound", err)
	}
}

func TestThreadOwnerMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runThreadOwnerStore(t, manager)
}

func TestThreadOwnerSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "thread-owner.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runThreadOwnerStore(t, store)
	created, _, err := store.AdmitThreadAs("owner-reopen", "alice", Request{Repository: "widget", Task: "reopen work"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AssignThreadOwnerAs(created.Thread.ID, "alice", false, "bob"); err != nil {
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
	if err != nil || got.Thread.Owner != "bob" || got.Thread.OwnerChangedBy != "alice" || got.Thread.OwnerChangedAt == nil {
		t.Fatalf("owner after reopen=(%+v,%v), want bob changed by alice", got.Thread, err)
	}
}

func TestThreadOwnerSQLiteMigrationLeavesOldThreadsUnassigned(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "thread-owner-old.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := store.AdmitThreadAs("old-thread", "alice", Request{Repository: "widget", Task: "older request"})
	if err != nil {
		t.Fatal(err)
	}
	// Rewind to the schema before the owner columns existed, then reopen so the
	// migration runs again over a Thread created before the owner was recorded.
	for _, statement := range []string{
		`DROP TABLE factory_agent_replies`,
		`DROP TABLE factory_thread_entries`,
		`DELETE FROM factory_schema_migrations WHERE version IN (35,36,37,38,39,40)`,
		`DROP TABLE factory_thread_agent_idempotency`,
		`ALTER TABLE factory_threads DROP COLUMN list_sequence`,
		`ALTER TABLE factory_threads DROP COLUMN agent`,
		`ALTER TABLE factory_threads DROP COLUMN repository`,
		`ALTER TABLE factory_threads DROP COLUMN task`,
		`DELETE FROM factory_schema_migrations WHERE version=34`,
		`DROP TABLE factory_live_page_comments`,
		`DROP TABLE factory_live_page_steps`,
		`DROP TABLE factory_live_pages`,
		`DROP TABLE factory_live_delegations`,
		`DELETE FROM factory_schema_migrations WHERE version=33`,
		`ALTER TABLE factory_threads DROP COLUMN due_date`,
		`DELETE FROM factory_schema_migrations WHERE version=32`,
		`ALTER TABLE factory_threads DROP COLUMN owner_changed_at`,
		`ALTER TABLE factory_threads DROP COLUMN owner_changed_by`,
		`ALTER TABLE factory_threads DROP COLUMN owner`,
		`DELETE FROM factory_schema_migrations WHERE version=31`,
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
	if err != nil || got.Thread.Owner != "" || got.Thread.Submitter != "alice" || got.Thread.OwnerChangedBy != "" || got.Thread.OwnerChangedAt != nil {
		t.Fatalf("migrated Thread=(%+v,%v), want unassigned with submitter alice and no change record", got.Thread, err)
	}
	if _, err := reopened.AssignThreadOwnerAs(created.Thread.ID, "alice", false, "bob"); err != nil {
		t.Fatalf("assign after migration: %v", err)
	}
}

func TestPostgresThreadOwner(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL Thread owner coverage")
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
	runThreadOwnerStore(t, store)
}
