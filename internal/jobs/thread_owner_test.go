package restjobs

import (
	"context"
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
	if created.Thread.Owner != "alice" || created.Thread.OwnerChangedBy != "alice" || created.Thread.OwnerChangedAt == nil {
		t.Fatalf("new Thread owner=%+v, want alice with a change record", created.Thread)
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

	if _, err := store.CompleteThreadAs(id, "alice", false); err != nil {
		t.Fatalf("submitter still completes after owner change: %v", err)
	}
	if _, err := store.CompleteThreadAs(id, "alice", false); err != nil {
		t.Fatalf("repeat completion: %v", err)
	}
	fetched, err := store.GetThreadForPrincipal(id, "alice")
	if err != nil || fetched.Thread.Owner != "" || fetched.Thread.Submitter != "alice" {
		t.Fatalf("submitter view=(%+v,%v), want unassigned owner and submitter alice", fetched.Thread, err)
	}
	runCompletion(t, store)
	runKeptThread(t, store)
}

// runKeptThread checks that keeping a run's pages finishes its Thread, and that only that finish can be undone.
func runKeptThread(t *testing.T, store ThreadStore) {
	t.Helper()
	admit := func(key string) (string, string) {
		created, _, err := store.AdmitThreadAs(key, "alice", Request{Repository: "widget", Task: "kept work"})
		if err != nil {
			t.Fatal(err)
		}
		return created.Thread.ID, created.Jobs[0].ID
	}
	id, run := admit("kept")
	must := func(what string, thread ThreadSnapshot, err error, by, kept string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		stored, err := store.GetThread(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, got := range []Thread{thread.Thread, stored.Thread} {
			if got.CompletedBy != by || (got.CompletedAt != nil) != (by != "") || got.KeptJobID != kept {
				t.Fatalf("%s: %+v, want finished by %q with kept run %q", what, got, by, kept)
			}
		}
	}
	if _, err := store.FinishKeptThreadAs(id, "mallory", false, run, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger finished a Thread: %v", err)
	}
	if _, err := store.FinishKeptThreadAs(id, "alice", false, "older-run", run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finished a Thread with a newer run: %v", err)
	}
	thread, err := store.FinishKeptThreadAs(id, "alice", false, run, run)
	must("keep", thread, err, "alice", run)
	thread, err = store.FinishKeptThreadAs(id, "ops", true, run, "other-run")
	must("second keep", thread, err, "alice", run)
	if _, err := store.ReopenKeptThreadAs(id, "mallory", false, run); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger reopened a Thread: %v", err)
	}
	thread, err = store.ReopenKeptThreadAs(id, "alice", false, "other-run")
	must("undo of another run", thread, err, "alice", run)
	thread, err = store.ReopenKeptThreadAs(id, "ops", true, run)
	must("undo", thread, err, "", "")
	thread, err = store.CompleteThreadAs(id, "alice", false)
	must("close by hand", thread, err, "alice", "")
	for _, kept := range []string{run, ""} {
		thread, err = store.ReopenKeptThreadAs(id, "alice", false, kept)
		must("undo after a close by hand", thread, err, "alice", "")
	}
}

// runCompletion checks who may close a Thread: the submitter, the current owner or an operator, and nobody else.
func runCompletion(t *testing.T, store ThreadStore) {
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
		if _, err := store.CompleteThreadAs(id, "mallory", false); !errors.Is(err, ErrNotFound) {
			t.Fatalf("stranger completion error=%v, want ErrNotFound", err)
		}
		done, err := store.CompleteThreadAs(id, actor.id, actor.operator)
		if err != nil || done.Thread.CompletedAt == nil || done.Thread.CompletedBy != actor.id || done.Thread.Submitter != "alice" {
			t.Fatalf("%s completion=(%+v,%v), want completed by %s", actor.id, done.Thread, err, actor.id)
		}
		again, err := store.CompleteThreadAs(id, "alice", false)
		if err != nil || again.Thread.CompletedBy != actor.id || !again.Thread.CompletedAt.Equal(*done.Thread.CompletedAt) {
			t.Fatalf("repeat completion=(%+v,%v), want the first completion kept", again.Thread, err)
		}
	}
	if _, err := store.CompleteThreadAs("missing-thread", "ops", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Thread error=%v, want ErrNotFound", err)
	}
}

// runThreadOwnerUndoStore takes owner changes back, and checks what a later start then does.
func runThreadOwnerUndoStore(t *testing.T, store ThreadStore) {
	t.Helper()
	ticket := func(name string) string {
		t.Helper()
		created, _, err := store.CreateTicketAs("owner-undo-"+name, "alice", Ticket{Repository: "widget", Task: name})
		if err != nil {
			t.Fatal(err)
		}
		return created.Thread.ID
	}
	assign := func(id, owner string) ThreadSnapshot {
		t.Helper()
		changed, err := store.AssignThreadOwnerAs(id, "alice", false, owner)
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}
	undo := func(id string, change ThreadSnapshot) (ThreadSnapshot, error) {
		return store.RestoreThreadOwnerAs(id, "alice", false, change.EarlierOwner, change.Thread.OwnerRevision())
	}
	start := func(id string) ThreadSnapshot {
		t.Helper()
		started, err := store.AssignThreadAgentAs(id, "", "alice", false, "codex", true)
		if err != nil || started.Job == nil {
			t.Fatalf("start=(%+v,%v), want a run", started, err)
		}
		return started.Thread
	}

	// Nobody had chosen: the undone ticket takes the person who starts it, and Bob's notice is gone.
	id := ticket("unchosen")
	bob := assign(id, "bob")
	if bob.EarlierOwner != (OwnerChoice{}) {
		t.Fatalf("earlier=%+v, want no choice", bob.EarlierOwner)
	}
	back, err := undo(id, bob)
	if err != nil || back.Thread.Owner != "" || back.Thread.OwnerChangedAt != nil || back.Thread.OwnerChangedBy != "" || back.Thread.OwnerRevision() != 0 {
		t.Fatalf("undo=(%+v,%v), want no trace of a choice", back.Thread, err)
	}
	notices, err := store.(interface {
		ListNotificationsForPrincipal(context.Context, string, OpenProjects, int64, int) (NotificationPage, error)
	}).ListNotificationsForPrincipal(context.Background(), "bob", OpenProjects{All: true}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, notice := range notices.Notifications {
		if notice.ThreadID == id {
			t.Errorf("Bob still has the notice %+v", notice)
		}
	}
	if _, err := undo(id, bob); !errors.Is(err, ErrOwnerConflict) {
		t.Errorf("undo twice error=%v, want ErrOwnerConflict", err)
	}
	if got := start(id); got.Thread.Owner != "alice" || got.Thread.OwnerChangedBy != "alice" {
		t.Errorf("start after undo owner=%+v, want alice", got.Thread)
	}

	// A cleared owner is a choice, so it stays cleared.
	id = ticket("cleared")
	assign(id, "bob")
	cleared := assign(id, "")
	if cleared.EarlierOwner != (OwnerChoice{Owner: "bob", Chosen: true}) {
		t.Errorf("earlier=%+v, want bob", cleared.EarlierOwner)
	}
	carol := assign(id, "carol")
	if back, err := undo(id, carol); err != nil || back.Thread.Owner != "" || back.Thread.OwnerChangedAt == nil {
		t.Fatalf("undo to cleared=(%+v,%v)", back.Thread, err)
	}
	if got := start(id); got.Thread.Owner != "" {
		t.Errorf("start after a restored clear owner=%q, want none", got.Thread.Owner)
	}

	// An earlier person comes back.
	id = ticket("person")
	assign(id, "bob")
	if back, err := undo(id, assign(id, "carol")); err != nil || back.Thread.Owner != "bob" || back.Thread.OwnerChangedAt == nil {
		t.Fatalf("undo to bob=(%+v,%v)", back.Thread, err)
	}

	// Anything newer wins, and only somebody who may change the owner can take it back.
	id = ticket("newer owner")
	bob = assign(id, "bob")
	if _, err := store.RestoreThreadOwnerAs(id, "mallory", false, bob.EarlierOwner, bob.Thread.OwnerRevision()); !errors.Is(err, ErrNotFound) {
		t.Errorf("stranger undo error=%v, want ErrNotFound", err)
	}
	carol = assign(id, "carol")
	if _, err := undo(id, bob); !errors.Is(err, ErrOwnerConflict) {
		t.Errorf("undo after another owner error=%v, want ErrOwnerConflict", err)
	}
	if got, err := store.GetThread(id); err != nil || got.Thread.Owner != "carol" || got.Thread.OwnerRevision() != carol.Thread.OwnerRevision() {
		t.Errorf("after a refused undo=(%+v,%v), want carol untouched", got.Thread, err)
	}
	id = ticket("newer run")
	bob = assign(id, "bob")
	start(id)
	if _, err := undo(id, bob); !errors.Is(err, ErrOwnerConflict) {
		t.Errorf("undo after a run started error=%v, want ErrOwnerConflict", err)
	}
	id = ticket("newer work")
	bob = assign(id, "bob")
	if _, err := store.SetThreadWorkingAs(id, "bob", false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := undo(id, bob); !errors.Is(err, ErrOwnerConflict) {
		t.Errorf("undo after bob started error=%v, want ErrOwnerConflict", err)
	}
	if _, err := store.SetThreadWorkingAs(id, "bob", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := undo(id, bob); !errors.Is(err, ErrOwnerConflict) {
		t.Errorf("undo after bob started and stopped error=%v, want ErrOwnerConflict", err)
	}

	// A run that was there before the change does not stand in the way.
	id = ticket("earlier run")
	start(id)
	if back, err := undo(id, assign(id, "bob")); err != nil || back.Thread.Owner != "alice" || len(back.Jobs) != 1 {
		t.Errorf("undo beside an earlier run=(%+v,%v), want alice", back.Thread, err)
	}

	for name, bad := range map[string]struct {
		earlier  OwnerChoice
		revision int64
	}{"no revision": {OwnerChoice{}, 0}, "a person nobody chose": {OwnerChoice{Owner: "bob"}, 1}} {
		if _, err := store.RestoreThreadOwnerAs(id, "alice", false, bad.earlier, bad.revision); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: error=%v, want ErrInvalidInput", name, err)
		}
	}
}

func TestThreadOwnerMemory(t *testing.T) {
	config := testConfig()
	config.MaxRecords, config.QueueCapacity = 32, 32
	manager, err := NewManager(config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runThreadOwnerStore(t, manager)
	runThreadOwnerUndoStore(t, manager)
}

func TestThreadOwnerSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "thread-owner.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runThreadOwnerStore(t, store)
	runThreadOwnerUndoStore(t, store)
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
	runThreadOwnerUndoStore(t, store)
}
