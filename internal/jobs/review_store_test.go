package restjobs

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

type reviewTestStore interface {
	Store
	ReviewStore
}

func TestPostgresPendingReviewSelection(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		jobs := threads.(Store)
		reviews := threads.(ReviewStore)
		created, _, err := threads.AdmitThreadAs("review", "alice", Request{Repository: "widget", Task: "work"})
		if err != nil {
			t.Fatal(err)
		}
		check := func(count int) {
			t.Helper()
			page, err := reviews.ListPendingReviews(t.Context(), 0, 0)
			if err != nil || len(page.Threads) != count {
				t.Fatalf("pending: %d, %v; want %d", len(page.Threads), err, count)
			}
		}
		check(0)
		claim, err := jobs.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := jobs.RecordProviderOutcomeForAttempt(claim.Attempt, testDelivery(claim.Attempt.JobID)); err != nil {
			t.Fatal(err)
		}
		if err := jobs.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		check(1)
		if _, err := threads.CompleteThreadAs(created.Thread.ID, "alice", false); err != nil {
			t.Fatal(err)
		}
		check(0)
	})
}

func TestPostgresReviewClaimAcrossControllers(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		store := threads.(ReviewStore)
		now := time.Now()
		var wins atomic.Int32
		claim := func() error {
			ok, err := store.ClaimReview(t.Context(), "github", "request", now, now.Add(5*time.Minute))
			if ok {
				wins.Add(1)
			}
			return err
		}
		if a, b := raceBlockers(claim, claim); a != nil || b != nil || wins.Load() != 1 {
			t.Fatalf("claims: %d, %v %v", wins.Load(), a, b)
		}
		if _, err := store.ClaimReview(t.Context(), "github", "", now, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(6 * time.Minute)
		if ok, err := store.ClaimReview(t.Context(), "github", "another", now, now.Add(time.Minute)); err != nil || ok {
			t.Fatalf("provider pause: %v, %v", ok, err)
		}
		now = now.Add(time.Hour)
		if err := claim(); err != nil || wins.Load() != 2 {
			t.Fatalf("expired claim: %d, %v", wins.Load(), err)
		}
	})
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

func checkReviewUpgrade(t *testing.T, store reviewTestStore, db *sql.DB, ledger string, migrate func(context.Context) error) {
	t.Helper()
	job, _, err := store.Admit("previous", Request{Repository: "widget", Task: "work"})
	if err != nil {
		t.Fatal(err)
	}
	finishNextJob(t, store)
	before, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range append(rewindReviews(ledger == "factory_rest_schema_migrations"), `DELETE FROM `+ledger+` WHERE version>=(SELECT version FROM `+ledger+` WHERE name LIKE '%job_reviews.sql')`) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, err := store.History(job.ID)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("job history changed on upgrade: %v", err)
	}
	if err := store.SaveReview(t.Context(), job.ID, 7, mergedReviewFixture()); err != nil {
		t.Fatal(err)
	}
	checkReview(t, store, job.ID, 7, mergedReviewFixture())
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
	checkReviewUpgrade(t, store, store.db, "factory_schema_migrations", store.migrate)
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
	checkReviewUpgrade(t, store, store.db, "factory_rest_schema_migrations", store.migrate)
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
	partial := mergedReviewFixture()
	partial.At = nil
	later := mergedReviewFixture()
	later.Head, later.By, later.Base = "other", "bob", "release"
	for _, record := range []ReviewRecord{partial, later, open, partial} {
		if err := store.SaveReview(t.Context(), id, 8, record); err != nil {
			t.Fatal(err)
		}
	}
	checkReview(t, store, id, 8, mergedReviewFixture())
	checkReview(t, store, id, 7, mergedReviewFixture())
	if after, err := store.History(id); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("history changed: %+v, %v", after, err)
	}
	return id
}

func TestPostgresLatestCodeMerges(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, threads blockerTestStore) {
		store := threads.(reviewTestStore)
		job, _, err := store.Admit("code", Request{Repository: "widget", Task: "work"})
		if err != nil {
			t.Fatal(err)
		}
		latest := time.Now().UTC()
		older, later := latest.Add(-time.Hour), latest.Add(time.Hour)
		for number, record := range []ReviewRecord{{State: "merged", At: &latest, By: "Lin"}, {State: "merged", At: &older, By: "Jo"}, {State: "open", At: &later}, {State: "merged"}} {
			if err := store.SaveReview(t.Context(), job.ID, number+1, record); err != nil {
				t.Fatal(err)
			}
		}
		got, err := store.LatestCodeMerges(t.Context())
		if err != nil || len(got) != 1 || !got["widget"].At.Equal(latest) || got["widget"].By != "Lin" {
			t.Fatalf("latest merges = %v, want widget at %v: %v", got, latest, err)
		}
	})
}
