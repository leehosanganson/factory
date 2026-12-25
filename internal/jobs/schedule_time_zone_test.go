package restjobs

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func scheduleTestZone(t *testing.T, name string) *time.Location {
	t.Helper()
	zone, err := loadCalendarZone(name)
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

// Clocks go forward in London on 2026-03-29 at 01:00 and back on 2026-10-25 at 02:00. In New York they go forward on
// 2026-03-08 at 02:00 and back on 2026-11-01 at 02:00.
func TestScheduleRunsAtLocalTimeAcrossClockChanges(t *testing.T) {
	for _, tc := range []struct {
		name, cron, zone, after string
		want                    []string
	}{
		{"nine stays nine in spring", "0 9 * * *", "Europe/London", "2026-03-27T10:00:00Z", []string{"2026-03-28T09:00:00Z", "2026-03-29T08:00:00Z", "2026-03-30T08:00:00Z"}},
		{"nine stays nine in autumn", "0 9 * * *", "Europe/London", "2026-10-23T10:00:00Z", []string{"2026-10-24T08:00:00Z", "2026-10-25T09:00:00Z", "2026-10-26T09:00:00Z"}},
		{"the weekday is the local one", "0 7 * * 1", "Asia/Tokyo", "2026-12-20T00:00:00Z", []string{"2026-12-20T22:00:00Z", "2026-12-27T22:00:00Z"}},
		{"the day of the month is the local one", "0 21 31 * *", "America/New_York", "2026-12-25T00:00:00Z", []string{"2027-01-01T02:00:00Z", "2027-02-01T02:00:00Z"}},
		{"a missing time runs at the next one that exists", "30 1 * * *", "Europe/London", "2026-03-28T02:00:00Z", []string{"2026-03-29T01:00:00Z", "2026-03-30T00:30:00Z"}},
		{"a missing time west of Greenwich", "30 2 * * *", "America/New_York", "2026-03-07T08:00:00Z", []string{"2026-03-08T07:00:00Z", "2026-03-09T06:30:00Z"}},
		{"several missing times run once", "*/20 1 * * *", "Europe/London", "2026-03-28T02:00:00Z", []string{"2026-03-29T01:00:00Z", "2026-03-30T00:00:00Z"}},
		{"a time that comes twice runs once", "30 1 * * *", "Europe/London", "2026-10-24T02:00:00Z", []string{"2026-10-25T00:30:00Z", "2026-10-26T01:30:00Z"}},
		{"a time that comes twice west of Greenwich", "30 1 * * *", "America/New_York", "2026-10-31T06:00:00Z", []string{"2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"}},
		{"not again when read between the two", "30 1 * * *", "Europe/London", "2026-10-25T01:00:00Z", []string{"2026-10-26T01:30:00Z"}},
		{"a day that does not exist", "0 9 30 12 *", "Pacific/Apia", "2011-12-01T00:00:00Z", []string{"2011-12-30T10:00:00Z", "2012-12-29T19:00:00Z"}},
		{"UTC has no clock changes", "0 9 * * *", "UTC", "2026-03-28T10:00:00Z", []string{"2026-03-29T09:00:00Z", "2026-03-30T09:00:00Z"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			schedule := Schedule{Cron: tc.cron, TimeZone: tc.zone}
			var got []string
			at := after
			for range tc.want {
				if at, err = schedule.NextAfter(at); err != nil {
					t.Fatal(err)
				}
				if at.Location() != time.UTC {
					t.Fatalf("next run in %s, want UTC", at.Location())
				}
				got = append(got, at.Format(time.RFC3339))
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("runs = %q\n want %q", got, tc.want)
			}
			// What was missed while the server was off is what would have run.
			first, last, count, err := schedule.occurrences(after, at)
			if err != nil || count != int64(len(tc.want)) || first.Format(time.RFC3339) != tc.want[0] || !last.Equal(at) {
				t.Fatalf("missed runs = %s to %s, %d, %v; want %q", first, last, count, err, tc.want)
			}
		})
	}
}

// Counting takes a short way over ordinary days, and must agree with going from run to run.
func TestCountScheduleOccurrencesAgreesWithNextRuns(t *testing.T) {
	for _, zone := range []string{"UTC", "Europe/London", "America/New_York", "America/St_Johns", "Australia/Lord_Howe", "Pacific/Apia"} {
		for _, cron := range []string{"*/30 * * * *", "15 0,2,23 * * *", "0 9 1 * 1"} {
			for _, from := range []string{"2010-10-20T04:17:00Z", "2011-12-20T10:00:00Z", "2026-03-01T01:30:00Z", "2026-10-01T00:00:00Z"} {
				after, _ := time.Parse(time.RFC3339, from)
				through := after.Add(45*24*time.Hour + 7*time.Minute)
				schedule := Schedule{Cron: cron, TimeZone: zone}
				var runs []time.Time
				for at := after; ; {
					next, err := schedule.NextAfter(at)
					if err != nil || !next.After(at) {
						t.Fatalf("%s %q after %s = %s, %v", zone, cron, at, next, err)
					}
					if next.After(through) {
						break
					}
					runs, at = append(runs, next), next
				}
				first, last, count, err := schedule.occurrences(after, through)
				if err != nil || count != int64(len(runs)) || !first.Equal(runs[0]) || !last.Equal(runs[len(runs)-1]) {
					t.Errorf("%s %q from %s: counted %d from %s to %s, %v; want %d from %s to %s", zone, cron, from, count, first, last, err, len(runs), runs[0], runs[len(runs)-1])
				}
			}
		}
	}
}

type scheduleZoneStore interface {
	ScheduleStore
	ScheduleBatchDispatcher
	SetScheduleDirectory(ScheduleDirectory)
}

func checkScheduleTimeZone(t *testing.T, store scheduleZoneStore) {
	store.SetScheduleDirectory(bobDirectory(false))
	// Older callers send no zone. Naming UTC is the same request.
	input := ScheduleInput{Cron: "0 9 * * 1", Repository: "widget", Task: "Check inventory", Assignee: &ScheduleAssignee{Kind: "person", Owner: "bob"}}
	schedule, _, err := store.CreateSchedule("alice", "zone", input)
	if err != nil || schedule.TimeZone != "UTC" {
		t.Fatalf("without a zone: %+v %v", schedule, err)
	}
	input.TimeZone = "UTC"
	if again, replayed, err := store.CreateSchedule("alice", "zone", input); err != nil || !replayed || again.ID != schedule.ID {
		t.Fatalf("the same with UTC: %+v replayed=%v %v", again, replayed, err)
	}
	input.TimeZone = "Europe/London"
	if _, _, err := store.CreateSchedule("alice", "zone", input); !errors.Is(err, ErrScheduleIDConflict) {
		t.Fatalf("another zone under the same key: %v", err)
	}
	edit := func(zone string) (Schedule, error) {
		input.TimeZone = zone
		return store.MutateSchedule(schedule.ID, "alice", schedule.Revision, ScheduleEdit, &input)
	}
	for _, bad := range []string{"Mars/One", "Local", "../etc/passwd"} {
		if _, err := edit(bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("zone %q: %v", bad, err)
		}
	}
	for _, step := range []struct{ zone, want string }{{"Europe/London", "Europe/London"}, {"", "Europe/London"}, {"UTC", "UTC"}, {"Europe/London", "Europe/London"}} {
		if schedule, err = edit(step.zone); err != nil || schedule.TimeZone != step.want {
			t.Fatalf("edit with zone %q: %+v %v", step.zone, schedule, err)
		}
	}
	for source, list := range map[string]func() ([]Schedule, error){
		"list": func() ([]Schedule, error) { return store.ListSchedules("alice") }, "list all": store.ListAllSchedules,
		"list recent": func() ([]Schedule, error) { return store.ListRecentSchedules(5) },
	} {
		if schedules, err := list(); err != nil || len(schedules) != 1 || schedules[0].TimeZone != "Europe/London" {
			t.Fatalf("%s: %+v %v", source, schedules, err)
		}
	}
	// A year of Mondays has both clock changes. The server is off most weeks and catches up on every ninth Monday.
	london := scheduleTestZone(t, "Europe/London")
	clock := map[string]bool{}
	monday := schedule.NextOccurrence()
	for week, missed := 1, int64(0); week <= 54; week++ {
		if shown := monday.In(london).Format("Mon 15:04"); shown != "Mon 09:00" {
			t.Fatalf("week %d: next run %s, %s in London", week, monday, shown)
		}
		clock[monday.Format("15:04")] = true
		next, err := schedule.NextAfter(monday)
		if err != nil {
			t.Fatal(err)
		}
		if week%9 != 0 {
			monday, missed = next, missed+1
			continue
		}
		if err := store.DispatchDueScheduleOccurrences(t.Context(), monday, 1); err != nil {
			t.Fatal(err)
		}
		runs, err := store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, 0, 1)
		if err != nil || !runs.Runs[0].OccurrenceAt.Equal(monday) {
			t.Fatalf("history %+v %v, want a run at %s", runs, err, monday)
		}
		stored, err := store.GetSchedule(schedule.ID)
		if err != nil || !stored.NextOccurrence().Equal(next) || stored.NextOccurrence().Location() != time.UTC || stored.SkippedOccurrences() == nil || stored.SkippedOccurrences().Count != missed {
			t.Fatalf("week %d: stored %+v %v, want next %s and %d missed", week, stored, err, next, missed)
		}
		monday = next
	}
	if !clock["08:00"] || !clock["09:00"] {
		t.Fatalf("the year has runs only at %v UTC", clock)
	}
}

func TestSQLiteScheduleTimeZone(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "zone.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkScheduleTimeZone(t, store)
}

func TestPostgresScheduleTimeZone(t *testing.T) { checkScheduleTimeZone(t, postgresTicketStore(t)) }
