package restapi

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// maxCalendarThreads is the most tickets one read of the calendar returns.
	maxCalendarThreads = 500
	// maxCalendarRuns is the most coming runs one schedule shows.
	maxCalendarRuns = 200
)

type personRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type eventResponse struct {
	ID          string    `json:"id"`
	Revision    int64     `json:"revision"`
	Title       string    `json:"title"`
	AllDay      bool      `json:"all_day"`
	Start       string    `json:"start"`
	End         string    `json:"end"`
	TimeZone    string    `json:"time_zone,omitempty"`
	Repeat      string    `json:"repeat"`
	RepeatUntil string    `json:"repeat_until"`
	Repository  string    `json:"repository"`
	Place       string    `json:"place"`
	Notes       string    `json:"notes"`
	CreatedBy   personRef `json:"created_by"`
	CanEdit     bool      `json:"can_edit"`
}

func (h *Handler) eventView(event restjobs.CalendarEvent, caller restserver.Principal) eventResponse {
	name := h.PersonName(event.CreatedBy)
	if name == event.CreatedBy {
		name = "Teammate"
	}
	return eventResponse{
		ID: event.ID, Revision: event.Revision, Title: event.Title, AllDay: event.AllDay, Start: event.Start, End: event.End, TimeZone: event.TimeZone,
		Repeat: event.Repeat, RepeatUntil: event.RepeatUntil, Repository: event.Repository, Place: event.Place, Notes: event.Notes,
		CreatedBy: personRef{ID: event.CreatedBy, Name: name}, CanEdit: event.CanEdit(caller.ID, caller.Role == "operator"),
	}
}

type eventBody struct {
	Title       string `json:"title"`
	AllDay      bool   `json:"all_day"`
	Start       string `json:"start"`
	End         string `json:"end"`
	TimeZone    string `json:"time_zone"`
	Repeat      string `json:"repeat"`
	RepeatUntil string `json:"repeat_until"`
	Repository  string `json:"repository"`
	Place       string `json:"place"`
	Notes       string `json:"notes"`
	Revision    int64  `json:"revision"`
}

func (b eventBody) input() restjobs.EventInput {
	return restjobs.EventInput{
		Title: b.Title, AllDay: b.AllDay, Start: b.Start, End: b.End, TimeZone: b.TimeZone, Repeat: b.Repeat, RepeatUntil: b.RepeatUntil,
		Repository: b.Repository, Place: b.Place, Notes: b.Notes,
	}
}

var eventFields = []string{"title", "all_day", "start", "end", "time_zone", "repeat", "repeat_until", "repository", "place", "notes"}

func (h *Handler) createEvent(c routeCall) {
	if !templateWriter(c.caller) {
		h.writeManagerError(c.w, restjobs.ErrNotFound)
		return
	}
	person := h.viewer(c.r, c.caller)
	events, ok := h.eventWriter(c.w, person)
	if !ok {
		return
	}
	keys := c.r.Header.Values("Idempotency-Key")
	if len(keys) > 1 {
		h.writeManagerError(c.w, restjobs.ErrInvalidInput)
		return
	}
	var body eventBody
	if !decodeStrictJSON(c.w, c.r, h.config.MaxRequestBodyBytes, eventFields, &body) {
		return
	}
	if body.Repository != "" && !person.CanStartIn(body.Repository) {
		h.writeManagerError(c.w, restjobs.ErrInvalidInput)
		return
	}
	event, replayed, err := events.Create(c.r.Header.Get("Idempotency-Key"), body.input())
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	writeJSON(c.w, status, h.eventView(event, c.caller))
}

func (h *Handler) serveEvent(c routeCall) {
	if c.r.Method == http.MethodGet {
		event, err := h.viewer(c.r, c.caller).Event(c.params["id"])
		if err != nil {
			h.writeManagerError(c.w, err)
			return
		}
		writeJSON(c.w, http.StatusOK, h.eventView(event, c.caller))
		return
	}
	events, event, ok := h.editableEvent(c)
	if !ok {
		return
	}
	if c.r.Method == http.MethodDelete {
		h.answerEventDelete(c, event, false, events.Delete)
		return
	}
	input, ok := h.eventInput(c, event)
	if !ok {
		return
	}
	saved, err := events.Update(event, input)
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, h.eventView(saved, c.caller))
}

// serveOccurrence changes or leaves out one day of a repeating event.
func (h *Handler) serveOccurrence(c routeCall) {
	events, event, ok := h.editableEvent(c)
	if !ok {
		return
	}
	day := c.params["date"]
	if c.r.Method == http.MethodDelete {
		h.answerEventDelete(c, event, true, func(event restjobs.CalendarEvent) error { return events.Skip(event, day) })
		return
	}
	input, ok := h.eventInput(c, event)
	if !ok {
		return
	}
	made, err := events.Replace(event, day, input)
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, h.eventView(made, c.caller))
}

// editableEvent reads the event of a change, or writes why the person may not change it. It does so before the body is
// read, so a hidden event always answers as a missing one does.
func (h *Handler) editableEvent(c routeCall) (eventChanges, restjobs.CalendarEvent, bool) {
	person := h.viewer(c.r, c.caller)
	events, ok := h.eventWriter(c.w, person)
	if !ok {
		return eventChanges{}, restjobs.CalendarEvent{}, false
	}
	event, err := person.Event(c.params["id"])
	if err == nil && !templateWriter(c.caller) {
		err = restjobs.ErrNotFound
	}
	if err == nil && !event.CanEdit(c.caller.ID, person.operator()) {
		err = restjobs.ErrEventForbidden
	}
	if err != nil {
		h.writeManagerError(c.w, err)
		return eventChanges{}, restjobs.CalendarEvent{}, false
	}
	return events, event, true
}

// eventInput reads the body of a change to event. The event may stay in a project that takes no work now.
func (h *Handler) eventInput(c routeCall, event restjobs.CalendarEvent) (restjobs.EventInput, bool) {
	var body eventBody
	if !decodeStrictJSON(c.w, c.r, h.config.MaxRequestBodyBytes, append(slices.Clone(eventFields), "revision"), &body) {
		return restjobs.EventInput{}, false
	}
	var err error
	switch {
	case body.Revision < 1:
		err = restjobs.EventInputError("Give the revision of the event you read.")
	case body.Revision != event.Revision:
		err = restjobs.ErrEventConflict
	case body.Repository != "" && body.Repository != event.Repository && !h.viewer(c.r, c.caller).CanStartIn(body.Repository):
		err = restjobs.ErrInvalidInput
	}
	if err != nil {
		h.writeManagerError(c.w, err)
	}
	return body.input(), err == nil
}

// answerEventDelete deletes with the revision of the query. Without one, and when it is not needed, it takes the event as
// it is now.
func (h *Handler) answerEventDelete(c routeCall, event restjobs.CalendarEvent, needed bool, remove func(restjobs.CalendarEvent) error) {
	query, err := url.ParseQuery(c.r.URL.RawQuery)
	values, given := query["revision"]
	switch {
	case err != nil || !bodyless(c.r) || len(values) > 1 || len(query) > len(values):
		err = restjobs.ErrInvalidInput
	case !given && needed:
		err = restjobs.EventInputError("Give the revision of the event you read.")
	case given:
		revision, parseErr := strconv.ParseInt(values[0], 10, 64)
		if parseErr != nil || revision < 1 {
			err = restjobs.EventInputError("Give the revision of the event you read.")
		} else if revision != event.Revision {
			err = restjobs.ErrEventConflict
		}
	}
	if err == nil {
		err = remove(event)
	}
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	c.w.WriteHeader(http.StatusNoContent)
}

// occurrenceResponse has instants for an event with clock times, and days for one that lasts all day.
type occurrenceResponse struct {
	Event      eventResponse `json:"event"`
	Occurrence string        `json:"occurrence"`
	StartAt    *time.Time    `json:"start_at,omitempty"`
	EndAt      *time.Time    `json:"end_at,omitempty"`
	Start      string        `json:"start,omitempty"`
	End        string        `json:"end,omitempty"`
}

// calendarRuns are the coming runs of one schedule. The calendar shows everyone who opens the project no more of it.
type calendarRuns struct {
	ScheduleID string                    `json:"schedule_id"`
	Title      string                    `json:"title"`
	Repository string                    `json:"repository"`
	Assignee   restjobs.ScheduleAssignee `json:"assignee"`
	At         []time.Time               `json:"at"`
	More       bool                      `json:"more"`
}

type calendarResponse struct {
	Events    []occurrenceResponse `json:"events"`
	Tickets   []any                `json:"tickets"`
	Runs      []calendarRuns       `json:"runs"`
	Truncated bool                 `json:"truncated"`
}

func (h *Handler) getCalendar(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 3 || len(query["from"]) != 1 || len(query["to"]) != 1 || len(query["time_zone"]) != 1 {
		h.writeManagerError(w, restjobs.ErrInvalidInput)
		return
	}
	window, err := restjobs.NewCalendarRange(query.Get("from"), query.Get("to"), query.Get("time_zone"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Give a range of 1 to "+strconv.Itoa(restjobs.MaxCalendarDays)+" days and a time zone by its name.")
		return
	}
	person := h.viewer(r, caller)
	occurrences, moreEvents, err := person.Occurrences(window)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	threads, moreThreads, err := person.DatedThreads(ctx, restjobs.ThreadDates{From: query.Get("from"), To: query.Get("to")}, maxCalendarThreads)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	schedules, err := person.ActiveSchedules()
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := calendarResponse{
		Events: make([]occurrenceResponse, 0, len(occurrences)), Tickets: h.calendarTickets(threads, person),
		Runs: comingRuns(schedules, window, h.now()), Truncated: moreEvents || moreThreads,
	}
	views := map[string]eventResponse{}
	for _, one := range occurrences {
		view, ok := views[one.Event.ID]
		if !ok {
			view = h.eventView(one.Event, caller)
			views[one.Event.ID] = view
		}
		row := occurrenceResponse{Event: view, Occurrence: one.Day}
		if one.Event.AllDay {
			row.Start, row.End = one.Day, one.EndDay
		} else {
			row.StartAt, row.EndAt = &one.StartAt, &one.EndAt
		}
		response.Events = append(response.Events, row)
	}
	writeJSON(w, http.StatusOK, response)
}

// calendarTickets are the rows of the board, each with its project. A teammate reads the tickets of others as in the listing of a project.
func (h *Handler) calendarTickets(threads []restjobs.ThreadSummary, person viewer) []any {
	rows := make([]any, 0, len(threads))
	for _, thread := range threads {
		if person.teammate && !restjobs.HoldsThread(person.caller.ID, thread.Submitter, thread.Owner) {
			rows = append(rows, h.projectTeammateThreadRow(thread, person.caller.ID))
			continue
		}
		row := h.projectDashboardThreadSummaries([]restjobs.ThreadSummary{thread}, person.caller.ID)[0]
		// The calendar filters by project, and an administrator can open the projects of the tickets of others.
		row.Project = thread.Repository
		rows = append(rows, row)
	}
	return rows
}

// comingRuns lists when the schedules run in the range from now on. A schedule with no run in it is left out.
func comingRuns(schedules []restjobs.Schedule, window restjobs.CalendarRange, now time.Time) []calendarRuns {
	runs := []calendarRuns{}
	after := window.From.Add(-time.Nanosecond)
	if now.After(after) {
		after = now
	}
	for _, schedule := range schedules {
		found := calendarRuns{ScheduleID: schedule.ID, Title: restjobs.TaskTitle(schedule.Task), Repository: schedule.Repository, Assignee: schedule.Assignee}
		for at := after; ; {
			next, err := restjobs.NextScheduleOccurrence(schedule.Cron, at)
			if err != nil || !next.Before(window.To) {
				break
			}
			if len(found.At) == maxCalendarRuns {
				found.More = true
				break
			}
			found.At = append(found.At, next)
			at = next
		}
		if len(found.At) > 0 {
			runs = append(runs, found)
		}
	}
	slices.SortStableFunc(runs, func(a, b calendarRuns) int {
		return cmp.Or(a.At[0].Compare(b.At[0]), cmp.Compare(a.ScheduleID, b.ScheduleID))
	})
	return runs
}
