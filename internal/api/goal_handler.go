package restapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// goalResponse is one Goal. CreatedBy is shown only to the creator and to operators.
type goalResponse struct {
	// BlockedCount is only in goal detail, which counts it.
	BlockedCount *int       `json:"blocked_count,omitempty"`
	ID           string     `json:"id"`
	Project      string     `json:"project"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	Closed       bool       `json:"closed"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	Owner        string     `json:"owner"`
	OwnerName    string     `json:"owner_name"`
	DueDate      *string    `json:"due_date"`
	CanDelete    bool       `json:"can_delete"`
	CanEdit      bool       `json:"can_edit"`
	CreatedBy    string     `json:"created_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (h *Handler) goalView(goal restjobs.Goal, caller restserver.Principal) goalResponse {
	operator := caller.Role == "operator"
	response := goalResponse{
		ID: goal.ID, Project: goal.Repository, Name: goal.Name, Description: goal.Description,
		Closed: goal.ClosedAt != nil, ClosedAt: goal.ClosedAt, Owner: goal.Owner,
		CanDelete: goal.CanDelete(caller.ID, operator), CanEdit: goal.CanEdit(caller.ID, operator),
		CreatedAt: goal.CreatedAt, UpdatedAt: goal.UpdatedAt,
	}
	if goal.Owner != "" {
		response.OwnerName = h.PersonName(goal.Owner)
		if response.OwnerName == goal.Owner {
			response.OwnerName = "Someone"
		}
	}
	if goal.DueDate != "" {
		response.DueDate = &goal.DueDate
	}
	if response.CanDelete {
		response.CreatedBy = goal.CreatedBy
	}
	return response
}

// goalProgress counts only visible tickets, using the reader's Board states.
type goalProgress struct {
	Total          int `json:"total"`
	Todo           int `json:"todo"`
	Backlog        int `json:"backlog,omitempty"`
	Done           int `json:"done"`
	InProgress     int `json:"in_progress"`
	NeedsAttention int `json:"needs_attention"`
	Review         int `json:"review"`
	Stopped        int `json:"stopped"`
}

func countGoalProgress(snapshots []restjobs.ThreadSnapshot, caller restserver.Principal) goalProgress {
	progress := goalProgress{Total: len(snapshots)}
	for _, snapshot := range snapshots {
		summary := restjobs.SummarizeThread(snapshot)
		if !restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner) {
			summary.Status = restjobs.TeammateThreadStatus(summary.Status)
		}
		switch restjobs.DeriveThreadState(summary) {
		case restjobs.ThreadStateTodo:
			if summary.Backlog {
				progress.Backlog++
			} else {
				progress.Todo++
			}
		case restjobs.ThreadStateDone:
			progress.Done++
		case restjobs.ThreadStateReview:
			progress.Review++
		case restjobs.ThreadStateStopped:
			progress.Stopped++
		case restjobs.ThreadStateNeedsYou, restjobs.ThreadStateFailed:
			progress.NeedsAttention++
		default:
			progress.InProgress++
		}
	}
	return progress
}

// goalRequestRow is one request in a Goal. A viewer who does not hold it, see
// restjobs.HoldsThread, sees the teammate status and never the submitter.
type goalRequestRow struct {
	Backlog      bool                  `json:"backlog,omitempty"`
	BlockedCount int                   `json:"blocked_count"`
	State        restjobs.ThreadState  `json:"state"`
	ID           string                `json:"id"`
	Title        string                `json:"title"`
	Status       restjobs.ThreadStatus `json:"status"`
	// Outcome, CompletedAt, Stopping and Queued are the board card's status
	// fields, so a Goal names a request's state in the same words. Stopping and
	// Queued are for holders only, as on the board.
	Outcome     string     `json:"outcome,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Stopping    bool       `json:"stopping,omitempty"`
	Queued      bool       `json:"queued,omitempty"`
	Mine        bool       `json:"mine"`
	// CanOpen is true when the caller may open the request's page.
	CanOpen   bool      `json:"can_open"`
	DueDate   string    `json:"due_date,omitempty"`
	OwnerName string    `json:"owner_name,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func goalRequestView(snapshot restjobs.ThreadSnapshot, caller restserver.Principal, dashboard bool) goalRequestRow {
	holds := restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	row := goalRequestRow{
		Backlog: snapshot.Thread.Backlog,
		ID:      snapshot.Thread.ID, Title: goalRequestTitle(snapshot, caller, dashboard), Status: restjobs.TeammateThreadStatus(snapshot.Thread.Status), Mine: holds,
		StartedAt: snapshot.Thread.StartedAt, CompletedAt: snapshot.Thread.CompletedAt, CreatedAt: snapshot.Thread.CreatedAt, UpdatedAt: snapshot.Thread.UpdatedAt,
	}
	summary := restjobs.SummarizeThread(snapshot)
	switch summary.LatestStatus {
	case restjobs.StatusFailed:
		row.Outcome = "failed"
	case restjobs.StatusCanceled:
		row.Outcome = "stopped"
	}
	if holds {
		row.Status = summary.Status
		row.Stopping, row.Queued = summary.Stopping, summary.Queued
	}
	summary.Status, summary.Queued = row.Status, row.Queued
	row.State = restjobs.DeriveThreadState(summary)
	return row
}

// Goal reads filter out tickets the caller cannot open before projecting titles.
func goalRequestTitle(snapshot restjobs.ThreadSnapshot, caller restserver.Principal, dashboard bool) string {
	if dashboard || caller.Role == "operator" || restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner) {
		return restjobs.SnapshotTitle(snapshot)
	}
	return restjobs.SnapshotPublicTitle(snapshot)
}

// goalPullRequest is a published pull request for a finished request in a Goal.
type goalPullRequest struct {
	ThreadID string `json:"thread_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Number   int    `json:"number"`
}

// goalPullRequestFor returns the pull request of a done request, using the same
// rule as a teammate's Thread: the latest succeeded Job that published one.
func goalPullRequestFor(snapshot restjobs.ThreadSnapshot, caller restserver.Principal, dashboard bool) (goalPullRequest, bool) {
	if snapshot.Thread.Status != restjobs.ThreadStatusDone {
		return goalPullRequest{}, false
	}
	var found *ownerPullRequest
	newest := snapshot.NewestInLines()
	for _, job := range snapshot.Jobs {
		if projected := projectTeammateThreadJob(job, newest[job.ID]); projected.PullRequest != nil {
			found = projected.PullRequest
		}
	}
	if found == nil {
		return goalPullRequest{}, false
	}
	return goalPullRequest{ThreadID: snapshot.Thread.ID, Title: goalRequestTitle(snapshot, caller, dashboard), URL: found.URL, Number: found.Number}, true
}

type goalListItem struct {
	PlanState    string   `json:"plan_state"`
	OpenDueDates []string `json:"open_due_dates"`
	Proposals    int      `json:"proposals"`
	goalResponse
	Progress goalProgress `json:"progress"`
}

type goalDetailResponse struct {
	Plan              *goalPlan               `json:"plan"`
	Proposals         []restjobs.GoalProposal `json:"proposals"`
	CanPlanWithAgents bool                    `json:"can_plan_with_agents"`
	Goal              goalResponse            `json:"goal"`
	Progress          goalProgress            `json:"progress"`
	Requests          []goalRequestRow        `json:"requests"`
	PullRequests      []goalPullRequest       `json:"pull_requests"`
}

// goalRef names a Goal on a request. It is included only when the viewer can read the Goal.
type goalRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// threadDetailResponse is a Thread for an API token caller, with its Goal when readable.
type threadDetailResponse struct {
	criteriaFields
	restjobs.ThreadSnapshot
	AssetID string   `json:"asset_id,omitempty"`
	Title   string   `json:"title,omitempty"`
	Goal    *goalRef `json:"goal,omitempty"`
	Assets  []any    `json:"assets,omitempty"`
}

// goalRequests loads the requests in a Goal, oldest first.
func goalRequests(person viewer, goalID string) ([]restjobs.ThreadSnapshot, error) {
	snapshots, err := person.GoalThreads(goalID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(snapshots, func(i, j int) bool {
		if !snapshots[i].Thread.CreatedAt.Equal(snapshots[j].Thread.CreatedAt) {
			return snapshots[i].Thread.CreatedAt.Before(snapshots[j].Thread.CreatedAt)
		}
		return snapshots[i].Thread.ID < snapshots[j].Thread.ID
	})
	return snapshots, nil
}

// threadGoalRef returns the Goal of a request when the caller may read it, or nil.
func threadGoalRef(person viewer, threadID string) *goalRef {
	goal, err := person.ThreadGoal(threadID)
	if err != nil {
		return nil
	}
	return &goalRef{ID: goal.ID, Name: goal.Name}
}

func (h *Handler) serveGoals(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	goals, ok := h.goalWriter(w)
	if !ok {
		return
	}
	if r.URL.Path == "/v1/goals" {
		if r.Method == http.MethodPost {
			h.createGoal(w, r, caller, goals)
			return
		}
		h.listGoals(w, r, caller)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/goals/")
	switch r.Method {
	case http.MethodGet:
		h.getGoal(w, r, caller, id)
	case http.MethodPut:
		h.updateGoal(w, r, id, caller, goals)
	case http.MethodDelete:
		h.deleteGoal(w, r, id, caller, goals)
	}
}

func (h *Handler) listGoals(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	project := ""
	for key, values := range query {
		if key != "project" || len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		project = strings.TrimSpace(values[0])
	}
	person := h.viewer(r, caller)
	stored, err := person.Goals(project)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := []goalListItem{}
	for _, goal := range stored {
		snapshots, err := goalRequests(person, goal.ID)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		plan, proposals, err := h.planning(r, person, goal.ID)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		item := goalListItem{PlanState: "none", Proposals: len(proposals), goalResponse: h.goalView(goal, caller), OpenDueDates: []string{}, Progress: countGoalProgress(snapshots, caller)}
		if plan != nil {
			item.PlanState = plan.State
		} else if len(proposals) > 0 {
			item.PlanState = "review"
		}
		for _, snapshot := range snapshots {
			if ticket := snapshot.Thread; ticket.CompletedAt == nil && ticket.DueDate != "" {
				item.OpenDueDates = append(item.OpenDueDates, ticket.DueDate)
			}
		}
		response = append(response, item)
	}
	writeJSON(w, http.StatusOK, struct {
		Goals []goalListItem `json:"goals"`
	}{response})
}

func (h *Handler) createGoal(w http.ResponseWriter, r *http.Request, caller restserver.Principal, goals goalWriter) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	var body struct {
		Owner       json.RawMessage `json:"owner"`
		DueDate     json.RawMessage `json:"due_date"`
		Project     string          `json:"project"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"project", "name", "description", "owner", "due_date"}, &body) {
		return
	}
	input := restjobs.GoalInput{Repository: strings.TrimSpace(body.Project), Name: strings.TrimSpace(body.Name), Description: strings.TrimSpace(body.Description)}
	if !h.validGoalFields(w, input.Name, input.Description) {
		return
	}
	if !h.viewer(r, caller).CanStartIn(input.Repository) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	owner, due, ok := h.goalAssignment(w, r, input.Repository, body.Owner, body.DueDate)
	if !ok {
		return
	}
	if owner != nil {
		input.Owner = *owner
	}
	if due != nil {
		input.DueDate = *due
	}
	goal, err := goals.CreateGoal(caller.ID, input)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Goal goalResponse `json:"goal"`
	}{h.goalView(goal, caller)})
}

// goalAssignment distinguishes omitted fields from explicit nulls (clear).
func (h *Handler) goalAssignment(w http.ResponseWriter, r *http.Request, alias string, rawOwner, rawDue json.RawMessage) (owner, due *string, ok bool) {
	if rawOwner != nil {
		var id string
		if json.Unmarshal(rawOwner, &id) != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return nil, nil, false
		}
		if id != "" && !h.assignableOwner(r, id, alias) {
			writeError(w, http.StatusBadRequest, "invalid_owner", "Choose an active person, or clear the owner.")
			return nil, nil, false
		}
		owner = &id
	}
	if rawDue != nil {
		date, valid := readDueDate(w, rawDue)
		if !valid {
			return nil, nil, false
		}
		due = &date
	}
	return owner, due, true
}

// validGoalFields checks a Goal name and description, writing the error when they are invalid.
func (h *Handler) validGoalFields(w http.ResponseWriter, name, description string) bool {
	if name == "" || utf8.RuneCountInString(name) > restjobs.MaxGoalNameRunes {
		writeError(w, http.StatusBadRequest, "invalid_goal_name", "Give the goal a name of 1 to 80 characters.")
		return false
	}
	if utf8.RuneCountInString(description) > restjobs.MaxGoalDescriptionRunes {
		writeError(w, http.StatusBadRequest, "invalid_request", "Use at most 1,000 characters for the goal description.")
		return false
	}
	return true
}

func (h *Handler) getGoal(w http.ResponseWriter, r *http.Request, caller restserver.Principal, id string) {
	person := h.viewer(r, caller)
	goal, err := person.Goal(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	snapshots, err := goalRequests(person, id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	view := h.goalView(goal, caller)
	ids := make([]string, len(snapshots))
	for i, s := range snapshots {
		ids[i] = s.Thread.ID
	}
	fields, err := person.blockerFields(r.Context(), ids)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	blocked := 0
	view.BlockedCount = &blocked
	rows := make([]goalRequestRow, 0, len(snapshots))
	pulls := []goalPullRequest{}
	dashboard := isDashboardOperator(r) || isDashboardSubmitter(r)
	for _, snapshot := range snapshots {
		row := goalRequestView(snapshot, caller, dashboard)
		row.CanOpen = true
		row.BlockedCount = fields[row.ID].BlockedCount
		if row.BlockedCount > 0 {
			blocked++
		}
		row.DueDate = snapshot.Thread.DueDate
		if owner := snapshot.Thread.Owner; owner != "" {
			row.OwnerName = h.PersonName(owner)
			if row.OwnerName == owner {
				row.OwnerName = "Someone"
			}
		}
		rows = append(rows, row)
		if pull, ok := goalPullRequestFor(snapshot, caller, dashboard); ok {
			pulls = append(pulls, pull)
		}
	}
	plan, proposals, err := h.planning(r, person, id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, goalDetailResponse{Plan: plan, Proposals: proposals, CanPlanWithAgents: h.canPlan(person, goal.Repository, ""), Goal: view, Progress: countGoalProgress(snapshots, caller), Requests: rows, PullRequests: pulls})
}

// Check permission before reading the body so a viewer without edit access always gets 403.
func (h *Handler) updateGoal(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal, goals goalWriter) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	existing, err := h.viewer(r, caller).Goal(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if !existing.CanEdit(caller.ID, caller.Role == "operator") {
		h.writeManagerError(w, restjobs.ErrGoalForbidden)
		return
	}
	var body struct {
		Owner       json.RawMessage `json:"owner"`
		DueDate     json.RawMessage `json:"due_date"`
		Name        *string         `json:"name"`
		Description *string         `json:"description"`
		Closed      *bool           `json:"closed"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"name", "description", "closed", "owner", "due_date"}, &body) {
		return
	}
	name, description := existing.Name, existing.Description
	if body.Name != nil {
		name = strings.TrimSpace(*body.Name)
		body.Name = &name
	}
	if body.Description != nil {
		description = strings.TrimSpace(*body.Description)
		body.Description = &description
	}
	if !h.validGoalFields(w, name, description) {
		return
	}
	owner, due, ok := h.goalAssignment(w, r, existing.Repository, body.Owner, body.DueDate)
	if !ok {
		return
	}

	goal, err := goals.UpdateGoal(id, caller.ID, caller.Role == "operator", restjobs.GoalUpdate{Name: body.Name, Description: body.Description, Closed: body.Closed, Owner: owner, DueDate: due})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Goal goalResponse `json:"goal"`
	}{h.goalView(goal, caller)})
}

func (h *Handler) deleteGoal(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal, goals goalWriter) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if _, err := h.viewer(r, caller).Goal(id); err != nil {
		h.writeManagerError(w, err)
		return
	}
	if err := goals.DeleteGoal(id, caller.ID, caller.Role == "operator"); err != nil {
		h.writeManagerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setThreadGoal moves, sets or clears the Goal of a request. Only the request's
// owner or an operator may change it; anyone else gets 404 so the request stays hidden.
func (h *Handler) setThreadGoal(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	goals, ok := h.goalWriter(w)
	if !ok {
		return
	}
	if caller.Role != "operator" && !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	person := h.viewer(r, caller)
	snapshot, err := person.OwnThread(threadID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	var body struct {
		GoalID json.RawMessage `json:"goal_id"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"goal_id"}, &body) {
		return
	}
	if len(body.GoalID) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	goalID := ""
	if string(body.GoalID) != "null" {
		if err := json.Unmarshal(body.GoalID, &goalID); err != nil || goalID == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		if _, err := person.Goal(goalID); err != nil {
			h.writeManagerError(w, err)
			return
		}
	}
	repository := restjobs.ThreadRepository(snapshot)
	if err := goals.SetThreadGoal(caller.ID, threadID, goalID, repository, caller.Role == "operator"); err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ThreadID string   `json:"thread_id"`
		Goal     *goalRef `json:"goal"`
	}{threadID, threadGoalRef(person, threadID)})
}
