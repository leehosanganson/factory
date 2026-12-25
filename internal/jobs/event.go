package restjobs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrEventForbidden = errors.New("event change is not allowed")
	ErrEventLimit     = errors.New("event limit reached")
	ErrEventConflict  = errors.New("event revision conflict")
)

// EventInputError says in words for the person what is wrong with an event. It is an ErrInvalidInput.
type EventInputError string

func (e EventInputError) Error() string { return string(e) }

func (EventInputError) Is(target error) bool { return target == ErrInvalidInput }

const (
	MaxEventTitleRunes = 200
	MaxEventPlaceRunes = 200
	MaxEventNotesRunes = 4000
	// MaxEventsPerCreator bounds how many events one person keeps.
	MaxEventsPerCreator = 2000
	// MaxEventSkips bounds how many days of one repeating event are left out.
	MaxEventSkips = 366
)

// How an event repeats. An empty value is an event that takes place once.
const (
	RepeatDay     = "day"
	RepeatWeekday = "weekday"
	RepeatWeek    = "week"
	RepeatMonth   = "month"
	RepeatYear    = "year"
)

// repeatDays is how many days one occurrence may last. A shortest month and a shortest year.
var repeatDays = map[string]int{RepeatDay: 1, RepeatWeekday: 1, RepeatWeek: 7, RepeatMonth: 28, RepeatYear: 365}

// EventInput is what a person writes of an event. The JSON is only for the hash of a create request.
type EventInput struct {
	Title  string
	AllDay bool
	// Start and End are days for an event that lasts all day, and End is then the last day. Otherwise they are clock
	// times in TimeZone.
	Start, End, TimeZone string
	Repeat               string
	// RepeatUntil is the last day an occurrence may start on, or empty for no end.
	RepeatUntil string
	// Repository is the alias of the project that may see the event, or empty for everyone.
	Repository   string
	Place, Notes string
}

// CalendarEvent is an entry of the calendar that is not work: a meeting, a holiday.
type CalendarEvent struct {
	EventInput
	ID       string
	Revision int64
	// Skipped are the days a repeating event leaves out, sorted.
	Skipped   []string
	CreatedBy string

	key, hash string
}

// EventStore keeps the calendar's events. A store does not decide who may see an event; the API layer does, except in
// ListCalendar, which returns only the events of open projects. A change names the revision it is based on.
type EventStore interface {
	// CreateEvent returns the event of an earlier request with the same key, if it had one, and then true.
	CreateEvent(actor, key string, input EventInput) (CalendarEvent, bool, error)
	GetEvent(id string) (CalendarEvent, error)
	UpdateEvent(id, actor string, operator bool, revision int64, input EventInput) (CalendarEvent, error)
	DeleteEvent(id, actor string, operator bool, revision int64) error
	// SkipOccurrence leaves out one day of a repeating event.
	SkipOccurrence(id, actor string, operator bool, revision int64, day string) error
	// ReplaceOccurrence also saves an event of its own for that day, and returns it. Its creator is the creator of the
	// repeating event.
	ReplaceOccurrence(id, actor string, operator bool, revision int64, day string, input EventInput) (CalendarEvent, error)
	// ListCalendar returns what takes place in the range, earliest first. The bool is true when there is more.
	ListCalendar(window CalendarRange, open OpenProjects) ([]Occurrence, bool, error)
}

var _ EventStore = (*LocalManager)(nil)

func (e CalendarEvent) CanEdit(actor string, operator bool) bool {
	return operator || e.CreatedBy == actor
}

// times reads when a stored event takes place.
func (e CalendarEvent) times(zone func(string) (*time.Location, error)) (eventTimes, error) {
	times, err := e.EventInput.times(zone)
	times.skipped = e.Skipped
	return times, err
}

const (
	errEventDay  = EventInputError("Give the start and the end as real days in YYYY-MM-DD form.")
	errEventTime = EventInputError("Give the start and the end as real times in YYYY-MM-DDTHH:MM form.")
)

func (input EventInput) times(zone func(string) (*time.Location, error)) (eventTimes, error) {
	times := eventTimes{repeat: input.Repeat}
	layout, wrong := EventTimeLayout, errEventTime
	if input.AllDay {
		layout, wrong = EventDayLayout, errEventDay
	}
	var err error
	if times.start, err = parseCalendarTime(layout, input.Start); err != nil {
		return eventTimes{}, wrong
	}
	if times.end, err = parseCalendarTime(layout, input.End); err != nil {
		return eventTimes{}, wrong
	}
	if !input.AllDay {
		if times.zone, err = zone(input.TimeZone); err != nil {
			return eventTimes{}, EventInputError("Give a time zone by its name, such as Europe/London.")
		}
	}
	if input.RepeatUntil != "" {
		if times.until, err = ParseCalendarDay(input.RepeatUntil); err != nil {
			return eventTimes{}, EventInputError("Give the last day it repeats in YYYY-MM-DD form.")
		}
	}
	return times, nil
}

func normalizeEventInput(input EventInput) (EventInput, eventTimes, error) {
	refuse := func(message string) (EventInput, eventTimes, error) {
		return EventInput{}, eventTimes{}, EventInputError(message)
	}
	input.Title, input.Place = strings.TrimSpace(input.Title), strings.TrimSpace(input.Place)
	input.Notes, input.Repository = strings.TrimSpace(input.Notes), strings.TrimSpace(input.Repository)
	if input.Title == "" || !shortText(input.Title, MaxEventTitleRunes, false) {
		return refuse(fmt.Sprintf("Give the event a title of 1 to %d characters.", MaxEventTitleRunes))
	}
	if !shortText(input.Place, MaxEventPlaceRunes, false) {
		return refuse(fmt.Sprintf("The place can have at most %d characters.", MaxEventPlaceRunes))
	}
	if !shortText(input.Notes, MaxEventNotesRunes, true) {
		return refuse(fmt.Sprintf("The notes can have at most %d characters.", MaxEventNotesRunes))
	}
	if !validText(input.Repository, 0, maxAliasBytes, false) {
		return EventInput{}, eventTimes{}, ErrInvalidInput
	}
	if input.AllDay && input.TimeZone != "" {
		return refuse("An event that lasts all day has no time zone.")
	}
	times, err := input.times(loadCalendarZone)
	if err != nil {
		return EventInput{}, eventTimes{}, err
	}
	length := times.end.Sub(times.start)
	if input.AllDay {
		if length < 0 {
			return refuse("The last day must not be before the first day.")
		}
		length += eventDay
	}
	if length <= 0 {
		return refuse("The end must be after the start.")
	}
	if length > maxEventDays*eventDay {
		return refuse(fmt.Sprintf("An event can last at most %d days.", maxEventDays))
	}
	if input.Repeat == "" {
		if input.RepeatUntil != "" {
			return refuse("Only an event that repeats has a last day to repeat.")
		}
		return input, times, nil
	}
	days, ok := repeatDays[input.Repeat]
	switch {
	case !ok:
		return refuse("An event can repeat every day, weekday, week, month or year.")
	case length > time.Duration(days)*eventDay:
		return refuse("An event that repeats must end before it takes place again.")
	case input.Repeat == RepeatWeekday && !onWeekday(times.start):
		return refuse("An event on weekdays must start on a day from Monday to Friday.")
	case !times.until.IsZero() && times.until.Before(times.firstDay()):
		return refuse("The last day it repeats must not be before the start.")
	}
	return input, times, nil
}

func shortText(value string, runes int, lines bool) bool {
	return utf8.RuneCountInString(value) <= runes && validText(value, 0, 4*runes, lines)
}

func newEvent(creator string, input EventInput) (CalendarEvent, eventTimes, error) {
	input, times, err := normalizeEventInput(input)
	if err != nil {
		return CalendarEvent{}, eventTimes{}, err
	}
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return CalendarEvent{}, eventTimes{}, fmt.Errorf("create event identity: %w", err)
	}
	return CalendarEvent{EventInput: input, ID: "event_" + hex.EncodeToString(value[:]), Revision: 1, CreatedBy: creator}, times, nil
}

// createEvent checks a create request before a store reads anything.
func createEvent(actor, key string, input EventInput) (CalendarEvent, eventTimes, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID || !validText(key, 0, maxKeyBytes, false) {
		return CalendarEvent{}, eventTimes{}, ErrInvalidInput
	}
	event, times, err := newEvent(actor, input)
	if err != nil || key == "" {
		return event, times, err
	}
	request, err := json.Marshal(event.EventInput)
	if err != nil {
		return CalendarEvent{}, eventTimes{}, ErrInvalidInput
	}
	hash := sha256.Sum256(request)
	event.key, event.hash = key, hex.EncodeToString(hash[:])
	return event, times, nil
}

// replayOf returns the event an earlier request with the key of event made.
func (e CalendarEvent) replayOf(event CalendarEvent) (CalendarEvent, bool, error) {
	if e.hash != event.hash {
		return CalendarEvent{}, false, ErrIdempotencyConflict
	}
	return e, true, nil
}

func (e CalendarEvent) mayChange(actor string, operator bool, revision int64) error {
	if !e.CanEdit(actor, operator) {
		return ErrEventForbidden
	}
	if e.Revision != revision {
		return ErrEventConflict
	}
	return nil
}

// updated is the event with new content. A skipped day on which it no longer takes place is forgotten.
func (e CalendarEvent) updated(actor string, operator bool, revision int64, input EventInput) (CalendarEvent, eventTimes, error) {
	if err := e.mayChange(actor, operator, revision); err != nil {
		return CalendarEvent{}, eventTimes{}, err
	}
	input, times, err := normalizeEventInput(input)
	if err != nil {
		return CalendarEvent{}, eventTimes{}, err
	}
	skipped := []string{}
	if input.Repeat != "" {
		for _, text := range e.Skipped {
			if day, err := ParseCalendarDay(text); err == nil && times.repeatsOn(day) {
				skipped = append(skipped, text)
			}
		}
	}
	e.EventInput, e.Skipped = input, skipped
	e.Revision++
	return e, times, nil
}

// without is a repeating event with one more day left out. A day on which it does not take place is ErrNotFound.
func (e CalendarEvent) without(actor string, operator bool, revision int64, text string) (CalendarEvent, error) {
	if err := e.mayChange(actor, operator, revision); err != nil {
		return CalendarEvent{}, err
	}
	times, err := e.times(loadCalendarZone)
	if err != nil {
		return CalendarEvent{}, err
	}
	day, err := ParseCalendarDay(text)
	if err != nil || e.Repeat == "" || !times.startsOn(day) {
		return CalendarEvent{}, ErrNotFound
	}
	if len(e.Skipped) >= MaxEventSkips {
		return CalendarEvent{}, ErrEventLimit
	}
	e.Skipped = append(slices.Clone(e.Skipped), text)
	slices.Sort(e.Skipped)
	e.Revision++
	return e, nil
}

// replacing is the event of its own that takes the place of one day of series.
func replacing(series CalendarEvent, input EventInput) (CalendarEvent, eventTimes, error) {
	if input.Repeat != "" || input.RepeatUntil != "" {
		return CalendarEvent{}, eventTimes{}, EventInputError("One day of an event does not repeat.")
	}
	return newEvent(series.CreatedBy, input)
}

func (m *LocalManager) CreateEvent(actor, key string, input EventInput) (CalendarEvent, bool, error) {
	event, _, err := createEvent(actor, key, input)
	if err != nil {
		return CalendarEvent{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return CalendarEvent{}, false, ErrManagerClosed
	}
	if event.key != "" {
		for _, stored := range m.events {
			if stored.CreatedBy == event.CreatedBy && stored.key == event.key {
				return stored.replayOf(event)
			}
		}
	}
	return event, false, m.addEventLocked(event)
}

func (m *LocalManager) addEventLocked(event CalendarEvent) error {
	count := 0
	for _, stored := range m.events {
		if stored.CreatedBy == event.CreatedBy {
			count++
		}
	}
	if count >= MaxEventsPerCreator {
		return ErrEventLimit
	}
	m.events[event.ID] = event
	return nil
}

func (m *LocalManager) GetEvent(id string) (CalendarEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	event, ok := m.events[id]
	if !ok {
		return CalendarEvent{}, ErrNotFound
	}
	return event, nil
}

// changeEvent runs change on a stored event while nothing else can change it.
func (m *LocalManager) changeEvent(id string, change func(CalendarEvent) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	event, ok := m.events[id]
	if !ok {
		return ErrNotFound
	}
	return change(event)
}

func (m *LocalManager) UpdateEvent(id, actor string, operator bool, revision int64, input EventInput) (CalendarEvent, error) {
	var saved CalendarEvent
	err := m.changeEvent(id, func(event CalendarEvent) (err error) {
		if saved, _, err = event.updated(actor, operator, revision, input); err == nil {
			m.events[id] = saved
		}
		return err
	})
	return saved, err
}

func (m *LocalManager) DeleteEvent(id, actor string, operator bool, revision int64) error {
	return m.changeEvent(id, func(event CalendarEvent) error {
		if err := event.mayChange(actor, operator, revision); err != nil {
			return err
		}
		delete(m.events, id)
		return nil
	})
}

func (m *LocalManager) SkipOccurrence(id, actor string, operator bool, revision int64, day string) error {
	return m.changeEvent(id, func(event CalendarEvent) error {
		event, err := event.without(actor, operator, revision, day)
		if err == nil {
			m.events[id] = event
		}
		return err
	})
}

func (m *LocalManager) ReplaceOccurrence(id, actor string, operator bool, revision int64, day string, input EventInput) (CalendarEvent, error) {
	var made CalendarEvent
	err := m.changeEvent(id, func(event CalendarEvent) error {
		series, err := event.without(actor, operator, revision, day)
		if err != nil {
			return err
		}
		if made, _, err = replacing(series, input); err != nil {
			return err
		}
		if err := m.addEventLocked(made); err != nil {
			return err
		}
		m.events[id] = series
		return nil
	})
	if err != nil {
		return CalendarEvent{}, err
	}
	return made, nil
}

func (m *LocalManager) ListCalendar(window CalendarRange, open OpenProjects) ([]Occurrence, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	reader := newCalendarReader(window)
	for _, event := range m.events {
		if !open.has(event.Repository) {
			continue
		}
		if err := reader.add(event); err != nil {
			return nil, false, err
		}
	}
	found, truncated := reader.result()
	return found, truncated, nil
}
