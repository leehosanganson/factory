package agentmcp

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
)

// maxListedTask is how much of a schedule's task a list gives.
const maxListedTask = 200

// scheduleRow is a schedule as the API gives it. Its folder is called repository there.
type scheduleRow struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Status   string `json:"status"`
	Cron     string `json:"cron"`
	TimeZone string `json:"time_zone"`
	Folder   string `json:"repository"`
	Task     string `json:"task"`
	Assignee struct {
		Kind  string `json:"kind"`
		Agent string `json:"agent"`
		Owner string `json:"owner"`
	} `json:"assignee"`
	NeedsAssignee bool   `json:"needs_assignee"`
	Owner         string `json:"owner"`
	PauseReason   string `json:"pause_reason"`
	NextRunAt     string `json:"next_run_at"`
	OpenTicketID  string `json:"open_thread_id"`
}

type scheduleView struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Cron          string `json:"cron"`
	TimeZone      string `json:"time_zone"`
	NextRunAt     string `json:"next_run_at,omitempty"`
	Folder        string `json:"folder"`
	Task          string `json:"task"`
	Agent         string `json:"agent,omitempty"`
	AssigneeID    string `json:"assignee_id,omitempty"`
	NeedsAssignee bool   `json:"needs_assignee,omitempty"`
	CreatedByID   string `json:"created_by_id"`
	PauseReason   string `json:"pause_reason,omitempty"`
	OpenTicketID  string `json:"open_ticket_id,omitempty"`
}

func (row scheduleRow) view() scheduleView {
	view := scheduleView{ID: row.ID, Status: row.Status, Cron: row.Cron, TimeZone: row.TimeZone, NextRunAt: row.NextRunAt, Folder: row.Folder, Task: row.Task,
		Agent: row.Assignee.Agent, AssigneeID: row.Assignee.Owner, NeedsAssignee: row.NeedsAssignee, CreatedByID: row.Owner, PauseReason: row.PauseReason, OpenTicketID: row.OpenTicketID}
	if row.Assignee.Kind == "automatic" {
		view.Agent = "automatic"
	}
	return view
}

// schedules refuses with a reason what the API answers with not found: it keeps schedules for the admin.
func (f Factory) schedules() error {
	if !f.Admin {
		return refuse("Only the admin can see and change schedules, and the person you act for is not the admin. list_calendar shows the coming runs.")
	}
	return nil
}

// schedule reads a schedule. path is where the API keeps it.
func (f Factory) schedule(ctx context.Context, id string) (row scheduleRow, path string, err error) {
	if id, err = segment("a schedule id", id); err != nil {
		return row, "", err
	}
	if err = f.schedules(); err != nil {
		return row, "", err
	}
	path = "/v1/schedules/" + id
	return row, path, get(ctx, f, path, nil, &row)
}

type listSchedules struct{}

func runListSchedules(ctx context.Context, factory Factory, _ listSchedules) (any, error) {
	if err := factory.schedules(); err != nil {
		return nil, err
	}
	var list struct {
		Schedules []scheduleRow `json:"schedules"`
	}
	if err := get(ctx, factory, "/v1/schedules", nil, &list); err != nil {
		return nil, err
	}
	views := []scheduleView{}
	for _, row := range list.Schedules {
		if row.Status == "removed" {
			continue
		}
		view := row.view()
		view.Task = shorten(view.Task, maxListedTask)
		views = append(views, view)
	}
	return map[string]any{"schedules": views}, nil
}

type getSchedule struct {
	ID string `json:"id" desc:"The schedule's id from list_schedules."`
}

func runGetSchedule(ctx context.Context, factory Factory, arguments getSchedule) (any, error) {
	schedule, path, err := factory.schedule(ctx, arguments.ID)
	if err != nil {
		return nil, err
	}
	var list struct {
		Runs []scheduleRunRow `json:"runs"`
	}
	if err := get(ctx, factory, path+"/runs", url.Values{"limit": {"5"}}, &list); err != nil {
		return nil, err
	}
	answer := struct {
		scheduleView
		Runs []scheduleRunView `json:"last_runs"`
	}{schedule.view(), []scheduleRunView{}}
	for _, run := range list.Runs {
		answer.Runs = append(answer.Runs, scheduleRunView(run))
	}
	return answer, nil
}

type scheduleRunRow struct {
	At       string `json:"occurrence_at"`
	Status   string `json:"status"`
	TicketID string `json:"thread_id"`
	Waiting  string `json:"waiting"`
}

// scheduleRunView is a run and its ticket. The status is ticket when the work is a person's. A run from before agents' runs
// had tickets has no ticket_id.
type scheduleRunView struct {
	At       string `json:"at"`
	Status   string `json:"status"`
	TicketID string `json:"ticket_id,omitempty"`
	Waiting  string `json:"waiting,omitempty"`
}

type createSchedule struct {
	Folder   string `json:"folder" desc:"The folder the work is in, by its name from list_projects."`
	Task     string `json:"task" desc:"What the agent does each time. It reads only this, so say everything it needs."`
	Cron     string `json:"cron" desc:"When it runs, as five cron fields on the clock in time_zone: minute, hour, day of month, month, day of week. 30 8 * * 1-5 is every weekday at 08:30."`
	TimeZone string `json:"time_zone" desc:"The person's time zone, such as Europe/London. Ask them when you do not know it."`
	Agent    string `json:"agent,omitempty" desc:"The agent that does the work: a name from list_projects. Give this or assignee."`
	Assignee string `json:"assignee,omitempty" desc:"The person who does the work: an id or a name from list_people, or me. Each time makes a ticket for them and starts no agent."`
}

func runCreateSchedule(ctx context.Context, factory Factory, arguments createSchedule) (any, error) {
	if err := factory.schedules(); err != nil {
		return nil, err
	}
	body := map[string]any{"repository": arguments.Folder, "task": arguments.Task, "cron": arguments.Cron, "time_zone": arguments.TimeZone}
	if arguments.Agent == "" && arguments.Assignee == "" {
		return nil, refuse("Say who does the work: an agent or an assignee.")
	}
	if err := factory.addScheduleAssignee(ctx, body, arguments.Agent, arguments.Assignee); err != nil {
		return nil, err
	}
	var created struct {
		Schedule scheduleRow `json:"schedule"`
	}
	if err := send(ctx, factory, http.MethodPost, "/v1/schedules", body, &created); err != nil {
		return nil, err
	}
	return created.Schedule.view(), nil
}

// addScheduleAssignee says who does the work, when that is given. The API keeps who did it before when it is not.
func (f Factory) addScheduleAssignee(ctx context.Context, body map[string]any, agent, person string) error {
	switch {
	case agent != "" && person != "":
		return refuse("Give an agent or an assignee, not both.")
	case person != "":
		owner, err := f.personID(ctx, person)
		if err != nil {
			return err
		}
		body["assignee"] = map[string]string{"kind": "person", "owner": owner}
	case agent == "automatic":
		return refuse("A schedule belongs to one teammate. Name the agent or the person.")
	case agent != "":
		if err := f.checkAgent(agent); err != nil {
			return err
		}
		body["assignee"] = map[string]string{"kind": "agent", "agent": agent}
	}
	return nil
}

type updateSchedule struct {
	ID       string `json:"id" desc:"The schedule's id from list_schedules."`
	Paused   *bool  `json:"paused,omitempty" desc:"true stops the planned runs until it is resumed. false starts them again from the next planned time."`
	Folder   string `json:"folder,omitempty" desc:"The folder the work is in."`
	Task     string `json:"task,omitempty" desc:"What the agent does each time. It replaces the whole task."`
	Cron     string `json:"cron,omitempty" desc:"When it runs, as in create_schedule."`
	TimeZone string `json:"time_zone,omitempty" desc:"The time zone of cron."`
	Agent    string `json:"agent,omitempty" desc:"The agent that does the work from now on, as in create_schedule."`
	Assignee string `json:"assignee,omitempty" desc:"The person who gets a ticket each time from now on, as in create_schedule."`
}

func runUpdateSchedule(ctx context.Context, factory Factory, arguments updateSchedule) (any, error) {
	paused := arguments.Paused
	arguments.Paused = nil
	edits := arguments != updateSchedule{ID: arguments.ID}
	if !edits && paused == nil {
		return nil, refuse("Say what to change.")
	}
	schedule, path, err := factory.schedule(ctx, arguments.ID)
	if err != nil {
		return nil, err
	}
	// The API takes an edit as a whole, so what is not given goes back as it was read.
	edit := map[string]any{"action": "edit", "repository": cmp.Or(arguments.Folder, schedule.Folder), "task": cmp.Or(arguments.Task, schedule.Task), "cron": cmp.Or(arguments.Cron, schedule.Cron), "time_zone": cmp.Or(arguments.TimeZone, schedule.TimeZone)}
	if err := factory.addScheduleAssignee(ctx, edit, arguments.Agent, arguments.Assignee); err != nil {
		return nil, err
	}
	// Each change is sent with the revision it starts from, so a change of somebody else in between is not undone.
	change := func(body map[string]any) error {
		var saved scheduleRow
		if err := factory.requestAt(ctx, http.MethodPatch, path, nil, body, schedule.Revision, &saved); err != nil {
			return err
		}
		schedule = saved
		return nil
	}
	// It is paused before the edit and resumed after it, so no run starts with half of the changes.
	pauses := paused != nil && *paused && schedule.Status != "paused"
	if pauses {
		if err := change(map[string]any{"action": "pause"}); err != nil {
			return nil, err
		}
	}
	if edits {
		if err := change(edit); err != nil {
			if pauses {
				return nil, refuse("The schedule is paused now, but the other changes were not saved. %v", err)
			}
			return nil, err
		}
	}
	if paused != nil && !*paused && schedule.Status != "active" {
		if err := change(map[string]any{"action": "resume"}); err != nil {
			if edits {
				return nil, refuse("The other changes were saved, but the schedule is still paused. %v", err)
			}
			return nil, err
		}
	}
	return schedule.view(), nil
}

type deleteSchedule struct {
	ID string `json:"id" desc:"The schedule's id from list_schedules."`
}

func runDeleteSchedule(ctx context.Context, factory Factory, arguments deleteSchedule) (any, error) {
	schedule, path, err := factory.schedule(ctx, arguments.ID)
	if err != nil {
		return nil, err
	}
	if err := factory.requestAt(ctx, http.MethodDelete, path, nil, nil, schedule.Revision, nil); err != nil {
		return nil, err
	}
	return map[string]any{"id": schedule.ID, "deleted": true}, nil
}

type runSchedule struct {
	ID string `json:"id" desc:"The schedule's id from list_schedules."`
}

func runRunSchedule(ctx context.Context, factory Factory, arguments runSchedule) (any, error) {
	id, err := segment("a schedule id", arguments.ID)
	if err != nil {
		return nil, err
	}
	if err := factory.schedules(); err != nil {
		return nil, err
	}
	var run scheduleRunRow
	if err := factory.request(ctx, http.MethodPost, "/v1/schedules/"+id+"/run", nil, nil, &run); err != nil {
		return nil, err
	}
	return scheduleRunView(run), nil
}
