package agentmcp

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	listPageSize     = 100
	maxListPages     = 10
	defaultTickets   = 50
	maxTicketText    = 8000
	maxCommentText   = 2000
	maxThreadText    = 24000
	maxCommentPages  = 20
	ticketStatesEnum = "todo,queued,working,needs_you,review,done,failed,stopped"
)

type ticketWait struct {
	BlockedCount   int    `json:"blocked_count,omitempty"`
	BlockedByTitle string `json:"blocked_by_title,omitempty"`
	StartPending   bool   `json:"start_pending,omitempty"`
	StartReason    string `json:"start_reason,omitempty"`
}

// ticketRow is what the API says about a ticket in a list, and what the agent reads.
type ticketRow struct {
	ticketWait
	Backlog       bool         `json:"backlog"`
	ID            string       `json:"id"`
	Title         string       `json:"title"`
	State         string       `json:"state"`
	Project       string       `json:"project,omitempty"`
	Owner         string       `json:"owner,omitempty"`
	OwnerName     string       `json:"owner_name,omitempty"`
	AssignedAgent string       `json:"assigned_agent,omitempty"`
	Agent         string       `json:"agent,omitempty"`
	Priority      string       `json:"priority,omitempty"`
	DueDate       string       `json:"due_date,omitempty"`
	StartedAt     string       `json:"started_at,omitempty"`
	StartDate     string       `json:"start_date,omitempty"`
	Labels        []string     `json:"labels,omitempty"`
	Question      string       `json:"question,omitempty"`
	FailureReason string       `json:"failure_reason,omitempty"`
	PullRequest   *pullRequest `json:"pull_request,omitempty"`
	Check         string       `json:"check,omitempty"`
	UpdatedAt     string       `json:"updated_at"`
	Task          string       `json:"task,omitempty"`
}

type pullRequest struct {
	URL    string `json:"url"`
	Number int    `json:"number,omitempty"`
}

type ticketView struct {
	ticketWait
	Backlog       bool     `json:"backlog,omitempty"`
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	State         string   `json:"state"`
	Folder        string   `json:"folder,omitempty"`
	Assignee      string   `json:"assignee,omitempty"`
	AssigneeID    string   `json:"assignee_id,omitempty"`
	Agent         string   `json:"agent,omitempty"`
	Priority      string   `json:"priority,omitempty"`
	DueDate       string   `json:"due_date,omitempty"`
	StartedAt     string   `json:"started_at,omitempty"`
	StartDate     string   `json:"start_date,omitempty"`
	Labels        []string `json:"labels,omitempty"`
	Question      string   `json:"question,omitempty"`
	FailureReason string   `json:"failure_reason,omitempty"`
	PullRequest   string   `json:"pull_request,omitempty"`
	Check         string   `json:"check,omitempty"`
	UpdatedAt     string   `json:"updated_at"`
}

func (row ticketRow) view() ticketView {
	view := ticketView{
		ticketWait: row.ticketWait,
		ID:         row.ID, Title: row.Title, State: row.State, Folder: row.Project, Assignee: cmp.Or(row.OwnerName, row.Owner), AssigneeID: row.Owner,
		Agent: cmp.Or(row.AssignedAgent, row.Agent), Backlog: row.Backlog, Priority: row.Priority, DueDate: row.DueDate, StartedAt: row.StartedAt, StartDate: row.StartDate, Labels: row.Labels, Question: row.Question,
		FailureReason: row.FailureReason, Check: row.Check, UpdatedAt: row.UpdatedAt,
	}
	if row.PullRequest != nil {
		view.PullRequest = row.PullRequest.URL
	}
	return view
}

type listTickets struct {
	State    string `json:"state,omitempty" enum:"todo,queued,working,needs_you,review,done,failed,stopped" desc:"Only tickets in this state. needs_you waits for a person's answer or help; review has a result that waits for a person."`
	Folder   string `json:"folder,omitempty" desc:"Only tickets of this folder, by its name from list_projects."`
	Project  string `json:"project_id,omitempty" desc:"Only tickets of the folders of this project, by its id from list_projects."`
	Assignee string `json:"assignee,omitempty" desc:"Only tickets of this person: an id or a name from list_people, or me."`
	Limit    int    `json:"limit,omitempty" desc:"The most tickets to return, 1 to 100. 50 when left out."`
	Cursor   string `json:"cursor,omitempty" desc:"The next_cursor of an earlier answer, to go on from there with the same filters."`
}

// place is where a list goes on. Skip counts the rows of that page that were already looked at.
type place struct {
	Cursor   string `json:"c,omitempty"`
	Before   uint64 `json:"b,omitempty"`
	Snapshot uint64 `json:"s,omitempty"`
	Skip     int    `json:"k,omitempty"`
}

func (p place) encode() string { return base64.RawURLEncoding.EncodeToString(encode(p)) }

func readPlace(cursor string) (place, error) {
	var at place
	if cursor == "" {
		return at, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || json.Unmarshal(raw, &at) != nil || at.Skip < 0 {
		return at, refuse("The cursor is not from an earlier answer.")
	}
	return at, nil
}

// ticketPage reads one page of every ticket the person can see, and where the next one begins.
func (f Factory) ticketPage(ctx context.Context, at place) (rows []ticketRow, next *place, err error) {
	query := url.Values{"limit": {strconv.Itoa(listPageSize)}}
	switch {
	case !f.Admin:
		query.Set("scope", "project")
		if at.Cursor != "" {
			query.Set("cursor", at.Cursor)
		}
	case at.Before > 0:
		query.Set("before_sequence", strconv.FormatUint(at.Before, 10))
		query.Set("snapshot_sequence", strconv.FormatUint(at.Snapshot, 10))
	}
	var page struct {
		Threads  []ticketRow `json:"threads"`
		HasMore  bool        `json:"has_more"`
		Cursor   string      `json:"next_cursor"`
		Before   uint64      `json:"next_sequence"`
		Snapshot uint64      `json:"snapshot_sequence"`
	}
	if err := get(ctx, f, "/v1/threads", query, &page); err != nil {
		return nil, nil, err
	}
	if page.HasMore {
		next = &place{Cursor: page.Cursor}
		if f.Admin {
			next = &place{Before: page.Before, Snapshot: page.Snapshot}
		}
	}
	return page.Threads, next, nil
}

func runListTickets(ctx context.Context, factory Factory, arguments listTickets) (any, error) {
	limit := cmp.Or(arguments.Limit, defaultTickets)
	if limit < 1 || limit > 100 {
		return nil, refuse("The limit is 1 to 100.")
	}
	if arguments.State != "" && !slices.Contains(strings.Split(ticketStatesEnum, ","), arguments.State) {
		return nil, refuse("The state is one of %s.", ticketStatesEnum)
	}
	at, err := readPlace(arguments.Cursor)
	if err != nil {
		return nil, err
	}
	var folders []string
	if arguments.Project != "" {
		project, err := factory.project(ctx, arguments.Project)
		if err != nil {
			return nil, err
		}
		folders = project.Folders
	}
	assignee := ""
	if arguments.Assignee != "" {
		if assignee, err = factory.personID(ctx, arguments.Assignee); err != nil {
			return nil, err
		}
	}
	answer := struct {
		Tickets []ticketView `json:"tickets"`
		Next    string       `json:"next_cursor,omitempty"`
	}{Tickets: []ticketView{}}
	for range maxListPages {
		rows, next, err := factory.ticketPage(ctx, at)
		if err != nil {
			return nil, err
		}
		for i := at.Skip; i < len(rows); i++ {
			row := rows[i]
			if arguments.State != "" && row.State != arguments.State || arguments.Folder != "" && row.Project != arguments.Folder ||
				arguments.Project != "" && !slices.Contains(folders, row.Project) || assignee != "" && row.Owner != assignee {
				continue
			}
			if len(answer.Tickets) == limit {
				at.Skip = i
				answer.Next = at.encode()
				return answer, nil
			}
			answer.Tickets = append(answer.Tickets, row.view())
		}
		if next == nil {
			return answer, nil
		}
		at = *next
	}
	answer.Next = at.encode()
	return answer, nil
}

type getTicket struct {
	ID string `json:"id" desc:"The ticket's id."`
}

// ticketRun is one run of an agent on a ticket. The API shows a person's own runs in full and others' in short.
type ticketRun struct {
	ID            string       `json:"id"`
	Status        string       `json:"status"`
	AgentName     string       `json:"agent_name"`
	FailureReason string       `json:"failure_reason"`
	Question      string       `json:"awaiting_answer"`
	Reply         string       `json:"reply"`
	PullRequest   *pullRequest `json:"pull_request"`
	Changes       []struct {
		Path    string `json:"path"`
		Added   int    `json:"added"`
		Deleted int    `json:"deleted"`
	} `json:"changes"`
}

func (run ticketRun) underWay() bool { return run.Status == "queued" || run.Status == "running" }

type criterion struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Checked   bool   `json:"checked"`
	CheckedBy *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	} `json:"checked_by,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
	Revision  int64  `json:"revision"`
}

type ticketDetail struct {
	Criteria []criterion `json:"criteria"`
	Thread   ticketRow   `json:"thread"`
	Jobs     []ticketRun `json:"jobs"`
	Goal     *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"goal"`
}

type commentView struct {
	Kind string `json:"kind"`
	By   string `json:"by,omitempty"`
	Text string `json:"text"`
	At   string `json:"at"`
}

func (f Factory) ticket(ctx context.Context, id string) (ticketDetail, error) {
	var detail ticketDetail
	id, err := segment("a ticket id", id)
	if err != nil {
		return detail, err
	}
	return detail, get(ctx, f, "/v1/threads/"+id, nil, &detail)
}

func runGetTicket(ctx context.Context, factory Factory, arguments getTicket) (any, error) {
	detail, err := factory.ticket(ctx, arguments.ID)
	if err != nil {
		return nil, err
	}
	type changedFile struct {
		Path    string `json:"path"`
		Added   int    `json:"added"`
		Deleted int    `json:"deleted"`
	}
	type runView struct {
		Status        string        `json:"status"`
		Agent         string        `json:"agent,omitempty"`
		FailureReason string        `json:"failure_reason,omitempty"`
		Question      string        `json:"question,omitempty"`
		Reply         string        `json:"reply,omitempty"`
		PullRequest   string        `json:"pull_request,omitempty"`
		Changes       []changedFile `json:"changed_files,omitempty"`
	}
	answer := struct {
		ticketView
		Link     string        `json:"link"`
		Text     string        `json:"text,omitempty"`
		Criteria []criterion   `json:"criteria,omitempty"`
		Goal     any           `json:"goal,omitempty"`
		Runs     int           `json:"runs"`
		Last     *runView      `json:"last_run,omitempty"`
		Omitted  int           `json:"earlier_comments_left_out,omitempty"`
		Comments []commentView `json:"comments"`
	}{ticketView: detail.Thread.view(), Link: factory.link("request", detail.Thread.ID), Text: shorten(detail.Thread.Task, maxTicketText), Runs: len(detail.Jobs)}
	answer.Criteria = detail.Criteria
	if detail.Goal != nil {
		answer.Goal = detail.Goal
	}
	if count := len(detail.Jobs); count > 0 {
		run := detail.Jobs[count-1]
		last := runView{Status: run.Status, Agent: run.AgentName, FailureReason: run.FailureReason, Question: run.Question, Reply: shorten(run.Reply, maxTicketText)}
		if run.PullRequest != nil {
			last.PullRequest = run.PullRequest.URL
		}
		for _, file := range run.Changes[:min(len(run.Changes), 50)] {
			last.Changes = append(last.Changes, changedFile{file.Path, file.Added, file.Deleted})
		}
		answer.Last = &last
	}
	answer.Comments, answer.Omitted, err = factory.comments(ctx, detail.Thread.ID)
	return answer, err
}

// comments reads what people and agents wrote on the ticket, oldest first. When it is too much, the oldest are left out.
func (f Factory) comments(ctx context.Context, id string) (comments []commentView, omitted int, err error) {
	comments, after := []commentView{}, ""
	for range maxCommentPages {
		query := url.Values{"limit": {"100"}}
		if after != "" {
			query.Set("after", after)
		}
		var page struct {
			Entries []struct {
				Kind       string `json:"kind"`
				Author     string `json:"author"`
				AuthorName string `json:"author_name"`
				Via        string `json:"via"`
				Body       string `json:"body"`
				CreatedAt  string `json:"created_at"`
			} `json:"entries"`
			HasMore bool   `json:"has_more"`
			Next    string `json:"next_cursor"`
		}
		if err := get(ctx, f, "/v1/threads/"+id+"/entries", query, &page); err != nil {
			return nil, 0, err
		}
		for _, entry := range page.Entries {
			by := cmp.Or(entry.AuthorName, entry.Author)
			if entry.Via != "" {
				by = entry.Via + ", for " + by
			}
			comments = append(comments, commentView{Kind: entry.Kind, By: by, Text: shorten(entry.Body, maxCommentText), At: entry.CreatedAt})
		}
		if !page.HasMore || page.Next == "" {
			break
		}
		after = page.Next
	}
	size := 0
	for i := len(comments) - 1; i >= 0; i-- {
		if size += len(comments[i].Text) + 100; size > maxThreadText {
			return comments[i+1:], i + 1, nil
		}
	}
	return comments, 0, nil
}

type addCriterion struct {
	ID   string `json:"id" desc:"The ticket's id."`
	Text string `json:"text" desc:"One line of 1 to 500 characters."`
}

func runAddCriterion(ctx context.Context, factory Factory, arguments addCriterion) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	var line criterion
	err = send(ctx, factory, http.MethodPost, "/v1/threads/"+id+"/criteria", map[string]any{"text": arguments.Text}, &line)
	if hasStatus(err, http.StatusBadRequest) {
		return nil, refuse("The line was not added. It must be one line of 1 to 500 characters, and a ticket holds up to 30 lines.")
	}
	return line, err
}

type setCriterionChecked struct {
	ID          string `json:"id" desc:"The ticket's id."`
	CriterionID string `json:"criterion_id" desc:"The line's id from get_ticket."`
	Revision    int    `json:"revision" desc:"The line's revision from get_ticket."`
	Checked     *bool  `json:"checked" desc:"True to tick the line, false to untick it."`
}

func runSetCriterionChecked(ctx context.Context, factory Factory, arguments setCriterionChecked) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	cid, err := segment("a criterion id", arguments.CriterionID)
	if err != nil {
		return nil, err
	}
	if arguments.Revision < 1 {
		return nil, refuse("Use the line's revision from get_ticket.")
	}
	var line criterion
	path := "/v1/threads/" + id + "/criteria/" + cid
	err = factory.requestAt(ctx, http.MethodPut, path, nil, map[string]any{"checked": *arguments.Checked}, int64(arguments.Revision), &line)
	return line, err
}

type createTicket struct {
	NoPublish bool     `json:"no_publish,omitempty" desc:"With start_agent, return an answer and files without publishing code."`
	Criteria  []string `json:"criteria,omitempty" desc:"Up to 30 success criteria, each one line of 1 to 500 characters."`
	Folder    string   `json:"folder" desc:"The folder the ticket belongs to, by its name from list_projects."`
	Text      string   `json:"text" desc:"What is to be done. The first line is the title. Write what an agent or a person needs to do it."`
	Assignee  string   `json:"assignee,omitempty" desc:"The person it is for: an id or a name from list_people, or me."`
	Agent     string   `json:"start_agent,omitempty" desc:"Name from list_projects or automatic. Starts work even if backlog is true. Omit to leave unstarted."`
	Backlog   bool     `json:"backlog,omitempty" desc:"Keep in Backlog."`
	Priority  string   `json:"priority,omitempty" enum:"urgent,high,medium,low" desc:"How urgent it is."`
	Start     string   `json:"start_date,omitempty" desc:"The day it starts, as YYYY-MM-DD. Not after the day it is due."`
	DueDate   string   `json:"due_date,omitempty" desc:"The day it is due, as YYYY-MM-DD."`
	Labels    []string `json:"labels,omitempty" desc:"At most 5 labels of at most 24 characters."`
	Goal      string   `json:"goal_id,omitempty" desc:"A goal of the same folder, by its id from list_goals."`
	Ticket    string   `json:"ticket,omitempty" desc:"The ticket this is for, by its asset ID, such as A-24. The new asset appears under Changed. Links in ticket text appear under Mentioned."`
}

type savedTicket struct {
	ID   string `json:"id"`
	Link string `json:"link"`
	// Problems are the parts that Factory refused. The rest was saved.
	Problems []string `json:"not_saved,omitempty"`
}

func runCreateTicket(ctx context.Context, factory Factory, arguments createTicket) (any, error) {
	if arguments.NoPublish && arguments.Agent == "" {
		return nil, refuse("Set start_agent with no_publish.")
	}
	body := map[string]any{"repository": arguments.Folder, "task": arguments.Text, "start": false}
	if arguments.Backlog {
		body["backlog"] = true
	}
	if len(arguments.Criteria) > 0 {
		body["criteria"] = arguments.Criteria
	}
	if arguments.Assignee != "" {
		owner, err := factory.personID(ctx, arguments.Assignee)
		if err != nil {
			return nil, err
		}
		body["owner"] = owner
	}
	if arguments.Agent != "" {
		if err := factory.checkAgent(arguments.Agent, "automatic"); err != nil {
			return nil, err
		}
	}
	link, err := factory.ticketFor(ctx, arguments.Ticket)
	if err != nil {
		return nil, err
	}
	var created struct {
		Thread struct {
			ID      string `json:"id"`
			AssetID string `json:"asset_id"`
		} `json:"thread"`
	}
	if err := send(ctx, factory, http.MethodPost, "/v1/threads", body, &created); err != nil {
		if hasStatus(err, http.StatusBadRequest) && hasCode(err, "invalid_request") {
			return nil, refuse("The ticket was not made. Check that list_projects names the folder %q, and that the text and any success criteria are not empty or too long.", shorten(arguments.Folder, 80))
		}
		return nil, err
	}
	settings := []ticketSetting{}
	if arguments.Priority != "" {
		settings = append(settings, ticketSetting{"priority", "priority", arguments.Priority})
	}
	switch {
	case arguments.Start != "":
		settings = append(settings, ticketDates(arguments.DueDate, &arguments.Start))
	case arguments.DueDate != "":
		settings = append(settings, ticketDates(arguments.DueDate, nil))
	}
	if len(arguments.Labels) > 0 {
		settings = append(settings, ticketSetting{"labels", "labels", arguments.Labels})
	}
	if arguments.Goal != "" {
		settings = append(settings, ticketSetting{"goal", "goal_id", arguments.Goal})
	}
	if arguments.Agent != "" {
		settings = append(settings, agentSetting(arguments.Agent, arguments.NoPublish))
	}
	answer := savedTicket{ID: created.Thread.ID, Link: factory.link("request", created.Thread.ID)}
	if link != nil && link(ctx, created.Thread.AssetID) != nil {
		answer.Problems = []string{notLinked}
	}
	answer.Problems = append(answer.Problems, factory.saveSettings(ctx, created.Thread.ID, settings)...)
	return answer, nil
}

// ticketSetting is one field to save, or several in one request when value is a map of them.
func agentSetting(agent string, noPublish bool) ticketSetting {
	body := map[string]any{"agent": agent}
	if noPublish {
		body["no_publish"] = true
	}
	return ticketSetting{"agent", "agent", body}
}

type ticketSetting struct {
	path, field string
	value       any
}

// ticketDates saves both days at once, so a start date is checked against the new due date.
func ticketDates(due string, start *string) ticketSetting {
	if start == nil {
		return ticketSetting{"due-date", "due_date", due}
	}
	return ticketSetting{"due-date", "dates", map[string]any{"due_date": due, "start_date": *start}}
}

func (f Factory) saveSettings(ctx context.Context, id string, settings []ticketSetting) []string {
	var problems []string
	for _, setting := range settings {
		body, several := setting.value.(map[string]any)
		if !several {
			body = map[string]any{setting.field: setting.value}
		}
		if err := send(ctx, f, http.MethodPut, "/v1/threads/"+id+"/"+setting.path, body, nil); err != nil {
			problems = append(problems, setting.field+": "+err.Error())
		}
	}
	return problems
}

type updateTicket struct {
	NoPublish bool      `json:"no_publish,omitempty" desc:"With agent, start without publishing code."`
	ID        string    `json:"id" desc:"The ticket's id."`
	Assignee  *string   `json:"assignee,omitempty" desc:"The person it is for: an id or a name from list_people, or me. Empty for nobody."`
	Agent     *string   `json:"agent,omitempty" desc:"Name from list_projects or automatic. Todo (even in Backlog) starts now unless blocked, then when clear. Empty clears."`
	Backlog   *bool     `json:"backlog,omitempty" desc:"True for Backlog, false for Todo."`
	Priority  *string   `json:"priority,omitempty" enum:"urgent,high,medium,low," desc:"How urgent it is. Empty for none."`
	Start     *string   `json:"start_date,omitempty" desc:"The day it starts, as YYYY-MM-DD, not after the day it is due. Empty for none."`
	DueDate   *string   `json:"due_date,omitempty" desc:"The day it is due, as YYYY-MM-DD. Empty for none."`
	Labels    *[]string `json:"labels,omitempty" desc:"All labels it should have, at most 5. An empty list removes them."`
	Goal      *string   `json:"goal_id,omitempty" desc:"A goal of the same folder, by its id from list_goals. Empty for none."`
}

func runUpdateTicket(ctx context.Context, factory Factory, arguments updateTicket) (any, error) {
	if arguments.NoPublish && (arguments.Agent == nil || *arguments.Agent == "") {
		return nil, refuse("Set agent with no_publish.")
	}
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	settings := []ticketSetting{}
	if arguments.Assignee != nil {
		owner := ""
		if *arguments.Assignee != "" {
			if owner, err = factory.personID(ctx, *arguments.Assignee); err != nil {
				return nil, err
			}
		}
		body := map[string]any{"owner": owner}
		if arguments.Backlog != nil {
			body["backlog"] = *arguments.Backlog
		}
		settings = append(settings, ticketSetting{"owner", "owner", body})
	} else if arguments.Backlog != nil {
		settings = append(settings, ticketSetting{"position", "backlog", *arguments.Backlog})
	}
	if arguments.Priority != nil {
		settings = append(settings, ticketSetting{"priority", "priority", *arguments.Priority})
	}
	switch {
	case arguments.DueDate != nil:
		settings = append(settings, ticketDates(*arguments.DueDate, arguments.Start))
	case arguments.Start != nil:
		// The API takes the start date together with the due date.
		detail, err := factory.ticket(ctx, id)
		if err != nil {
			return nil, err
		}
		settings = append(settings, ticketDates(detail.Thread.DueDate, arguments.Start))
	}
	if arguments.Labels != nil {
		settings = append(settings, ticketSetting{"labels", "labels", *arguments.Labels})
	}
	if arguments.Goal != nil {
		var goal any
		if *arguments.Goal != "" {
			goal = *arguments.Goal
		}
		settings = append(settings, ticketSetting{"goal", "goal_id", goal})
	}
	if arguments.Agent != nil {
		if *arguments.Agent != "" {
			if err := factory.checkAgent(*arguments.Agent, "automatic"); err != nil {
				return nil, err
			}
		}
		settings = append(settings, agentSetting(*arguments.Agent, arguments.NoPublish))
	}
	if len(settings) == 0 {
		return nil, refuse("Say what to change.")
	}
	problems := factory.saveSettings(ctx, id, settings)
	if len(problems) == len(settings) {
		return nil, refuse("Nothing was saved. %s", strings.Join(problems, " "))
	}
	return savedTicket{ID: id, Link: factory.link("request", id), Problems: problems}, nil
}

// checkAgent refuses a name that is neither an agent nor one of the others that are fine here.
func (f Factory) checkAgent(name string, others ...string) error {
	names := others
	for _, agent := range f.Agents {
		names = append(names, agent.Name)
	}
	if !slices.Contains(names, name) {
		return refuse("There is no agent %q. Choose one of: %s.", shorten(name, 80), strings.Join(names, ", "))
	}
	return nil
}

type commentOnTicket struct {
	ID    string `json:"id" desc:"The ticket's id."`
	Text  string `json:"text" desc:"The comment, in Markdown, at most 4000 characters. The agent that works on the ticket reads it the next time it starts."`
	Start bool   `json:"start_work,omitempty" desc:"Also start the ticket's agent now, with this comment as what to do next. It answers a question the agent asked, or sends a result back for changes. Only the person who sent the ticket or whom it is for can do this, and only while no agent works on it."`
}

func runCommentOnTicket(ctx context.Context, factory Factory, arguments commentOnTicket) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	var saved struct {
		Entry struct {
			ID string `json:"id"`
		} `json:"entry"`
		StartedJobID string `json:"started_job_id"`
	}
	if err := send(ctx, factory, http.MethodPost, "/v1/threads/"+id+"/comments", map[string]any{"body": arguments.Text, "start": arguments.Start}, &saved); err != nil {
		return nil, err
	}
	return struct {
		ID      string `json:"id"`
		Started bool   `json:"started_work"`
	}{saved.Entry.ID, saved.StartedJobID != ""}, nil
}

type completeTicket struct {
	ID string `json:"id" desc:"The ticket's id."`
}

func runCompleteTicket(ctx context.Context, factory Factory, arguments completeTicket) (any, error) {
	id, err := segment("a ticket id", arguments.ID)
	if err != nil {
		return nil, err
	}
	if err := act(ctx, factory, "/v1/threads/"+id+"/complete"); err != nil {
		return nil, err
	}
	return map[string]string{"id": id, "state": "done"}, nil
}

type stopRun struct {
	ID string `json:"id" desc:"The ticket's id."`
}

func runStopRun(ctx context.Context, factory Factory, arguments stopRun) (any, error) {
	detail, err := factory.ticket(ctx, arguments.ID)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(detail.Jobs, ticketRun.underWay)
	if at < 0 {
		return nil, refuse("No agent is working on this ticket.")
	}
	job, err := segment("a run", detail.Jobs[at].ID)
	if err != nil {
		return nil, err
	}
	if err := act(ctx, factory, "/v1/jobs/"+job+"/cancel"); err != nil {
		return nil, err
	}
	return map[string]string{"id": detail.Thread.ID, "run": "stopping"}, nil
}
