package restjobs

import (
	"cmp"
	"slices"
	"time"
	_ "time/tzdata" // Time zones also without a zone database on the machine.
)

const (
	// EventDayLayout and EventTimeLayout are the only forms of an event's day and wall-clock time.
	EventDayLayout  = "2006-01-02"
	EventTimeLayout = "2006-01-02T15:04"

	eventDay = 24 * time.Hour
	// maxEventDays is how long one occurrence may last.
	maxEventDays = 31
	// MaxCalendarDays is the longest range one read may ask for.
	MaxCalendarDays = 62
	// MaxCalendarOccurrences is the most occurrences one read returns.
	MaxCalendarOccurrences = 2000

	minCalendarYear = 1900
	maxCalendarYear = 2999
)

// ParseCalendarDay reads a real day, written as YYYY-MM-DD, as midnight UTC.
func ParseCalendarDay(value string) (time.Time, error) {
	return parseCalendarTime(EventDayLayout, value)
}

func parseCalendarTime(layout, value string) (time.Time, error) {
	at, err := time.Parse(layout, value)
	if err != nil || at.Format(layout) != value || at.Year() < minCalendarYear || at.Year() > maxCalendarYear {
		return time.Time{}, ErrInvalidInput
	}
	return at, nil
}

func loadCalendarZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, ErrInvalidInput
	}
	zone, err := time.LoadLocation(name)
	if err != nil {
		return nil, ErrInvalidInput
	}
	return zone, nil
}

// inZone is the instant at which a clock in zone shows wall, a time written in UTC. A time the clock leaves out when
// summer time starts moves forward by the gap. time.Date alone moves it back in zones west of Greenwich.
func inZone(wall time.Time, zone *time.Location) time.Time {
	at := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, zone)
	if shown := onClock(at); shown.Before(wall) {
		at = at.Add(wall.Sub(shown))
	}
	return at
}

// onClock is what the clock shows at an instant, written in UTC.
func onClock(at time.Time) time.Time {
	return time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), 0, time.UTC)
}

func dayOf(wall time.Time) time.Time { return wall.Truncate(eventDay) }

// CalendarRange is the days from FromDay to ToDay, which is not included, as a clock in one time zone shows them.
type CalendarRange struct {
	FromDay, ToDay time.Time // Midnights in UTC.
	From, To       time.Time // The instants at which the days start.
	zone           *time.Location
}

// NewCalendarRange reads a range of one day to MaxCalendarDays days.
func NewCalendarRange(from, to, timeZone string) (CalendarRange, error) {
	zone, err := loadCalendarZone(timeZone)
	if err != nil {
		return CalendarRange{}, err
	}
	fromDay, err := ParseCalendarDay(from)
	if err != nil {
		return CalendarRange{}, err
	}
	toDay, err := ParseCalendarDay(to)
	if err != nil {
		return CalendarRange{}, err
	}
	if days := toDay.Sub(fromDay) / eventDay; days < 1 || days > MaxCalendarDays {
		return CalendarRange{}, ErrInvalidInput
	}
	return CalendarRange{FromDay: fromDay, ToDay: toDay, From: inZone(fromDay, zone).UTC(), To: inZone(toDay, zone).UTC(), zone: zone}, nil
}

// eventTimes is when an event takes place. The days and clock times are written in UTC.
type eventTimes struct {
	start, end time.Time
	until      time.Time // Zero when it repeats without an end.
	repeat     string
	zone       *time.Location // Nil for an event that lasts all day.
	skipped    []string
}

func (e eventTimes) firstDay() time.Time { return dayOf(e.start) }

// repeatsOn reports whether an occurrence starts on day, also one that is skipped.
func (e eventTimes) repeatsOn(day time.Time) bool {
	first := e.firstDay()
	if day.Before(first) || !e.until.IsZero() && day.After(e.until) {
		return false
	}
	switch e.repeat {
	case RepeatDay:
		return true
	case RepeatWeekday:
		return onWeekday(day)
	case RepeatWeek:
		return day.Weekday() == first.Weekday()
	case RepeatMonth:
		return day.Day() == first.Day()
	case RepeatYear:
		return day.Day() == first.Day() && day.Month() == first.Month()
	}
	return day.Equal(first)
}

func (e eventTimes) startsOn(day time.Time) bool {
	return e.repeatsOn(day) && !slices.Contains(e.skipped, day.Format(EventDayLayout))
}

func onWeekday(day time.Time) bool {
	return day.Weekday() != time.Saturday && day.Weekday() != time.Sunday
}

// instants are the start and end of the occurrence that starts on day.
func (e eventTimes) instants(day time.Time) (start, end time.Time) {
	wall := day.Add(e.start.Sub(e.firstDay()))
	length := e.end.Sub(e.start)
	start, end = inZone(wall, e.zone), inZone(wall.Add(length), e.zone)
	if !end.After(start) {
		// Summer time started between them.
		end = start.Add(length)
	}
	return start.UTC(), end.UTC()
}

// lastDay is the last day any occurrence can touch, or zero when it repeats without an end.
func (e eventTimes) lastDay() time.Time {
	switch {
	case e.repeat == "":
		return dayOf(e.end)
	case e.until.IsZero():
		return time.Time{}
	}
	return e.until.Add(dayOf(e.end).Sub(e.firstDay()))
}

// Occurrence is one time an event takes place.
type Occurrence struct {
	Event CalendarEvent
	// Day is the day it starts on, in the time zone of the event.
	Day string
	// StartAt and EndAt are instants, or zero for an event that lasts all day. Then it lasts from Day to EndDay.
	StartAt, EndAt time.Time
	EndDay         string

	order time.Time
}

// calendarReader collects what a range shows of events that come in any order.
type calendarReader struct {
	window    CalendarRange
	zones     map[string]*time.Location
	found     []Occurrence
	truncated bool
}

func newCalendarReader(window CalendarRange) *calendarReader {
	return &calendarReader{window: window, zones: map[string]*time.Location{}}
}

func (r *calendarReader) zone(name string) (*time.Location, error) {
	if zone, ok := r.zones[name]; ok {
		return zone, nil
	}
	zone, err := loadCalendarZone(name)
	if err == nil {
		r.zones[name] = zone
	}
	return zone, err
}

// add looks only at days near the range, however long ago the event started.
// An event this host cannot read, such as one in a time zone it does not know, is left out: the rest still shows.
func (r *calendarReader) add(event CalendarEvent) {
	times, err := event.times(r.zone)
	if err != nil {
		return
	}
	span := dayOf(times.end).Sub(times.firstDay())
	day, last := r.window.FromDay.Add(-span), r.window.ToDay
	if times.zone != nil {
		day, last = dayOf(onClock(r.window.From.In(times.zone))).Add(-span-eventDay), dayOf(onClock(r.window.To.In(times.zone)))
	}
	if first := times.firstDay(); day.Before(first) {
		day = first
	}
	for ; !day.After(last); day = day.Add(eventDay) {
		if !times.startsOn(day) {
			continue
		}
		found := Occurrence{Event: event, Day: day.Format(EventDayLayout)}
		if times.zone == nil {
			if !day.Before(r.window.ToDay) {
				break
			}
			found.EndDay, found.order = day.Add(span).Format(EventDayLayout), inZone(day, r.window.zone)
		} else {
			found.StartAt, found.EndAt = times.instants(day)
			if !found.StartAt.Before(r.window.To) || !found.EndAt.After(r.window.From) {
				continue
			}
			found.order = found.StartAt
		}
		r.found = append(r.found, found)
	}
	if len(r.found) > 2*MaxCalendarOccurrences {
		r.cut()
	}
}

// cut keeps the earliest occurrences.
func (r *calendarReader) cut() {
	slices.SortFunc(r.found, func(a, b Occurrence) int {
		return cmp.Or(a.order.Compare(b.order), -cmp.Compare(a.EndDay, b.EndDay), cmp.Compare(a.Event.ID, b.Event.ID))
	})
	if len(r.found) > MaxCalendarOccurrences {
		clear(r.found[MaxCalendarOccurrences:])
		r.found, r.truncated = r.found[:MaxCalendarOccurrences], true
	}
}

func (r *calendarReader) result() ([]Occurrence, bool) {
	r.cut()
	return r.found, r.truncated
}
