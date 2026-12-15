package restjobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func checkWebResearchRequest(t *testing.T, store sourcesStore) string {
	t.Helper()
	request := Request{Repository: "widget", Task: "Find examples", WebResearch: true}
	thread, _, err := store.AdmitThreadAs("research", "alice", request)
	if err != nil {
		t.Fatal(err)
	}
	id := thread.Jobs[0].ID
	job, err := store.Get(id)
	if err != nil || !job.Request.WebResearch {
		t.Fatalf("stored research = %t, %v", job.Request.WebResearch, err)
	}
	request.WebResearch = false
	if _, _, err := store.AdmitThreadAs("research", "alice", request); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed request: %v", err)
	}
	return id
}

func TestMemoryWebResearchRequest(t *testing.T) {
	checkWebResearchRequest(t, testManager(t, testConfig()))
}

func TestSQLiteWebResearchRequest(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "research.db")
	open := func() *SQLiteStore {
		store, err := OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	id := checkWebResearchRequest(t, store)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.CloseStore()
	job, err := store.Get(id)
	if err != nil || !job.Request.WebResearch {
		t.Fatalf("after restart: research = %t, %v", job.Request.WebResearch, err)
	}
}

func TestPostgresWebResearchRequestAndClaim(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL for PostgreSQL coverage")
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
	id := checkWebResearchRequest(t, store)
	repos := []string{"widget"}
	selections := []HarnessSelection{{}}
	ctx := context.Background()
	if _, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-one", "worker-one", "boot-one", repos, false, nil, selections); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("incapable claim: %v", err)
	}
	claim, err := store.ClaimRemoteAttemptWithWebResearch(ctx, "claim-two", "worker-two", "boot-two", repos, false, nil, selections)
	if err != nil || claim.Job.ID != id || !claim.Job.Request.WebResearch {
		t.Fatalf("research claim: id=%s, err=%v", claim.Job.ID, err)
	}
}
