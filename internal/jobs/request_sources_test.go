package restjobs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sourcesStore is the part of every store the sources contract needs.
type sourcesStore interface {
	AdmitThreadAs(key, principalID string, request Request) (ThreadSnapshot, bool, error)
	Get(id string) (Snapshot, error)
}

// checkSourcesContract admits a hand-off with sources, reads it back, replays it, and refuses
// the same key with other sources and every name the source rule refuses.
func checkSourcesContract(t *testing.T, store sourcesStore, reopen func() sourcesStore) {
	t.Helper()
	sources := []string{"paper.pdf", "Prices 2026.csv"}
	created, _, err := store.AdmitThreadAs("sources", "alice", Request{Repository: "widget", Task: "Summarise", Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	jobID := created.Jobs[0].ID
	if reopen != nil {
		store = reopen()
	}
	stored, err := store.Get(jobID)
	if err != nil || !slices.Equal(stored.Request.Sources, sources) {
		t.Fatalf("stored sources = %v, %v; want %v", stored.Request.Sources, err, sources)
	}
	if replay, replayed, err := store.AdmitThreadAs("sources", "alice", Request{Repository: "widget", Task: "Summarise", Sources: sources}); err != nil || !replayed || replay.Jobs[0].ID != jobID {
		t.Fatalf("replay = %s replayed=%v err=%v, want the same job", replay.Jobs[0].ID, replayed, err)
	}
	if _, _, err := store.AdmitThreadAs("sources", "alice", Request{Repository: "widget", Task: "Summarise", Sources: []string{"paper.pdf"}}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key with other sources: err = %v, want ErrIdempotencyConflict", err)
	}
	if _, _, err := store.AdmitThreadAs("no-sources", "alice", Request{Repository: "widget", Task: "Summarise"}); err != nil {
		t.Fatalf("a hand-off without sources: %v", err)
	}
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = "f" + strings.Repeat("x", i) + ".txt"
	}
	for name, bad := range map[string][]string{
		"empty": {}, "traversal": {"../paper.pdf"}, "folder": {"a/b.pdf"}, "type": {"run.sh"}, "secret": {"id_rsa.txt"},
		"duplicate": {"a.pdf", "a.pdf"}, "too many": tooMany,
	} {
		if _, _, err := store.AdmitThreadAs("bad-"+name, "alice", Request{Repository: "widget", Task: "x", Sources: bad}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s sources %v: err = %v, want ErrInvalidInput", name, bad, err)
		}
	}
}

func TestMemoryStoreKeepsAndChecksSources(t *testing.T) {
	checkSourcesContract(t, testManager(t, testConfig()), nil)
}

func TestSQLiteStoreKeepsSourcesAcrossARestart(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "sources.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	checkSourcesContract(t, store, func() sourcesStore {
		if err := store.CloseStore(); err != nil {
			t.Fatal(err)
		}
		store, err = OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return store
	})
	_ = store.CloseStore()
}

func TestPostgresStoreKeepsSources(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL sources coverage")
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
	checkSourcesContract(t, store, nil)
}
