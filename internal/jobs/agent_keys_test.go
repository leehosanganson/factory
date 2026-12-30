package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func agentKeySQLite(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "agent-keys.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store
}

func testAgentKey(id, person string, at time.Time) AgentKey {
	return AgentKey{ID: id, Name: "Claude", KeyHash: "hash-" + id, Kind: "password", PrincipalID: person, Username: person + "-name", Credential: "password-of-" + person, Access: AgentKeyWrite, CreatedAt: at}
}

func checkAgentKeys(t *testing.T, store AgentKeyStore) {
	t.Helper()
	ctx := context.Background()
	now := time.UnixMilli(1_790_000_000_000).UTC()
	first, second := testAgentKey("one", "alice", now), testAgentKey("two", "alice", now.Add(time.Second))
	second.Access, second.Project = AgentKeyRead, "spring"
	for _, key := range []AgentKey{second, first, testAgentKey("three", "bob", now)} {
		if err := store.CreateAgentKey(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.CreateAgentKey(ctx, testAgentKey("one", "bob", now)); err == nil {
		t.Fatal("the same key was stored twice")
	}
	keys, err := store.AgentKeys(ctx, "alice")
	if err != nil || len(keys) != 2 || keys[0] != first || keys[1] != second {
		t.Fatalf("alice's keys=(%+v,%v), want her two, oldest first", keys, err)
	}
	if none, err := store.AgentKeys(ctx, "carol"); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("carol's keys=(%+v,%v), want an empty list", none, err)
	}
	if got, err := store.AgentKey(ctx, "hash-one"); err != nil || got != first {
		t.Fatalf("key=(%+v,%v), want %+v", got, err, first)
	}
	if _, err := store.AgentKey(ctx, "hash-none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key error=%v, want ErrNotFound", err)
	}

	used := now.Add(time.Hour)
	for _, at := range []time.Time{used, now.Add(time.Minute)} {
		if err := store.UseAgentKey(ctx, "one", at); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := store.AgentKey(ctx, "hash-one"); !got.LastUsedAt.Equal(used) {
		t.Fatalf("last used=%v, want the later use %v", got.LastUsedAt, used)
	}

	if err := store.RemoveAgentKey(ctx, "bob", "one"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing another person's key error=%v, want ErrNotFound", err)
	}
	if err := store.RemoveAgentKey(ctx, "alice", "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AgentKey(ctx, "hash-one"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed key error=%v, want ErrNotFound", err)
	}
	if err := store.RemoveAgentKeys(ctx, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("removing the keys of nobody error=%v, want ErrInvalidInput", err)
	}
	if err := store.RemoveAgentKeys(ctx, "alice-name"); err != nil {
		t.Fatal(err)
	}
	if left, _ := store.AgentKeys(ctx, "alice"); len(left) != 0 {
		t.Fatalf("alice still has %+v", left)
	}
	if left, _ := store.AgentKeys(ctx, "bob"); len(left) != 1 {
		t.Fatalf("bob has %+v, want his own key kept", left)
	}

	for name, change := range map[string]func(*AgentKey){
		"no hash": func(k *AgentKey) { k.KeyHash = "" }, "no person": func(k *AgentKey) { k.PrincipalID = "" },
		"no access": func(k *AgentKey) { k.Access = "" }, "unknown access": func(k *AgentKey) { k.Access = "admin" },
		"no kind": func(k *AgentKey) { k.Kind = "" }, "bad name": func(k *AgentKey) { k.Name = "Claude <admin>" },
	} {
		key := testAgentKey("bad", "carol", now)
		change(&key)
		if err := store.CreateAgentKey(ctx, key); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: error=%v, want ErrInvalidInput", name, err)
		}
	}
}

// Keys made at the same moment must not pass the limit together.
func checkAgentKeyLimit(t *testing.T, store AgentKeyStore) {
	t.Helper()
	now := time.UnixMilli(1_790_000_000_000).UTC()
	results := make(chan error, MaxAgentKeysPerPrincipal+4)
	var group sync.WaitGroup
	for i := range cap(results) {
		group.Go(func() {
			results <- store.CreateAgentKey(context.Background(), testAgentKey(fmt.Sprintf("dave-%d", i), "dave", now))
		})
	}
	group.Wait()
	close(results)
	made := 0
	for err := range results {
		if err == nil {
			made++
		} else if !errors.Is(err, ErrAgentKeysFull) {
			t.Fatalf("error=%v, want ErrAgentKeysFull", err)
		}
	}
	keys, err := store.AgentKeys(context.Background(), "dave")
	if err != nil || made != MaxAgentKeysPerPrincipal || len(keys) != MaxAgentKeysPerPrincipal {
		t.Fatalf("made=%d stored=%d err=%v, want %d", made, len(keys), err, MaxAgentKeysPerPrincipal)
	}
	if err := store.CreateAgentKey(context.Background(), testAgentKey("erin-1", "erin", now)); err != nil {
		t.Fatalf("one person's limit stopped another: %v", err)
	}
}

// An agent that was connected before the limits came keeps what it could do.
func checkOldAgentKey(t *testing.T, store AgentKeyStore, db *sql.DB, ledger string, version int, migrate func(context.Context) error) {
	t.Helper()
	ctx := context.Background()
	// Put the pre-Backlog trigger back before dropping the column it now watches.
	files, name := migrationFiles, "migrations/0065_thread_started_at.sql"
	if ledger == "factory_rest_schema_migrations" {
		files, name = postgresMigrationFiles, "postgres_migrations/0073_thread_started_at.sql"
	}
	prior, err := files.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	_, trigger, ok := strings.Cut(string(prior), "DROP TRIGGER ")
	if !ok {
		t.Fatal("missing board trigger")
	}
	rewindBlockers(t, db, ledger == "factory_rest_schema_migrations")
	for _, statement := range append(rewindLastUpdated(strings.Contains(ledger, "rest")),
		"DROP TRIGGER "+trigger,
		`ALTER TABLE factory_threads DROP COLUMN backlog`,
		`ALTER TABLE factory_agent_keys DROP COLUMN access_mode`, `ALTER TABLE factory_agent_keys DROP COLUMN project_id`,
		fmt.Sprintf(`DELETE FROM %s WHERE version>=%d`, ledger, version),
		`INSERT INTO factory_agent_keys(id,name,key_hash,kind,principal_id,username,credential,created_at_ms,last_used_at_ms) VALUES('old','Claude','hash-old','password','olga','olga','',1790000000000,0)`,
	) {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if key, err := store.AgentKey(ctx, "hash-old"); err != nil || key.Access != AgentKeyWrite || key.Project != "" {
		t.Fatalf("old key=(%+v,%v), want read and write in all projects", key, err)
	}
}

func TestAgentKeysSQLite(t *testing.T) {
	store := agentKeySQLite(t)
	checkAgentKeys(t, store)
	checkAgentKeyLimit(t, store)
	checkOldAgentKey(t, store, store.db, "factory_schema_migrations", 66, store.migrate)
}

func TestPostgresAgentKeys(t *testing.T) {
	store := postgresTicketStore(t)
	checkAgentKeys(t, store)
	checkAgentKeyLimit(t, store)
	checkOldAgentKey(t, store, store.db, "factory_rest_schema_migrations", 75, store.migrate) // The number counts the files.
}

// A ticket and a comment keep the name of the agent that wrote them, and nobody can claim one replay for another.
func checkVia(t *testing.T, store interface {
	ThreadStore
	EntryStore
}) {
	t.Helper()
	ctx := context.Background()
	ticket := Ticket{Repository: "widget", Task: "Order flour", Via: "Claude"}
	made, _, err := store.CreateTicketAs("via-ticket", "alice", ticket)
	if err != nil || made.Thread.Via != "Claude" {
		t.Fatalf("ticket=(%+v,%v), want it filed by Claude", made.Thread, err)
	}
	if got, err := store.GetThreadForPrincipal(made.Thread.ID, "alice"); err != nil || got.Thread.Via != "Claude" {
		t.Fatalf("read ticket=(%+v,%v), want it filed by Claude", got.Thread, err)
	}
	if again, replayed, err := store.CreateTicketAs("via-ticket", "alice", ticket); err != nil || !replayed || again.Thread.Via != "Claude" {
		t.Fatalf("replay=(%+v,%v,%v)", again.Thread, replayed, err)
	}
	if _, _, err := store.CreateTicketAs("via-ticket", "alice", Ticket{Repository: "widget", Task: "Order flour"}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("the person replaying the agent's key error=%v, want ErrIdempotencyConflict", err)
	}
	if _, _, err := store.CreateTicketAs("via-bad", "alice", Ticket{Repository: "widget", Task: "x", Via: "a\nb"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad name error=%v, want ErrInvalidInput", err)
	}
	comment := Comment{ThreadID: made.Thread.ID, Author: "alice", Key: "via-comment", Body: "Two bags", Via: "Claude"}
	if entry, err := store.AddComment(ctx, comment); err != nil || entry.Via != "Claude" || entry.AuthorKind != "person" {
		t.Fatalf("comment=(%+v,%v), want Alice's comment written by Claude", entry, err)
	}
	if entry, err := store.AddComment(ctx, comment); err != nil || entry.Via != "Claude" {
		t.Fatalf("replayed comment=(%+v,%v)", entry, err)
	}
	comment.Via = ""
	if _, err := store.AddComment(ctx, comment); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("the person replaying the agent's comment error=%v, want ErrIdempotencyConflict", err)
	}
	comment.Key, comment.Via = "via-comment-2", strings.Repeat("x", 41)
	if _, err := store.AddComment(ctx, comment); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long name error=%v, want ErrInvalidInput", err)
	}
	comment.Via = ""
	if _, err := store.AddComment(ctx, comment); err != nil {
		t.Fatal(err)
	}
	entries, err := store.ThreadComments(ctx, made.Thread.ID)
	if err != nil || len(entries) != 2 || entries[0].Via != "Claude" || entries[1].Via != "" {
		t.Fatalf("comments=(%+v,%v), want only the first by Claude", entries, err)
	}
}

func TestViaMemory(t *testing.T)   { checkVia(t, testManager(t, testConfig())) }
func TestViaSQLite(t *testing.T)   { checkVia(t, agentKeySQLite(t)) }
func TestPostgresVia(t *testing.T) { checkVia(t, postgresTicketStore(t)) }

func TestValidAgentKeyName(t *testing.T) {
	for _, name := range []string{"Claude", "Claude on the Mac mini", "Zoë's helper", "Robot ⚙\ufe0f", strings.Repeat("é", 40)} {
		if !ValidAgentKeyName(name) {
			t.Errorf("%q is refused", name)
		}
	}
	for _, name := range []string{"", " Claude", "Claude ", "a\tb", "a\u202eb", "a@b", "<b>", "Bob Lee, for Alice", "\u3164", "\u2800", "a\u115fb", "\ufe0f", "\xff", strings.Repeat("é", 41)} {
		if ValidAgentKeyName(name) {
			t.Errorf("%q is accepted", name)
		}
	}
}
