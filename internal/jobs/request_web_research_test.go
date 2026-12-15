package restjobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func checkWebResearchRequest(t *testing.T, store sourcesStore, admit func(string, string, Request) (ThreadSnapshot, bool, error)) string {
	t.Helper()
	request := Request{Repository: "widget", Task: "Find examples", WebResearch: true}
	thread, _, err := admit("research", "alice", request)
	if err != nil {
		t.Fatal(err)
	}
	id := thread.Jobs[0].ID
	job, err := store.Get(id)
	if err != nil || !job.Request.WebResearch {
		t.Fatalf("stored research = %t, %v", job.Request.WebResearch, err)
	}
	request.WebResearch = false
	if _, _, err := admit("research", "alice", request); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed request: %v", err)
	}
	return id
}

func TestMemoryWebResearchRequest(t *testing.T) {
	store := testManager(t, testConfig())
	checkWebResearchRequest(t, store, store.AdmitThreadAs)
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
	id := checkWebResearchRequest(t, store, store.AdmitThreadAs)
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
	repos := []string{"widget"}
	selections := []HarnessSelection{{}}
	ctx := context.Background()
	if _, err := store.ClaimRemoteAttemptWithFolders(ctx, "claim-before", "worker-one", "boot-one", repos, FolderEligibility{ResearchNotebooks: repos}, true, nil, selections); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("empty queue before capability loss: %v", err)
	}
	id := checkWebResearchRequest(t, store, store.AdmitSessionThreadAs)
	if _, err := store.ClaimRemoteAttemptWithFolders(ctx, "claim-other", "worker-three", "boot-three", repos, FolderEligibility{ResearchNotebooks: []string{"other"}}, true, nil, selections); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("claim for another notebook: %v", err)
	}
	if _, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-one", "worker-one", "boot-one", repos, true, nil, selections); !errors.Is(err, ErrNoQueuedJobs) {
		t.Fatalf("claim after losing research capability: %v", err)
	}
	claim, err := store.ClaimRemoteAttemptWithFolders(ctx, "claim-two", "worker-two", "boot-two", []string{"other"}, FolderEligibility{ResearchNotebooks: repos}, true, nil, selections)
	if err != nil || claim.Job.ID != id || !claim.Job.Request.WebResearch {
		t.Fatalf("research claim: id=%s, err=%v", claim.Job.ID, err)
	}
	replayed, err := store.ClaimRemoteAttemptWithHarness(ctx, "claim-two", "worker-two", "boot-two", []string{"other"}, true, nil, selections)
	if err != nil || replayed.Attempt != claim.Attempt || replayed.Job.ID != id || !replayed.Job.Request.WebResearch {
		t.Fatalf("research claim changed after readiness loss: job=%s, err=%v", replayed.Job.ID, err)
	}
}
