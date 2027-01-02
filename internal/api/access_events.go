package restapi

import (
	"context"
	"errors"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Access gate for calendar events and schedules.

// errEventsUnavailable answers a server whose store has no events.
var errEventsUnavailable = errors.New("events are unavailable")

func (v viewer) events() (restjobs.EventStore, error) {
	store, ok := v.h.manager.(restjobs.EventStore)
	if !ok {
		return nil, errEventsUnavailable
	}
	return store, nil
}

// Event reads an event of a project the person may open, or one with no project. Missing and hidden events are both
// ErrNotFound.
func (v viewer) Event(id string) (restjobs.CalendarEvent, error) {
	store, err := v.events()
	if err != nil {
		return restjobs.CalendarEvent{}, err
	}
	return v.openedEvent(store.GetEvent(id))
}

func (v viewer) openedEvent(event restjobs.CalendarEvent, err error) (restjobs.CalendarEvent, error) {
	if err == nil && !v.CanOpen(event.Repository) {
		return restjobs.CalendarEvent{}, restjobs.ErrNotFound
	}
	return event, err
}

// Occurrences lists when the events that Event reads take place in the range. The bool is true when there are more.
func (v viewer) Occurrences(window restjobs.CalendarRange) ([]restjobs.Occurrence, bool, error) {
	store, err := v.events()
	if err != nil {
		return nil, false, err
	}
	open, err := v.openProjects()
	if err != nil {
		return nil, false, err
	}
	return store.ListCalendar(window, open)
}

// ActiveSchedules lists the active schedules of the projects the person may open, also those of others. It is wider
// than Schedules, so show no more of one than when it runs, for whom, and its title.
func (v viewer) ActiveSchedules() ([]restjobs.Schedule, error) {
	store, err := v.schedules()
	if errors.Is(err, errSchedulesUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := v.openProjects(); err != nil {
		return nil, err
	}
	schedules, err := store.ListAllSchedules()
	return slices.DeleteFunc(schedules, func(schedule restjobs.Schedule) bool {
		return schedule.Status != restjobs.ScheduleActive || !v.CanOpen(schedule.Repository)
	}), err
}

// eventChanges changes the calendar's events, and tells the open calendars. Read the event with Event first; the store
// refuses a person who may not edit it, and a revision other than the one read.
type eventChanges struct {
	person viewer
	store  restjobs.EventStore
}

// eventWriter returns the event changes for the person, or writes 503 when the server has no events.
func (h *Handler) eventWriter(w http.ResponseWriter, person viewer) (eventChanges, bool) {
	store, err := person.events()
	if err != nil {
		h.writeManagerError(w, err)
	}
	return eventChanges{person: person, store: store}, err == nil
}

func (e eventChanges) changed(err error, aliases ...string) {
	if err == nil {
		e.person.h.threadEvents.calendarChanged(aliases...)
	}
}

// Create hides the event of an earlier request with the same key when it has since closed to the person.
func (e eventChanges) Create(key string, input restjobs.EventInput) (restjobs.CalendarEvent, bool, error) {
	event, replayed, err := e.store.CreateEvent(e.person.caller.ID, key, input)
	if !replayed {
		e.changed(err, event.Repository)
	}
	event, err = e.person.openedEvent(event, err)
	return event, replayed, err
}

func (e eventChanges) Update(event restjobs.CalendarEvent, input restjobs.EventInput) (restjobs.CalendarEvent, error) {
	saved, err := e.store.UpdateEvent(event.ID, e.person.caller.ID, e.person.operator(), event.Revision, input)
	e.changed(err, event.Repository, saved.Repository)
	return saved, err
}

func (e eventChanges) Delete(event restjobs.CalendarEvent) error {
	err := e.store.DeleteEvent(event.ID, e.person.caller.ID, e.person.operator(), event.Revision)
	e.changed(err, event.Repository)
	return err
}

func (e eventChanges) Skip(event restjobs.CalendarEvent, day string) error {
	err := e.store.SkipOccurrence(event.ID, e.person.caller.ID, e.person.operator(), event.Revision, day)
	e.changed(err, event.Repository)
	return err
}

func (e eventChanges) Replace(event restjobs.CalendarEvent, day string, input restjobs.EventInput) (restjobs.CalendarEvent, error) {
	made, err := e.store.ReplaceOccurrence(event.ID, e.person.caller.ID, e.person.operator(), event.Revision, day, input)
	e.changed(err, event.Repository, made.Repository)
	return made, err
}

// errSchedulesUnavailable answers a server whose store has no schedules.
var errSchedulesUnavailable = errors.New("schedules are unavailable")

func (v viewer) schedules() (restjobs.ScheduleStore, error) {
	store, ok := v.h.manager.(restjobs.ScheduleStore)
	if !ok {
		return nil, errSchedulesUnavailable
	}
	return store, nil
}

// Schedule reads a schedule the person created, or any for an operator. Missing and hidden schedules are both ErrNotFound.
func (v viewer) Schedule(id string) (restjobs.Schedule, error) {
	store, err := v.schedules()
	if err != nil {
		return restjobs.Schedule{}, err
	}
	schedule, err := store.GetSchedule(id)
	if err == nil && (!v.operator() && schedule.Owner != v.caller.ID || !v.CanOpen(schedule.Repository)) {
		return restjobs.Schedule{}, restjobs.ErrNotFound
	}
	return schedule, err
}

// Schedules lists what Schedule reads.
func (v viewer) Schedules() ([]restjobs.Schedule, error) {
	store, err := v.schedules()
	if err != nil {
		return nil, err
	}
	if v.operator() {
		return store.ListAllSchedules()
	}
	schedules, err := store.ListSchedules(v.caller.ID)
	return slices.DeleteFunc(schedules, func(schedule restjobs.Schedule) bool { return !v.CanOpen(schedule.Repository) }), err
}

// RecentSchedules lists the newest schedules for the operator's dashboard.
func (v viewer) RecentSchedules(limit int) ([]restjobs.Schedule, error) {
	store, err := v.schedules()
	if err != nil || !v.operator() {
		return nil, err
	}
	return store.ListRecentSchedules(limit)
}

// OpenScheduleTicket is the ticket that keeps the timed runs of a schedule the person reads from starting, or empty. A
// read that fails only leaves out the way to the ticket.
func (v viewer) OpenScheduleTicket(ctx context.Context, schedule restjobs.Schedule) string {
	store, err := v.schedules()
	if err != nil {
		return ""
	}
	id, err := store.OpenScheduleTicket(ctx, schedule)
	if err != nil {
		return ""
	}
	return id
}

// ScheduleRuns lists the runs of a schedule that Schedule reads. An earlier run can name another project, so the
// store leaves out what the person may not open before it cuts a page.
func (v viewer) ScheduleRuns(id string, before uint64, limit int) (restjobs.ScheduleRunPage, error) {
	store, err := v.schedules()
	if err != nil {
		return restjobs.ScheduleRunPage{}, err
	}
	if _, err := v.Schedule(id); err != nil {
		return restjobs.ScheduleRunPage{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.ScheduleRunPage{}, err
	}
	return store.ListScheduleRuns(id, v.caller.ID, v.operator(), open, before, limit)
}

// ScheduleHistory lists the changes to a schedule that Schedule reads. They name no project.
func (v viewer) ScheduleHistory(id string, after int64, limit int) (restjobs.ScheduleAuditPage, error) {
	store, err := v.schedules()
	if err != nil {
		return restjobs.ScheduleAuditPage{}, err
	}
	if _, err := v.Schedule(id); err != nil {
		return restjobs.ScheduleAuditPage{}, err
	}
	return store.ListScheduleHistory(id, v.caller.ID, v.operator(), after, limit)
}

// scheduleChanges changes the schedules the person may open. The store refuses one they did not create.
type scheduleChanges struct {
	person viewer
	store  restjobs.ScheduleStore
}

// scheduleWriter returns the schedule changes for the person, or writes 503 when the store has no schedules.
func (h *Handler) scheduleWriter(w http.ResponseWriter, person viewer) (scheduleChanges, bool) {
	store, err := person.schedules()
	if err != nil {
		h.writeManagerError(w, err)
	}
	return scheduleChanges{person: person, store: store}, err == nil
}

// openID is the ID to change and its project, or none for a schedule the person may not open. The store then answers
// as it does for one that does not exist, whatever else is wrong with the change.
func (s scheduleChanges) openID(id string) (openID, alias string, err error) {
	schedule, err := s.store.GetSchedule(id)
	switch {
	case errors.Is(err, restjobs.ErrNotFound):
		return id, "", nil
	case err != nil:
		return "", "", err
	case !s.person.CanOpen(schedule.Repository):
		return "", "", nil
	}
	return id, schedule.Repository, nil
}

// Create hides the schedule of an earlier request with the same key when it has since closed to the person.
func (s scheduleChanges) Create(key string, input restjobs.ScheduleInput) (restjobs.Schedule, bool, error) {
	schedule, replayed, err := s.store.CreateSchedule(s.person.caller.ID, key, input)
	if err == nil && !replayed {
		s.person.h.threadEvents.calendarChanged(schedule.Repository)
	}
	if err == nil && !s.person.CanOpen(schedule.Repository) {
		return restjobs.Schedule{}, false, restjobs.ErrNotFound
	}
	return schedule, replayed, err
}

func (s scheduleChanges) Mutate(id string, revision int64, mutation restjobs.ScheduleMutation, input *restjobs.ScheduleInput) (restjobs.Schedule, error) {
	id, before, err := s.openID(id)
	if err != nil {
		return restjobs.Schedule{}, err
	}
	schedule, err := s.store.MutateScheduleAs(id, s.person.caller.ID, s.person.operator(), revision, mutation, input)
	if err == nil {
		s.person.h.threadEvents.calendarChanged(before, schedule.Repository)
	}
	return schedule, err
}

func (s scheduleChanges) RunNow(id string) (restjobs.ScheduleRun, error) {
	id, _, err := s.openID(id)
	if err != nil {
		return restjobs.ScheduleRun{}, err
	}
	return s.store.RunScheduleNow(id, s.person.caller.ID, s.person.operator())
}
