package restapi

import (
	"encoding/json"
	"errors"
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
	ID          string     `json:"id"`
	Project     string     `json:"project"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Closed      bool       `json:"closed"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	CanEdit     bool       `json:"can_edit"`
	CreatedBy   string     `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func goalView(goal restjobs.Goal, caller restserver.Principal) goalResponse {
	canEdit := caller.Role == "operator" || goal.CreatedBy == caller.ID
	response := goalResponse{
		ID: goal.ID, Project: goal.Repository, Name: goal.Name, Description: goal.Description,
		Closed: goal.ClosedAt != nil, ClosedAt: goal.ClosedAt, CanEdit: canEdit, CreatedAt: goal.CreatedAt, UpdatedAt: goal.UpdatedAt,
	}
	if canEdit {
		response.CreatedBy = goal.CreatedBy
	}
	return response
}

// goalProgress counts a Goal's requests. Every viewer gets the same counts, and
// a request awaiting the owner's answer counts as in progress, so the counts
// never reveal a pending question. Todo counts tickets nobody has started yet.
type goalProgress struct {
	Total          int `json:"total"`
	Todo           int `json:"todo"`
	Done           int `json:"done"`
	InProgress     int `json:"in_progress"`
	NeedsAttention int `json:"needs_attention"`
	Review         int `json:"review"`
	Stopped        int `json:"stopped"`
}

func countGoalProgress(snapshots []restjobs.ThreadSnapshot) goalProgress {
	progress := goalProgress{Total: len(snapshots)}
	for _, snapshot := range snapshots {
		summary := restjobs.SummarizeThread(snapshot)
		summary.Status = teammateStatus(summary.Status)
		switch restjobs.DeriveThreadState(summary) {
		case restjobs.ThreadStateTodo:
			progress.Todo++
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
	State  restjobs.ThreadState  `json:"state"`
	ID     string                `json:"id"`
	Title  string                `json:"title"`
	Status restjobs.ThreadStatus `json:"status"`
	// Outcome, CompletedAt, Stopping and Queued are the board card's status
	// fields, so a Goal names a request's state in the same words. Stopping and
	// Queued are for holders only, as on the board.
	Outcome     string     `json:"outcome,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Stopping    bool       `json:"stopping,omitempty"`
	Queued      bool       `json:"queued,omitempty"`
	Mine        bool       `json:"mine"`
	// CanOpen is true when the caller may open the request's page.
	CanOpen   bool      `json:"can_open"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func goalRequestView(snapshot restjobs.ThreadSnapshot, caller restserver.Principal, dashboard bool) goalRequestRow {
	holds := restjobs.HoldsThread(caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner)
	row := goalRequestRow{
		ID: snapshot.Thread.ID, Title: goalRequestTitle(snapshot, caller, dashboard), Status: teammateStatus(snapshot.Thread.Status), Mine: holds,
		CompletedAt: snapshot.Thread.CompletedAt, CreatedAt: snapshot.Thread.CreatedAt, UpdatedAt: snapshot.Thread.UpdatedAt,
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

// goalRequestTitle is the request's title for whoever may open the request. An API token submitter reads a
// project's Goals but cannot open its other requests, so they get the public title.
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
	for index, job := range snapshot.Jobs {
		if projected := projectTeammateThreadJob(job, index == len(snapshot.Jobs)-1); projected.PullRequest != nil {
			found = projected.PullRequest
		}
	}
	if found == nil {
		return goalPullRequest{}, false
	}
	return goalPullRequest{ThreadID: snapshot.Thread.ID, Title: goalRequestTitle(snapshot, caller, dashboard), URL: found.URL, Number: found.Number}, true
}

type goalListItem struct {
	goalResponse
	Progress goalProgress `json:"progress"`
}

type goalDetailResponse struct {
	Goal         goalResponse      `json:"goal"`
	Progress     goalProgress      `json:"progress"`
	Requests     []goalRequestRow  `json:"requests"`
	PullRequests []goalPullRequest `json:"pull_requests"`
}

// goalRef names a Goal on a request. It is included only when the viewer can read the Goal.
type goalRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// threadDetailResponse is a Thread for an API token caller, with its Goal when readable.
type threadDetailResponse struct {
	restjobs.ThreadSnapshot
	Title string   `json:"title,omitempty"`
	Goal  *goalRef `json:"goal,omitempty"`
}

func isGoalsPath(path string) bool {
	return path == "/v1/goals" || strings.HasPrefix(path, "/v1/goals/")
}

// isThreadGoalPath matches /v1/threads/{id}/goal.
func isThreadGoalPath(path string) bool {
	return strings.HasPrefix(path, "/v1/threads/") && strings.HasSuffix(path, "/goal") && strings.Count(path, "/") == 4
}

// goalRouteAllowed reports whether the path and method exist for Goals and for a
// request's Goal. Every caller that may use Goals uses the same route table.
func goalRouteAllowed(path, method string) bool {
	if isThreadGoalPath(path) {
		return method == http.MethodPut
	}
	if path == "/v1/goals" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/v1/goals/") {
		id := strings.TrimPrefix(path, "/v1/goals/")
		return id != "" && !strings.Contains(id, "/") && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)
	}
	return false
}

// goalStores returns the Goal and Thread stores, or writes 503 when the server has no Goal support.
func (h *Handler) goalStores(w http.ResponseWriter) (restjobs.GoalStore, restjobs.ThreadStore, bool) {
	goals, ok := h.manager.(restjobs.GoalStore)
	threads, threadOK := h.manager.(restjobs.ThreadStore)
	if !ok || !threadOK {
		writeError(w, http.StatusServiceUnavailable, "goals_unavailable", "Goals are not available on this server.")
		return nil, nil, false
	}
	return goals, threads, true
}

// goalReadable reports whether the caller may read a Goal. Operators read every
// Goal; submitters read Goals in projects they may submit to. Others get a 404 so
// a hidden Goal's existence stays hidden.
func (h *Handler) goalReadable(caller restserver.Principal, goal restjobs.Goal) bool {
	return caller.Role == "operator" || h.canReadProject(caller, goal.Repository)
}

// goalProjectWritable reports whether the caller may start a Goal in a project.
func (h *Handler) goalProjectWritable(caller restserver.Principal, alias string) bool {
	return h.repositoryAllowed(alias) && (caller.Role == "operator" || h.canReadProject(caller, alias))
}

// goalRequests loads the requests in a Goal, oldest first.
func (h *Handler) goalRequests(goals restjobs.GoalStore, threads restjobs.ThreadStore, goalID string) ([]restjobs.ThreadSnapshot, error) {
	ids, err := goals.ListGoalThreadIDs(goalID)
	if err != nil {
		return nil, err
	}
	snapshots := make([]restjobs.ThreadSnapshot, 0, len(ids))
	for _, id := range ids {
		snapshot, err := threads.GetThread(id)
		if errors.Is(err, restjobs.ErrNotFound) {
			// A request removed since membership was read no longer belongs to the Goal's view.
			continue
		}
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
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
func (h *Handler) threadGoalRef(caller restserver.Principal, threadID string) *goalRef {
	goals, ok := h.manager.(restjobs.GoalStore)
	if !ok {
		return nil
	}
	goalID, err := goals.ThreadGoalID(threadID)
	if err != nil || goalID == "" {
		return nil
	}
	goal, err := goals.GetGoal(goalID)
	if err != nil || !h.goalReadable(caller, goal) {
		return nil
	}
	return &goalRef{ID: goal.ID, Name: goal.Name}
}

func (h *Handler) serveGoals(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if caller.Role != "submitter" && caller.Role != "operator" {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if !goalRouteAllowed(r.URL.Path, r.Method) {
		if r.URL.Path == "/v1/goals" {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
		} else {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPut+", "+http.MethodDelete)
		}
		return
	}
	goals, threads, ok := h.goalStores(w)
	if !ok {
		return
	}
	if r.URL.Path == "/v1/goals" {
		if r.Method == http.MethodPost {
			h.createGoal(w, r, caller, goals)
			return
		}
		h.listGoals(w, r, caller, goals, threads)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/goals/")
	switch r.Method {
	case http.MethodGet:
		h.getGoal(w, r, caller, id, goals, threads)
	case http.MethodPut:
		h.updateGoal(w, r, id, caller, goals)
	case http.MethodDelete:
		h.deleteGoal(w, id, caller, goals)
	}
}

func (h *Handler) listGoals(w http.ResponseWriter, r *http.Request, caller restserver.Principal, goals restjobs.GoalStore, threads restjobs.ThreadStore) {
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
	stored, err := goals.ListGoals(project)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := []goalListItem{}
	for _, goal := range stored {
		if !h.goalReadable(caller, goal) {
			continue
		}
		snapshots, err := h.goalRequests(goals, threads, goal.ID)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		response = append(response, goalListItem{goalResponse: goalView(goal, caller), Progress: countGoalProgress(snapshots)})
	}
	writeJSON(w, http.StatusOK, struct {
		Goals []goalListItem `json:"goals"`
	}{response})
}

func (h *Handler) createGoal(w http.ResponseWriter, r *http.Request, caller restserver.Principal, goals restjobs.GoalStore) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	var body struct {
		Project     string `json:"project"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"project", "name", "description"}, &body) {
		return
	}
	input := restjobs.GoalInput{Repository: strings.TrimSpace(body.Project), Name: strings.TrimSpace(body.Name), Description: strings.TrimSpace(body.Description)}
	if !h.validGoalFields(w, input.Name, input.Description) {
		return
	}
	if !h.goalProjectWritable(caller, input.Repository) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	goal, err := goals.CreateGoal(caller.ID, input)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Goal goalResponse `json:"goal"`
	}{goalView(goal, caller)})
}

// validGoalFields checks a Goal name and description, writing the error when they are invalid.
func (h *Handler) validGoalFields(w http.ResponseWriter, name, description string) bool {
	if name == "" || utf8.RuneCountInString(name) > restjobs.MaxGoalNameRunes {
		writeError(w, http.StatusBadRequest, "invalid_goal_name", "Give the goal a name of 1 to 80 characters.")
		return false
	}
	if utf8.RuneCountInString(description) > restjobs.MaxGoalDescriptionRunes {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return false
	}
	return true
}

func (h *Handler) getGoal(w http.ResponseWriter, r *http.Request, caller restserver.Principal, id string, goals restjobs.GoalStore, threads restjobs.ThreadStore) {
	goal, err := goals.GetGoal(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if !h.goalReadable(caller, goal) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	snapshots, err := h.goalRequests(goals, threads, id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	rows := make([]goalRequestRow, 0, len(snapshots))
	pulls := []goalPullRequest{}
	dashboard := isDashboardOperator(r) || isDashboardSubmitter(r)
	visible := h.visibleThreads(r, caller)
	for _, snapshot := range snapshots {
		row := goalRequestView(snapshot, caller, dashboard)
		row.CanOpen = visible(restjobs.ThreadReaders{Submitter: snapshot.Thread.Submitter, Owner: snapshot.Thread.Owner, Repository: restjobs.ThreadRepository(snapshot)})
		rows = append(rows, row)
		if pull, ok := goalPullRequestFor(snapshot, caller, dashboard); ok {
			pulls = append(pulls, pull)
		}
	}
	writeJSON(w, http.StatusOK, goalDetailResponse{Goal: goalView(goal, caller), Progress: countGoalProgress(snapshots), Requests: rows, PullRequests: pulls})
}

// updateGoal checks ownership before reading the body, so a non-owner gets 403 whatever the body says.
func (h *Handler) updateGoal(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal, goals restjobs.GoalStore) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	existing, err := goals.GetGoal(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if !h.goalReadable(caller, existing) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if caller.Role != "operator" && existing.CreatedBy != caller.ID {
		h.writeManagerError(w, restjobs.ErrGoalForbidden)
		return
	}
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Closed      *bool  `json:"closed"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"name", "description", "closed"}, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	description := strings.TrimSpace(body.Description)
	if body.Closed == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if !h.validGoalFields(w, name, description) {
		return
	}
	goal, err := goals.UpdateGoal(id, caller.ID, caller.Role == "operator", restjobs.GoalUpdate{Name: name, Description: description, Closed: *body.Closed})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Goal goalResponse `json:"goal"`
	}{goalView(goal, caller)})
}

func (h *Handler) deleteGoal(w http.ResponseWriter, id string, caller restserver.Principal, goals restjobs.GoalStore) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	existing, err := goals.GetGoal(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if !h.goalReadable(caller, existing) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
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
	goals, threads, ok := h.goalStores(w)
	if !ok {
		return
	}
	if caller.Role != "operator" && !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	var snapshot restjobs.ThreadSnapshot
	var err error
	if caller.Role == "operator" {
		snapshot, err = threads.GetThread(threadID)
	} else {
		snapshot, err = threads.GetThreadForPrincipal(threadID, caller.ID)
	}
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
		goal, err := goals.GetGoal(goalID)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if !h.goalReadable(caller, goal) {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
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
	}{threadID, h.threadGoalRef(caller, threadID)})
}
