package restjobs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// assertRunNowStore checks the store contract shared by the SQLite and PostgreSQL run-now paths.
func assertRunNowStore(t *testing.T, store ScheduleStore, scheduleCreate func(owner, key string) Schedule) {
	t.Helper()
	schedule := scheduleCreate("alice", "run-now-store-owner")

	run, err := store.RunScheduleNow(schedule.ID, "alice", false)
	if err != nil || run.JobID == "" || run.Status != StatusQueued {
		t.Fatalf("owner run=(%+v,%v), want one queued Job", run, err)
	}
	page, err := store.ListScheduleRuns(schedule.ID, "alice", false, 0, 10)
	if err != nil || len(page.Runs) != 1 || page.Runs[0].JobID != run.JobID {
		t.Fatalf("runs=(%+v,%v), want exactly the run-now Job", page, err)
	}
	if !page.Runs[0].OccurrenceAt.Equal(run.OccurrenceAt) {
		t.Fatalf("listed occurrence=%s, response occurrence=%s; want equal", page.Runs[0].OccurrenceAt, run.OccurrenceAt)
	}

	if _, err := store.RunScheduleNow(schedule.ID, "bob", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign owner error=%v, want ErrNotFound", err)
	}
	if _, err := store.RunScheduleNow("missing-schedule", "alice", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown schedule error=%v, want ErrNotFound", err)
	}

	paused, err := store.MutateScheduleAs(schedule.ID, "alice", false, schedule.Revision, SchedulePause, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunScheduleNow(schedule.ID, "alice", false); err != nil {
		t.Fatalf("paused schedule run error=%v, want admitted", err)
	}

	_, err = store.MutateScheduleAs(schedule.ID, "alice", false, paused.Revision, ScheduleRemove, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunScheduleNow(schedule.ID, "alice", false); !errors.Is(err, ErrScheduleTransition) {
		t.Fatalf("removed schedule error=%v, want ErrScheduleTransition", err)
	}
	page, err = store.ListScheduleRuns(schedule.ID, "alice", false, 0, 10)
	if err != nil || len(page.Runs) != 2 {
		t.Fatalf("runs after refused removed run=(%d,%v), want the two earlier admitted runs only", len(page.Runs), err)
	}
}

func TestSQLiteScheduleRunNowStoreContract(t *testing.T) {
	store, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "run-now-store.db"), Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	assertRunNowStore(t, store, func(owner, key string) Schedule {
		schedule, _, err := store.CreateSchedule(owner, key, ScheduleInput{Cron: "0 9 * * *", Repository: "widget", Task: "scheduled work"})
		if err != nil {
			t.Fatal(err)
		}
		return schedule
	})
}

func TestSQLiteScheduleRunNowOperatorMayRunAnySchedule(t *testing.T) {
	store, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "run-now-operator.db"), Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	schedule, _, err := store.CreateSchedule("alice", "run-now-operator", ScheduleInput{Cron: "0 9 * * *", Repository: "widget", Task: "scheduled work"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunScheduleNow(schedule.ID, "admin", true); err != nil {
		t.Fatalf("operator run error=%v, want admitted", err)
	}
}

func TestSQLiteScheduleRunNowRefusesWhenQueueOrRegistryFull(t *testing.T) {
	queueFull, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "run-now-queue.db"), Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer queueFull.CloseStore()
	registryFull, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "run-now-registry.db"), Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer registryFull.CloseStore()
	for _, tc := range []struct {
		name  string
		store *SQLiteStore
		want  error
	}{{"queue", queueFull, ErrQueueFull}, {"registry", registryFull, ErrRegistryFull}} {
		t.Run(tc.name, func(t *testing.T) {
			schedule, _, err := tc.store.CreateSchedule("alice", "run-now-"+tc.name, ScheduleInput{Cron: "0 9 * * *", Repository: "widget", Task: "scheduled work"})
			if err != nil {
				t.Fatal(err)
			}
			for index := range 2 {
				if _, _, err := tc.store.Admit("filler-"+tc.name+"-"+string(rune('a'+index)), Request{Repository: "widget", Task: "filler"}); err != nil && !errors.Is(err, tc.want) {
					t.Fatalf("filler admission %d: %v", index, err)
				}
			}
			if _, err := tc.store.RunScheduleNow(schedule.ID, "alice", false); !errors.Is(err, tc.want) {
				t.Fatalf("run error=%v, want %v", err, tc.want)
			}
			page, err := tc.store.ListScheduleRuns(schedule.ID, "alice", false, 0, 10)
			if err != nil || len(page.Runs) != 0 {
				t.Fatalf("runs=(%+v,%v), want no admitted run", page, err)
			}
		})
	}
}

func TestPostgresScheduleRunNowStoreContract(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL schedule run-now test")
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
	defer store.CloseStore()
	assertRunNowStore(t, store, func(owner, key string) Schedule {
		schedule, _, err := store.CreateSchedule(owner, key, ScheduleInput{Cron: "0 9 * * *", Repository: "widget", Task: "scheduled work"})
		if err != nil {
			t.Fatal(err)
		}
		return schedule
	})
}
