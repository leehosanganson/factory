package restjobs

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type eventTestStore interface {
	EventStore
	ThreadStore
}

func forEachEventStore(t *testing.T, run func(t *testing.T, store eventTestStore)) {
	t.Run("memory", func(t *testing.T) {
		store, err := NewManager(testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		run(t, store)
	})
	t.Run("sqlite", func(t *testing.T) {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "events.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		run(t, store)
	})
}

func TestEvents(t *testing.T)               { forEachEventStore(t, runEvents) }
func TestEventRepeats(t *testing.T)         { forEachEventStore(t, runEventRepeats) }
func TestOneDayOfAnEvent(t *testing.T)      { forEachEventStore(t, runOneDayOfAnEvent) }
func TestEventLimits(t *testing.T)          { forEachEventStore(t, runEventLimits) }
func TestDatedThreads(t *testing.T)         { forEachEventStore(t, runDatedThreads) }
func TestPostgresEvents(t *testing.T)       { runEvents(t, postgresTicketStore(t)) }
func TestPostgresEventRepeats(t *testing.T) { runEventRepeats(t, postgresTicketStore(t)) }
func TestPostgresOneEventDay(t *testing.T)  { runOneDayOfAnEvent(t, postgresTicketStore(t)) }
func TestPostgresEventLimits(t *testing.T)  { runEventLimits(t, postgresTicketStore(t)) }
func TestPostgresDatedThreads(t *testing.T) { runDatedThreads(t, postgresTicketStore(t)) }

func timedEvent(title, start, end, zone, repeat string) EventInput {
	return EventInput{Title: title, Start: start, End: end, TimeZone: zone, Repeat: repeat}
}

func dayEvent(title, start, end, repeat string) EventInput {
	return EventInput{Title: title, AllDay: true, Start: start, End: end, Repeat: repeat}
}

func createTestEvent(t *testing.T, store EventStore, actor string, input EventInput) CalendarEvent {
	t.Helper()
	event, replayed, err := store.CreateEvent(actor, "", input)
	if err != nil || replayed {
		t.Fatalf("create %+v: replayed=%t error=%v", input, replayed, err)
	}
	return event
}

// calendarLines are what the range shows, one line for each occurrence, with instants in UTC.
func calendarLines(t *testing.T, store EventStore, from, to, zone string, open OpenProjects) []string {
	t.Helper()
	window, err := NewCalendarRange(from, to, zone)
	if err != nil {
		t.Fatal(err)
	}
	found, truncated, err := store.ListCalendar(window, open)
	if err != nil || truncated {
		t.Fatalf("list: truncated=%t error=%v", truncated, err)
	}
	lines := []string{}
	for _, one := range found {
		line := one.Event.Title + " " + one.Day + " to " + one.EndDay
		if !one.StartAt.IsZero() {
			line = one.Event.Title + " " + one.StartAt.Format(time.RFC3339) + " to " + one.EndAt.Format(time.RFC3339)
		}
		lines = append(lines, line)
	}
	return lines
}

func wantLines(t *testing.T, name string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", name, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

var everyProject = OpenProjects{All: true}

func runEvents(t *testing.T, store eventTestStore) {
	input := timedEvent(" Team lunch ", "2026-12-25T12:00", "2026-12-25T13:00", "Europe/London", "")
	input.Repository, input.Place, input.Notes = "bakery", "Canteen", "Bring\ncake"
	made, replayed, err := store.CreateEvent("anna", "key-1", input)
	if err != nil || replayed || made.Title != "Team lunch" || made.Revision != 1 || made.CreatedBy != "anna" || made.Notes != input.Notes || !strings.HasPrefix(made.ID, "event_") {
		t.Fatalf("create=(%+v,%t,%v)", made, replayed, err)
	}
	if read, err := store.GetEvent(made.ID); err != nil || !reflect.DeepEqual(read, made) {
		t.Fatalf("read=(%+v,%v), want %+v", read, err, made)
	}
	again, replayed, err := store.CreateEvent("anna", "key-1", input)
	if err != nil || !replayed || !reflect.DeepEqual(again, made) {
		t.Fatalf("same request again=(%+v,%t,%v), want the first event", again, replayed, err)
	}
	other := input
	other.Title = "Dinner"
	if _, _, err := store.CreateEvent("anna", "key-1", other); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("another request with the key: %v", err)
	}
	if bobs, replayed, err := store.CreateEvent("bob", "key-1", other); err != nil || replayed || bobs.CreatedBy != "bob" {
		t.Fatalf("the key of somebody else=(%+v,%t,%v)", bobs, replayed, err)
	} else if err := store.DeleteEvent(bobs.ID, "bob", false, 1); err != nil {
		t.Fatal(err)
	}

	if _, err := store.UpdateEvent(made.ID, "bob", false, 1, other); !errors.Is(err, ErrEventForbidden) {
		t.Errorf("somebody else changes it: %v", err)
	}
	if err := store.DeleteEvent(made.ID, "bob", false, 1); !errors.Is(err, ErrEventForbidden) {
		t.Errorf("somebody else deletes it: %v", err)
	}
	saved, err := store.UpdateEvent(made.ID, "anna", false, 1, other)
	if err != nil || saved.Title != "Dinner" || saved.Revision != 2 || saved.CreatedBy != "anna" {
		t.Fatalf("creator changes it=(%+v,%v)", saved, err)
	}
	if _, err := store.UpdateEvent(made.ID, "anna", false, 1, input); !errors.Is(err, ErrEventConflict) {
		t.Errorf("old revision: %v", err)
	}
	if err := store.DeleteEvent(made.ID, "anna", false, 1); !errors.Is(err, ErrEventConflict) {
		t.Errorf("delete with an old revision: %v", err)
	}
	other.Repository = ""
	if saved, err = store.UpdateEvent(made.ID, "root", true, 2, other); err != nil || saved.Repository != "" || saved.CreatedBy != "anna" {
		t.Fatalf("admin changes it=(%+v,%v)", saved, err)
	}
	if read, err := store.GetEvent(made.ID); err != nil || read.Title != "Dinner" || read.Revision != 3 {
		t.Fatalf("read after changes=(%+v,%v)", read, err)
	}
	if err := store.DeleteEvent(made.ID, "root", true, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetEvent(made.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted event: %v", err)
	}
	if _, err := store.UpdateEvent(made.ID, "anna", false, 3, other); !errors.Is(err, ErrNotFound) {
		t.Errorf("change of a deleted event: %v", err)
	}
	if err := store.DeleteEvent(made.ID, "anna", false, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if _, _, err := store.CreateEvent(legacySharedPrincipalID, "", other); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("the shared token makes an event: %v", err)
	}

	for alias, title := range map[string]string{"": "Everyone", "bakery": "Bakery", "secret": "Secret"} {
		one := dayEvent(title, "2026-12-01", "2026-12-01", "")
		one.Repository = alias
		createTestEvent(t, store, "anna", one)
	}
	open := OpenProjects{Aliases: []string{"", "bakery"}}
	got := calendarLines(t, store, "2026-12-01", "2026-12-02", "UTC", open)
	slices.Sort(got)
	wantLines(t, "events of open projects", got, "Bakery 2026-12-01 to 2026-12-01", "Everyone 2026-12-01 to 2026-12-01")
	wantLines(t, "no open project", calendarLines(t, store, "2026-12-01", "2026-12-02", "UTC", OpenProjects{}))
}

func runEventRepeats(t *testing.T, store eventTestStore) {
	until := func(input EventInput, day string) EventInput { input.RepeatUntil = day; return input }
	for _, check := range []struct {
		name           string
		input          EventInput
		from, to, zone string
		want           []string
	}{
		{"summer time starts in London", timedEvent("a", "2020-01-06T12:00", "2020-01-06T13:00", "Europe/London", RepeatDay), "2027-03-27", "2027-03-30", "Europe/London",
			[]string{"a 2027-03-27T12:00:00Z to 2027-03-27T13:00:00Z", "a 2027-03-28T11:00:00Z to 2027-03-28T12:00:00Z", "a 2027-03-29T11:00:00Z to 2027-03-29T12:00:00Z"}},
		{"summer time ends in London", timedEvent("a", "2020-01-06T12:00", "2020-01-06T13:00", "Europe/London", RepeatDay), "2026-10-24", "2026-10-26", "Europe/London",
			[]string{"a 2026-10-24T11:00:00Z to 2026-10-24T12:00:00Z", "a 2026-10-25T12:00:00Z to 2026-10-25T13:00:00Z"}},
		{"a time that does not exist in London", timedEvent("a", "2027-03-27T01:30", "2027-03-27T02:00", "Europe/London", RepeatDay), "2027-03-28", "2027-03-29", "Europe/London",
			[]string{"a 2027-03-28T01:30:00Z to 2027-03-28T02:00:00Z"}},
		{"a time that does not exist in New York", timedEvent("a", "2027-03-13T02:30", "2027-03-13T04:00", "America/New_York", RepeatDay), "2027-03-14", "2027-03-15", "America/New_York",
			[]string{"a 2027-03-14T07:30:00Z to 2027-03-14T08:00:00Z"}},
		{"an hour that takes place twice", timedEvent("a", "2026-10-25T00:30", "2026-10-25T02:30", "Europe/London", ""), "2026-10-25", "2026-10-26", "Europe/London",
			[]string{"a 2026-10-24T23:30:00Z to 2026-10-25T02:30:00Z"}},
		{"months without day 31", dayEvent("a", "2026-01-31", "2026-01-31", RepeatMonth), "2026-02-01", "2026-04-03", "UTC", []string{"a 2026-03-31 to 2026-03-31"}},
		{"29 February", dayEvent("a", "2024-02-29", "2024-02-29", RepeatYear), "2028-02-01", "2028-03-02", "UTC", []string{"a 2028-02-29 to 2028-02-29"}},
		{"29 February in another year", dayEvent("a", "2024-02-29", "2024-02-29", RepeatYear), "2027-02-01", "2027-03-02", "UTC", nil},
		{"29 February 2100 does not exist", dayEvent("a", "2024-02-29", "2024-02-29", RepeatYear), "2100-02-01", "2100-03-02", "UTC", nil},
		{"weekdays", dayEvent("a", "2026-12-24", "2026-12-24", RepeatWeekday), "2026-12-20", "2026-12-30", "UTC",
			[]string{"a 2026-12-24 to 2026-12-24", "a 2026-12-25 to 2026-12-25", "a 2026-12-28 to 2026-12-28", "a 2026-12-29 to 2026-12-29"}},
		{"weeks from long ago", timedEvent("a", "1900-01-01T09:00", "1900-01-01T10:00", "UTC", RepeatWeek), "2026-12-20", "2027-01-03", "UTC",
			[]string{"a 2026-12-21T09:00:00Z to 2026-12-21T10:00:00Z", "a 2026-12-28T09:00:00Z to 2026-12-28T10:00:00Z"}},
		{"the last day it repeats", until(dayEvent("a", "2026-12-01", "2026-12-01", RepeatWeek), "2026-12-15"), "2026-12-01", "2027-01-10", "UTC",
			[]string{"a 2026-12-01 to 2026-12-01", "a 2026-12-08 to 2026-12-08", "a 2026-12-15 to 2026-12-15"}},
		{"past midnight and over the start of the range", timedEvent("a", "2026-12-24T22:00", "2026-12-25T02:00", "Europe/London", RepeatDay), "2026-12-26", "2026-12-27", "Europe/London",
			[]string{"a 2026-12-25T22:00:00Z to 2026-12-26T02:00:00Z", "a 2026-12-26T22:00:00Z to 2026-12-27T02:00:00Z"}},
		{"ends as the range starts", timedEvent("a", "2026-12-25T22:00", "2026-12-26T00:00", "Europe/London", ""), "2026-12-26", "2026-12-27", "Europe/London", nil},
		{"starts as the range ends", timedEvent("a", "2026-12-27T00:00", "2026-12-27T01:00", "Europe/London", ""), "2026-12-26", "2026-12-27", "Europe/London", nil},
		{"many days over the whole range", dayEvent("a", "2026-12-01", "2026-12-31", ""), "2026-12-10", "2026-12-11", "UTC", []string{"a 2026-12-01 to 2026-12-31"}},
		{"many days, repeated with an end", until(dayEvent("a", "2026-11-28", "2026-12-04", RepeatMonth), "2026-11-28"), "2026-12-04", "2026-12-05", "UTC", []string{"a 2026-11-28 to 2026-12-04"}},
		{"the last day before the range", dayEvent("a", "2026-12-01", "2026-12-09", ""), "2026-12-10", "2026-12-11", "UTC", nil},
		{"another day in the zone of the reader", timedEvent("a", "2026-12-25T08:00", "2026-12-25T09:00", "Pacific/Kiritimati", ""), "2026-12-24", "2026-12-25", "Pacific/Pago_Pago",
			[]string{"a 2026-12-24T18:00:00Z to 2026-12-24T19:00:00Z"}},
		{"a whole day is the same day everywhere", dayEvent("a", "2026-12-25", "2026-12-25", ""), "2026-12-25", "2026-12-26", "Pacific/Kiritimati", []string{"a 2026-12-25 to 2026-12-25"}},
	} {
		t.Run(check.name, func(t *testing.T) {
			event := createTestEvent(t, store, "anna", check.input)
			wantLines(t, "range", calendarLines(t, store, check.from, check.to, check.zone, everyProject), check.want...)
			if err := store.DeleteEvent(event.ID, "anna", false, 1); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func runOneDayOfAnEvent(t *testing.T, store eventTestStore) {
	series := timedEvent("Lunch", "2026-12-07T12:00", "2026-12-07T13:00", "Europe/London", RepeatWeek)
	series.Repository = "bakery"
	made := createTestEvent(t, store, "anna", series)
	moved := timedEvent("Late lunch", "2026-12-15T15:00", "2026-12-15T16:00", "Europe/London", "")
	for name, call := range map[string]struct {
		actor    string
		revision int64
		day      string
		want     error
	}{
		"somebody else": {"bob", 1, "2026-12-14", ErrEventForbidden}, "old revision": {"anna", 9, "2026-12-14", ErrEventConflict},
		"another day": {"anna", 1, "2026-12-15", ErrNotFound}, "before it starts": {"anna", 1, "2026-11-30", ErrNotFound}, "no day": {"anna", 1, "soon", ErrNotFound},
	} {
		if err := store.SkipOccurrence(made.ID, call.actor, false, call.revision, call.day); !errors.Is(err, call.want) {
			t.Errorf("%s: skip error=%v, want %v", name, err, call.want)
		}
		if _, err := store.ReplaceOccurrence(made.ID, call.actor, false, call.revision, call.day, moved); !errors.Is(err, call.want) {
			t.Errorf("%s: replace error=%v, want %v", name, err, call.want)
		}
	}
	for name, change := range map[string]func(*EventInput){"repeats": func(e *EventInput) { e.Repeat = RepeatWeek }, "no title": func(e *EventInput) { e.Title = "" }} {
		wrong := moved
		change(&wrong)
		if _, err := store.ReplaceOccurrence(made.ID, "anna", false, 1, "2026-12-14", wrong); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if read, err := store.GetEvent(made.ID); err != nil || read.Revision != 1 || len(read.Skipped) != 0 {
		t.Fatalf("a refused change was saved: (%+v,%v)", read, err)
	}

	single, err := store.ReplaceOccurrence(made.ID, "root", true, 1, "2026-12-14", moved)
	if err != nil || single.ID == made.ID || single.Title != "Late lunch" || single.CreatedBy != "anna" || single.Revision != 1 {
		t.Fatalf("replace=(%+v,%v), want a new event of anna", single, err)
	}
	if err := store.SkipOccurrence(made.ID, "anna", false, 2, "2026-12-14"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a day that is left out already: %v", err)
	}
	if err := store.SkipOccurrence(made.ID, "anna", false, 2, "2026-12-07"); err != nil {
		t.Fatal(err)
	}
	if err := store.SkipOccurrence(single.ID, "anna", false, 1, "2026-12-15"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a day of an event that does not repeat: %v", err)
	}
	wantLines(t, "one day moved, one left out", calendarLines(t, store, "2026-12-01", "2026-12-23", "UTC", everyProject),
		"Late lunch 2026-12-15T15:00:00Z to 2026-12-15T16:00:00Z", "Lunch 2026-12-21T12:00:00Z to 2026-12-21T13:00:00Z")

	series.Title, series.Start, series.End = "Brunch", "2026-12-07T11:00", "2026-12-07T12:00"
	saved, err := store.UpdateEvent(made.ID, "anna", false, 3, series)
	if err != nil || !slices.Equal(saved.Skipped, []string{"2026-12-07", "2026-12-14"}) {
		t.Fatalf("another time keeps the days left out: (%+v,%v)", saved, err)
	}
	series.Start, series.End = "2026-12-08T11:00", "2026-12-08T12:00"
	if saved, err = store.UpdateEvent(made.ID, "anna", false, 4, series); err != nil || len(saved.Skipped) != 0 {
		t.Fatalf("another weekday forgets them: (%+v,%v)", saved, err)
	}
	wantLines(t, "after the change", calendarLines(t, store, "2026-12-01", "2026-12-16", "UTC", everyProject),
		"Brunch 2026-12-08T11:00:00Z to 2026-12-08T12:00:00Z", "Brunch 2026-12-15T11:00:00Z to 2026-12-15T12:00:00Z", "Late lunch 2026-12-15T15:00:00Z to 2026-12-15T16:00:00Z")
}

func runEventLimits(t *testing.T, store eventTestStore) {
	daily := createTestEvent(t, store, "anna", dayEvent("Daily", "2026-01-01", "2026-01-01", RepeatDay))
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for skip := range MaxEventSkips {
		if err := store.SkipOccurrence(daily.ID, "anna", false, int64(1+skip), day.AddDate(0, 0, skip).Format(EventDayLayout)); err != nil {
			t.Fatalf("skip %d: %v", skip, err)
		}
	}
	if err := store.SkipOccurrence(daily.ID, "anna", false, 1+MaxEventSkips, "2028-01-01"); !errors.Is(err, ErrEventLimit) {
		t.Errorf("one day too many: %v", err)
	}
	// 1998 events beside the two series of anna.
	weekly := createTestEvent(t, store, "anna", dayEvent("Weekly", "2026-01-05", "2026-01-05", RepeatWeek))
	for n := range MaxEventsPerCreator - 2 {
		createTestEvent(t, store, "anna", timedEvent(fmt.Sprintf("Full %04d", n), "2027-06-01T12:00", "2027-06-01T13:00", "UTC", ""))
	}
	if _, _, err := store.CreateEvent("anna", "", dayEvent("Extra", "2026-01-01", "2026-01-01", "")); !errors.Is(err, ErrEventLimit) {
		t.Errorf("one event too many: %v", err)
	}
	if _, err := store.ReplaceOccurrence(weekly.ID, "anna", false, 1, "2026-01-12", dayEvent("Extra", "2026-01-13", "2026-01-13", "")); !errors.Is(err, ErrEventLimit) {
		t.Errorf("a day of its own over the limit: %v", err)
	}
	if read, err := store.GetEvent(weekly.ID); err != nil || len(read.Skipped) != 0 {
		t.Errorf("the refused day was left out: (%+v,%v)", read, err)
	}
	for range 3 {
		createTestEvent(t, store, "bob", dayEvent("Bob", "2027-05-31", "2027-06-02", ""))
	}
	window, err := NewCalendarRange("2027-06-01", "2027-06-02", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	// 1998 full ones, one of the daily series and three of bob.
	found, truncated, err := store.ListCalendar(window, everyProject)
	if err != nil || !truncated || len(found) != MaxCalendarOccurrences || found[0].Event.Title != "Bob" {
		t.Errorf("a full range=(%d,%t,%v), want the first %d", len(found), truncated, err, MaxCalendarOccurrences)
	}
}

func runDatedThreads(t *testing.T, store eventTestStore) {
	ids := map[string]string{}
	for _, one := range []struct{ key, by, project, start, due string }{
		{"before", "anna", "bakery", "2026-12-01", "2026-12-09"},
		{"into", "anna", "bakery", "2026-12-01", "2026-12-10"},
		{"over", "bob", "bakery", "2026-12-01", "2026-12-31"},
		{"due only", "anna", "shop", "", "2026-12-11"},
		{"start only", "bob", "shop", "2026-12-11", ""},
		{"after", "anna", "bakery", "2026-12-12", ""},
		{"no dates", "anna", "bakery", "", ""},
	} {
		created, _, err := store.CreateTicketAs(one.key, one.by, Ticket{Repository: one.project, Task: one.key})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadDatesAs(created.Thread.ID, one.by, false, one.due, &one.start); err != nil {
			t.Fatal(err)
		}
		ids[created.Thread.ID] = one.key
	}
	for _, check := range []struct {
		name, holder string
		projects     []string
		open         OpenProjects
		want         []string
	}{
		{"everything", "", nil, everyProject, []string{"start only", "due only", "over", "into"}},
		{"held", "anna", nil, everyProject, []string{"due only", "into"}},
		{"held or in the project", "anna", []string{"bakery"}, everyProject, []string{"due only", "over", "into"}},
		{"of open projects", "anna", []string{"bakery"}, OpenProjects{Aliases: []string{"bakery"}}, []string{"over", "into"}},
	} {
		got := []string{}
		var before, snapshot uint64
		for more := true; more; {
			page, err := store.ListDatedThreads(t.Context(), ThreadDates{From: "2026-12-10", To: "2026-12-12"}, check.holder, check.projects, check.open, before, snapshot, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, thread := range page.Threads {
				got = append(got, ids[thread.ID])
			}
			before, snapshot, more = page.NextSequence, page.SnapshotSequence, page.HasMore
		}
		if !slices.Equal(got, check.want) {
			t.Errorf("%s: %v, want %v", check.name, got, check.want)
		}
	}
}

func TestEventInputIsChecked(t *testing.T) {
	lunch := timedEvent("Lunch", "2026-12-25T12:00", "2026-12-25T13:00", "Europe/London", "")
	holiday := dayEvent("Holiday", "2026-12-25", "2026-12-26", "")
	for name, check := range map[string]struct {
		base   EventInput
		change func(*EventInput)
		want   string
	}{
		"no title":              {lunch, func(e *EventInput) { e.Title = " " }, "Give the event a title of 1 to 200 characters."},
		"long title":            {lunch, func(e *EventInput) { e.Title = strings.Repeat("é", 201) }, "Give the event a title of 1 to 200 characters."},
		"long place":            {lunch, func(e *EventInput) { e.Place = strings.Repeat("é", 201) }, "The place can have at most 200 characters."},
		"long notes":            {lunch, func(e *EventInput) { e.Notes = strings.Repeat("é", 4001) }, "The notes can have at most 4000 characters."},
		"no zone":               {lunch, func(e *EventInput) { e.TimeZone = "" }, "Give a time zone by its name, such as Europe/London."},
		"the zone of a machine": {lunch, func(e *EventInput) { e.TimeZone = "Local" }, "Give a time zone by its name, such as Europe/London."},
		"unknown zone":          {lunch, func(e *EventInput) { e.TimeZone = "../etc/passwd" }, "Give a time zone by its name, such as Europe/London."},
		"seconds":               {lunch, func(e *EventInput) { e.End = "2026-12-25T13:00:30" }, string(errEventTime)},
		"a short hour":          {lunch, func(e *EventInput) { e.Start = "2026-12-25T9:00" }, string(errEventTime)},
		"no such day":           {holiday, func(e *EventInput) { e.End = "2026-02-29" }, string(errEventDay)},
		"a time for a day":      {holiday, func(e *EventInput) { e.End = "2026-12-26T10:00" }, string(errEventDay)},
		"a very late year":      {holiday, func(e *EventInput) { e.End = "9999-01-01" }, string(errEventDay)},
		"zone of a whole day":   {holiday, func(e *EventInput) { e.TimeZone = "UTC" }, "An event that lasts all day has no time zone."},
		"no length":             {lunch, func(e *EventInput) { e.End = e.Start }, "The end must be after the start."},
		"backwards":             {holiday, func(e *EventInput) { e.End = "2026-12-24" }, "The last day must not be before the first day."},
		"32 days":               {holiday, func(e *EventInput) { e.End = "2027-01-25" }, "An event can last at most 31 days."},
		"unknown repeat":        {lunch, func(e *EventInput) { e.Repeat = "hour" }, "An event can repeat every day, weekday, week, month or year."},
		"longer than a day":     {lunch, func(e *EventInput) { e.Repeat, e.End = RepeatDay, "2026-12-26T12:01" }, "An event that repeats must end before it takes place again."},
		"two whole days daily":  {holiday, func(e *EventInput) { e.Repeat = RepeatDay }, "An event that repeats must end before it takes place again."},
		"weekday on a Saturday": {dayEvent("a", "2026-12-26", "2026-12-26", RepeatWeekday), func(*EventInput) {}, "An event on weekdays must start on a day from Monday to Friday."},
		"end without repeats":   {lunch, func(e *EventInput) { e.RepeatUntil = "2026-12-30" }, "Only an event that repeats has a last day to repeat."},
		"end before the start":  {lunch, func(e *EventInput) { e.Repeat, e.RepeatUntil = RepeatWeek, "2026-12-24" }, "The last day it repeats must not be before the start."},
	} {
		input := check.base
		check.change(&input)
		if _, _, err := normalizeEventInput(input); !errors.Is(err, ErrInvalidInput) || err.Error() != check.want {
			t.Errorf("%s: error=%v, want %q", name, err, check.want)
		}
	}
	full := timedEvent(strings.Repeat("é", 200), "2026-12-25T12:00", "2026-12-26T12:00", "Europe/London", RepeatDay)
	full.Place, full.Notes = strings.Repeat("é", 200), strings.Repeat("é", 4000)
	for name, input := range map[string]EventInput{"the largest": full, "31 whole days": dayEvent("a", "2026-12-01", "2026-12-31", "")} {
		if _, _, err := normalizeEventInput(input); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCalendarRangeIsChecked(t *testing.T) {
	for _, wrong := range [][3]string{{"2026-12-01", "2026-12-01", "UTC"}, {"2026-12-02", "2026-12-01", "UTC"}, {"2026-12-01", "2027-02-02", "UTC"}, {"2026-12-01", "2026-12-02", ""}, {"2026-12-01", "2026-12-02", "Local"}, {"2026-02-30", "2026-03-02", "UTC"}} {
		if _, err := NewCalendarRange(wrong[0], wrong[1], wrong[2]); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%v: %v", wrong, err)
		}
	}
	window, err := NewCalendarRange("2026-12-01", "2027-02-01", "America/New_York")
	if err != nil || window.From.Format(time.RFC3339) != "2026-12-01T05:00:00Z" || window.To.Format(time.RFC3339) != "2027-02-01T05:00:00Z" {
		t.Fatalf("62 days=(%+v,%v)", window, err)
	}
	// Midnight does not exist there on the day summer time starts.
	if window, err = NewCalendarRange("2018-11-04", "2018-11-05", "America/Sao_Paulo"); err != nil || window.From.Format(time.RFC3339) != "2018-11-04T03:00:00Z" {
		t.Fatalf("a day without midnight=(%+v,%v)", window, err)
	}
}

// Reading a range takes as long for an event from 1900 as for one of today.
func TestOldRepeatingEventIsNotWalkedDayByDay(t *testing.T) {
	event := CalendarEvent{EventInput: dayEvent("a", "1900-01-01", "1900-01-01", RepeatDay)}
	window, err := NewCalendarRange("2900-01-01", "2900-02-01", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	reader := newCalendarReader(window)
	started := time.Now()
	for range 1000 {
		reader.found = nil
		if reader.add(event); len(reader.found) != 31 {
			t.Fatalf("found=%d", len(reader.found))
		}
	}
	// 1000 years of days, a thousand times, takes minutes.
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("reading took %s", took)
	}
}

func TestAnEventInAnUnknownTimeZoneDoesNotHideTheOthers(t *testing.T) {
	window, err := NewCalendarRange("2026-12-01", "2027-01-01", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	reader := newCalendarReader(window)
	reader.add(CalendarEvent{ID: "event_lost", EventInput: timedEvent("Lost", "2026-12-24T12:00", "2026-12-24T13:00", "Atlantis/Capital", "")})
	reader.add(CalendarEvent{ID: "event_kept", EventInput: timedEvent("Kept", "2026-12-25T12:00", "2026-12-25T13:00", "Europe/London", "")})
	if found, _ := reader.result(); len(found) != 1 || found[0].Event.ID != "event_kept" {
		t.Fatalf("found=%+v", found)
	}
}
