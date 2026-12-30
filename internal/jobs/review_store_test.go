package restjobs

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type reviewTestStore interface {
	Store
	ReviewStore
}

func TestMemoryReviewStore(t *testing.T) {
	store := testManager(t, testConfig())
	t.Cleanup(store.Close)
	id := checkReviews(t, store)
	store.mu.Lock()
	store.removeJobLocked(store.jobs[id])
	store.mu.Unlock()
	checkReview(t, store, id, 7, ReviewRecord{})
}

func TestSQLiteReviewStoreRestart(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "reviews.db")
	open := func() *SQLiteStore {
		store, err := OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	id := checkReviews(t, store)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.CloseStore()
	checkReview(t, store, id, 7, mergedReviewFixture())
	checkReviewDeletion(t, store, store.db, id)
}

func TestPostgresReviewStore(t *testing.T) {
	store := postgresTicketStoreWithConfig(t, testConfig())
	id := checkReviews(t, store)
	checkReviewDeletion(t, store, store.db, id)
}

func checkReviewDeletion(t *testing.T, store ReviewStore, db *sql.DB, id string) {
	t.Helper()
	for _, query := range []string{
		`DELETE FROM factory_job_events WHERE job_id=$1`,
		`DELETE FROM factory_job_idempotency WHERE job_id=$1`,
		`DELETE FROM factory_jobs WHERE id=$1`,
	} {
		if _, err := db.Exec(query, id); err != nil {
			t.Fatal(err)
		}
	}
	checkReview(t, store, id, 7, ReviewRecord{})
}

func mergedReviewFixture() ReviewRecord {
	at := time.Unix(1700000000, 123456789).UTC()
	return ReviewRecord{State: "merged", Head: "abc", By: "alice", Base: "main", At: &at}
}

func checkReview(t *testing.T, store ReviewStore, id string, number int, want ReviewRecord) {
	t.Helper()
	got, err := store.SavedReview(context.Background(), id, number)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("review %s/%d = %+v, %v; want %+v", id, number, got, err, want)
	}
	if got.At != nil {
		*got.At = time.Time{}
	}
}

func checkReviews(t *testing.T, store reviewTestStore) string {
	t.Helper()
	admit := func(key string) string {
		job, _, err := store.Admit(key, Request{Repository: "widget", Task: "work"})
		if err != nil {
			t.Fatal(err)
		}
		finishNextJob(t, store)
		return job.ID
	}
	id, other := admit("first"), admit("second")
	before, err := store.History(id)
	if err != nil {
		t.Fatal(err)
	}
	checkReview(t, store, id, 7, ReviewRecord{})
	open := ReviewRecord{State: "open", Head: "old"}
	merged := mergedReviewFixture()
	unknown := merged
	unknown.Head = ""
	for _, record := range []ReviewRecord{open, unknown, open, {State: "merged", Head: "abc"}, {State: "merged", Head: "other"}, open} {
		if err := store.SaveReview(context.Background(), id, 7, record); err != nil {
			t.Fatal(err)
		}
	}
	*merged.At = time.Time{}
	checkReview(t, store, id, 7, mergedReviewFixture())
	checkReview(t, store, id, 7, mergedReviewFixture())
	checkReview(t, store, id, 8, ReviewRecord{})
	checkReview(t, store, other, 7, ReviewRecord{})
	if err := store.SaveReview(context.Background(), id, 8, open); err != nil {
		t.Fatal(err)
	}
	checkReview(t, store, id, 8, open)
	checkReview(t, store, id, 7, mergedReviewFixture())
	if after, err := store.History(id); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("history changed: %+v, %v", after, err)
	}
	return id
}
