package restjobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteScheduleNextRunAt(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSQLiteStore(filepath.Join(dir, "next-run.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkScheduleNextRunAt(t, store)
}

func TestPostgresScheduleNextRunAt(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run the PostgreSQL schedule next run test")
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
	checkScheduleNextRunAt(t, store)
}

// checkScheduleNextRunAt follows one schedule through its changes. Every way to read it must agree on the next run,
// which only an active schedule has.
func checkScheduleNextRunAt(t *testing.T, store ScheduleStore) {
	t.Helper()
	check := func(step string, schedule Schedule, cron string) {
		t.Helper()
		var want *time.Time
		if cron != "" {
			next, err := NextScheduleOccurrence(cron, time.UTC, schedule.UpdatedAt)
			if err != nil {
				t.Fatal(err)
			}
			want = &next
		}
		one, err := store.GetSchedule(schedule.ID)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string][]Schedule{"change": {schedule}, "get": {one}}
		if seen["list"], err = store.ListSchedules("alice"); err != nil {
			t.Fatal(err)
		}
		if seen["list all"], err = store.ListAllSchedules(); err != nil {
			t.Fatal(err)
		}
		if seen["list recent"], err = store.ListRecentSchedules(5); err != nil {
			t.Fatal(err)
		}
		for source, schedules := range seen {
			if len(schedules) != 1 {
				t.Fatalf("%s: %s has %d schedules; want 1", step, source, len(schedules))
			}
			got := schedules[0].NextRunAt()
			if (got == nil) != (want == nil) || got != nil && !got.Equal(*want) {
				t.Errorf("%s: %s next run=%v; want %v", step, source, got, want)
			}
		}
	}
	change := func(schedule Schedule, mutation ScheduleMutation, input *ScheduleInput) Schedule {
		t.Helper()
		changed, err := store.MutateSchedule(schedule.ID, "alice", schedule.Revision, mutation, input)
		if err != nil {
			t.Fatal(err)
		}
		return changed
	}
	// Yearly times, so that no run falls due during the test.
	const first, second = "0 0 1 1 *", "30 6 1 7 *"
	schedule, _, err := store.CreateSchedule("alice", "next-run", ScheduleInput{Cron: first, Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	check("created", schedule, first)
	schedule = change(schedule, ScheduleEdit, &ScheduleInput{Cron: second, Repository: "widget", Task: "task"})
	check("edited", schedule, second)
	schedule = change(schedule, SchedulePause, nil)
	check("paused", schedule, "")
	schedule = change(schedule, ScheduleEdit, &ScheduleInput{Cron: first, Repository: "widget", Task: "task"})
	check("edited while paused", schedule, "")
	schedule = change(schedule, ScheduleResume, nil)
	check("resumed", schedule, first)
	schedule = change(schedule, ScheduleRemove, nil)
	check("removed", schedule, "")
}
