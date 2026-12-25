package agentmcp

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
)

// maxListedNotes is how much of an event's notes a list gives.
const maxListedNotes = 200

// eventRow is an event as the API gives it. Its folder is called repository there.
type eventRow struct {
	ID          string `json:"id"`
	Revision    int64  `json:"revision"`
	Title       string `json:"title"`
	AllDay      bool   `json:"all_day"`
	Start       string `json:"start"`
	End         string `json:"end"`
	TimeZone    string `json:"time_zone"`
	Repeat      string `json:"repeat"`
	RepeatUntil string `json:"repeat_until"`
	Folder      string `json:"repository"`
	Place       string `json:"place"`
	Notes       string `json:"notes"`
	CreatedBy   struct {
		Name string `json:"name"`
	} `json:"created_by"`
	CanEdit bool `json:"can_edit"`
}

type eventView struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Start       string `json:"start"`
	End         string `json:"end"`
	TimeZone    string `json:"time_zone,omitempty"`
	Repeat      string `json:"repeat,omitempty"`
	RepeatUntil string `json:"repeat_until,omitempty"`
	Folder      string `json:"folder,omitempty"`
	Place       string `json:"place,omitempty"`
	Notes       string `json:"notes,omitempty"`
	CreatedBy   string `json:"created_by,omitempty"`
	CanEdit     bool   `json:"can_edit"`
	// Days are when it takes place in a list. An event that repeats has several.
	Days []string `json:"days,omitempty"`
}

func (row eventRow) view() eventView {
	return eventView{ID: row.ID, Title: row.Title, Start: row.Start, End: row.End, TimeZone: row.TimeZone, Repeat: row.Repeat, RepeatUntil: row.RepeatUntil,
		Folder: row.Folder, Place: row.Place, Notes: row.Notes, CreatedBy: row.CreatedBy.Name, CanEdit: row.CanEdit}
}

type listCalendar struct {
	From     string `json:"from" desc:"The first day, as YYYY-MM-DD."`
	To       string `json:"to" desc:"The day after the last day, at most 62 days after from."`
	TimeZone string `json:"time_zone,omitempty" desc:"The person's time zone, such as Europe/London. UTC when left out."`
}

func runListCalendar(ctx context.Context, factory Factory, arguments listCalendar) (any, error) {
	var calendar struct {
		Events []struct {
			Event eventRow `json:"event"`
			Day   string   `json:"occurrence"`
		} `json:"events"`
		Tickets []ticketRow `json:"tickets"`
		Runs    []struct {
			Title    string `json:"title"`
			Folder   string `json:"repository"`
			Assignee struct {
				Agent string `json:"agent"`
				Owner string `json:"owner"`
			} `json:"assignee"`
			At   []string `json:"at"`
			More bool     `json:"more"`
		} `json:"runs"`
		Truncated bool `json:"truncated"`
	}
	query := url.Values{"from": {arguments.From}, "to": {arguments.To}, "time_zone": {cmp.Or(arguments.TimeZone, "UTC")}}
	if err := get(ctx, factory, "/v1/calendar", query, &calendar); err != nil {
		return nil, err
	}
	type run struct {
		Title  string   `json:"title"`
		Folder string   `json:"folder"`
		For    string   `json:"for,omitempty"`
		At     []string `json:"at"`
		More   bool     `json:"more,omitempty"`
	}
	answer := struct {
		Events    []eventView  `json:"events"`
		Tickets   []ticketView `json:"tickets"`
		Runs      []run        `json:"scheduled_runs"`
		Truncated bool         `json:"truncated,omitempty"`
	}{[]eventView{}, []ticketView{}, []run{}, calendar.Truncated}
	for _, one := range calendar.Events {
		at := slices.IndexFunc(answer.Events, func(event eventView) bool { return event.ID == one.Event.ID })
		if at < 0 {
			view := one.Event.view()
			view.Notes = shorten(view.Notes, maxListedNotes)
			at, answer.Events = len(answer.Events), append(answer.Events, view)
		}
		answer.Events[at].Days = append(answer.Events[at].Days, one.Day)
	}
	for _, ticket := range calendar.Tickets {
		answer.Tickets = append(answer.Tickets, ticket.view())
	}
	for _, schedule := range calendar.Runs {
		answer.Runs = append(answer.Runs, run{schedule.Title, schedule.Folder, cmp.Or(schedule.Assignee.Agent, schedule.Assignee.Owner), schedule.At, schedule.More})
	}
	return answer, nil
}

type createEvent struct {
	Title       string `json:"title" desc:"What it is, in a few words."`
	Start       string `json:"start" desc:"When it starts: YYYY-MM-DD for a whole day, or YYYY-MM-DDTHH:MM on the clock in time_zone."`
	End         string `json:"end" desc:"When it ends, in the same form. The last day for whole days."`
	TimeZone    string `json:"time_zone,omitempty" desc:"The time zone of the clock times, such as Europe/London. Left out for whole days."`
	Repeat      string `json:"repeat,omitempty" enum:"day,weekday,week,month,year" desc:"How often it takes place again."`
	RepeatUntil string `json:"repeat_until,omitempty" desc:"The last day it may start again, as YYYY-MM-DD."`
	Folder      string `json:"folder,omitempty" desc:"The folder it belongs to, by its name from list_projects. Only people who can open the folder see the event. Everyone sees it when left out."`
	Place       string `json:"place,omitempty" desc:"Where it is."`
	Notes       string `json:"notes,omitempty" desc:"More about it."`
}

func runCreateEvent(ctx context.Context, factory Factory, arguments createEvent) (any, error) {
	return factory.saveEvent(ctx, http.MethodPost, "/v1/events", eventRow{
		Title: arguments.Title, Start: arguments.Start, End: arguments.End, TimeZone: arguments.TimeZone, Repeat: arguments.Repeat, RepeatUntil: arguments.RepeatUntil,
		Folder: arguments.Folder, Place: arguments.Place, Notes: arguments.Notes,
	})
}

type updateEvent struct {
	ID          string  `json:"id" desc:"The event's id from list_calendar."`
	Title       *string `json:"title,omitempty" desc:"Its new title."`
	Start       *string `json:"start,omitempty" desc:"When it starts, as in create_event. Of an event that repeats, the first time."`
	End         *string `json:"end,omitempty" desc:"When it ends, as in create_event."`
	TimeZone    *string `json:"time_zone,omitempty" desc:"The time zone of the clock times."`
	Repeat      *string `json:"repeat,omitempty" desc:"day, weekday, week, month or year. Empty for an event that takes place once."`
	RepeatUntil *string `json:"repeat_until,omitempty" desc:"The last day it may start again, as YYYY-MM-DD. Empty for no end."`
	Folder      *string `json:"folder,omitempty" desc:"The folder it belongs to. Empty shows it to everyone."`
	Place       *string `json:"place,omitempty" desc:"Where it is."`
	Notes       *string `json:"notes,omitempty" desc:"More about it."`
}

func runUpdateEvent(ctx context.Context, factory Factory, arguments updateEvent) (any, error) {
	id, err := segment("an event id", arguments.ID)
	if err != nil {
		return nil, err
	}
	if arguments == (updateEvent{ID: arguments.ID}) {
		return nil, refuse("Say what to change.")
	}
	var event eventRow
	if err := get(ctx, factory, "/v1/events/"+id, nil, &event); err != nil {
		return nil, err
	}
	// Whole days have no time zone, and an event that takes place once has no last day to repeat.
	if arguments.Start != nil && wholeDay(*arguments.Start) {
		event.TimeZone = ""
	}
	if arguments.Repeat != nil && *arguments.Repeat == "" {
		event.RepeatUntil = ""
	}
	for field, value := range map[*string]*string{
		&event.Title: arguments.Title, &event.Start: arguments.Start, &event.End: arguments.End, &event.TimeZone: arguments.TimeZone, &event.Repeat: arguments.Repeat,
		&event.RepeatUntil: arguments.RepeatUntil, &event.Folder: arguments.Folder, &event.Place: arguments.Place, &event.Notes: arguments.Notes,
	} {
		if value != nil {
			*field = *value
		}
	}
	return factory.saveEvent(ctx, http.MethodPut, "/v1/events/"+id, event)
}

func wholeDay(start string) bool { return len(start) == len("2006-01-02") }

// saveEvent sends the whole event. One that is read first is sent with its revision, so a change of somebody else in
// between is not undone.
func (f Factory) saveEvent(ctx context.Context, method, path string, event eventRow) (any, error) {
	body := map[string]any{
		"title": event.Title, "all_day": wholeDay(event.Start), "start": event.Start, "end": event.End, "time_zone": event.TimeZone, "repeat": event.Repeat,
		"repeat_until": event.RepeatUntil, "repository": event.Folder, "place": event.Place, "notes": event.Notes,
	}
	if event.Revision > 0 {
		body["revision"] = event.Revision
	}
	var saved eventRow
	if err := send(ctx, f, method, path, body, &saved); err != nil {
		return nil, err
	}
	return saved.view(), nil
}

type deleteEvent struct {
	ID string `json:"id" desc:"The event's id from list_calendar."`
}

func runDeleteEvent(ctx context.Context, factory Factory, arguments deleteEvent) (any, error) {
	id, err := segment("an event id", arguments.ID)
	if err != nil {
		return nil, err
	}
	if err := factory.request(ctx, http.MethodDelete, "/v1/events/"+id, nil, nil, nil); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "deleted": true}, nil
}
