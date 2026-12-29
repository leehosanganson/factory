package restapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type scheduleRunResponse struct {
	OccurrenceAt time.Time       `json:"occurrence_at"`
	JobID        string          `json:"job_id,omitempty"`
	Status       restjobs.Status `json:"status"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	JobURL       string          `json:"job_url,omitempty"`
	ThreadID     string          `json:"thread_id,omitempty"`
	ThreadURL    string          `json:"thread_url,omitempty"`
	// State is, to the dashboard only, where the ticket of an agent's run stands now.
	State restjobs.ThreadState `json:"state,omitempty"`
	// Waiting says, to the dashboard only, why a queued run has not started.
	Waiting string `json:"waiting,omitempty"`
}

func scheduleRunView(run restjobs.ScheduleRun) scheduleRunResponse {
	response := scheduleRunResponse{OccurrenceAt: run.OccurrenceAt, Status: run.Status, CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt}
	if run.ThreadID != "" {
		response.ThreadID, response.ThreadURL = run.ThreadID, "/v1/threads/"+run.ThreadID
	}
	if run.JobID != "" {
		response.JobID, response.JobURL = run.JobID, "/v1/jobs/"+run.JobID
	}
	return response
}

const dashboardScheduleLimit = 20

type dashboardScheduleResponse struct {
	AssetID       string                    `json:"asset_id,omitempty"`
	Assignee      restjobs.ScheduleAssignee `json:"assignee"`
	NeedsAssignee bool                      `json:"needs_assignee,omitempty"`
	ID            string                    `json:"id"`
	Cron          string                    `json:"cron"`
	TimeZone      string                    `json:"time_zone"`
	Status        restjobs.ScheduleStatus   `json:"status"`
	Revision      int64                     `json:"revision"`
	// PauseReason says why Factory itself paused the schedule. It is empty when a person did.
	PauseReason string                               `json:"pause_reason,omitempty"`
	NextRunAt   *time.Time                           `json:"next_run_at,omitempty"`
	Pending     *time.Time                           `json:"pending_occurrence_at,omitempty"`
	Skipped     *restjobs.SkippedScheduleOccurrences `json:"skipped_occurrences,omitempty"`
	// OpenThreadID is the ticket of the last timed run while it keeps the next ones from starting.
	OpenThreadID string    `json:"open_thread_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	UpdatedBy    string    `json:"updated_by,omitempty"`
}

type scheduleResponse struct {
	AssetID           string                               `json:"asset_id,omitempty"`
	Assignee          restjobs.ScheduleAssignee            `json:"assignee"`
	NeedsAssignee     bool                                 `json:"needs_assignee,omitempty"`
	ID                string                               `json:"id"`
	Owner             string                               `json:"owner"`
	Cron              string                               `json:"cron"`
	TimeZone          string                               `json:"time_zone"`
	Repository        string                               `json:"repository"`
	Task              string                               `json:"task"`
	Status            restjobs.ScheduleStatus              `json:"status"`
	Revision          int64                                `json:"revision"`
	CreatedAt         time.Time                            `json:"created_at"`
	UpdatedAt         time.Time                            `json:"updated_at"`
	UpdatedBy         string                               `json:"updated_by,omitempty"`
	PauseReason       string                               `json:"pause_reason,omitempty"`
	NextRunAt         *time.Time                           `json:"next_run_at,omitempty"`
	PendingOccurrence *time.Time                           `json:"pending_occurrence_at,omitempty"`
	Skipped           *restjobs.SkippedScheduleOccurrences `json:"skipped_occurrences,omitempty"`
	OpenThreadID      string                               `json:"open_thread_id,omitempty"`
}

// scheduleNeedsAssignee reports that the schedule's person can no longer be assigned, so its tickets have no assignee.
func (h *Handler) scheduleNeedsAssignee(r *http.Request, schedule restjobs.Schedule) bool {
	return schedule.Assignee.Kind == "person" && !h.assignableOwner(r, schedule.Assignee.Owner, schedule.Repository)
}

func (h *Handler) scheduleView(r *http.Request, person viewer, schedule restjobs.Schedule) scheduleResponse {
	return h.scheduleRow(r, person, schedule, h.scheduleAssetIDs(schedule)[schedule.ID])
}

func (h *Handler) scheduleRow(r *http.Request, person viewer, schedule restjobs.Schedule, assetID string) scheduleResponse {
	return scheduleResponse{
		AssetID: assetID, Assignee: schedule.Assignee, NeedsAssignee: h.scheduleNeedsAssignee(r, schedule), ID: schedule.ID, Owner: schedule.Owner, Cron: schedule.Cron, TimeZone: schedule.TimeZone, Repository: schedule.Repository,
		Task: schedule.Task, Status: schedule.Status, Revision: schedule.Revision,
		CreatedAt: schedule.CreatedAt, UpdatedAt: schedule.UpdatedAt, UpdatedBy: h.changerName(restjobs.Changer{Kind: restjobs.ChangerPerson, ID: schedule.UpdatedBy}, person.caller.ID),
		PauseReason: schedule.PauseReason.Reason(), NextRunAt: schedule.NextRunAt(), PendingOccurrence: schedule.PendingOccurrence(), Skipped: schedule.SkippedOccurrences(), OpenThreadID: person.OpenScheduleTicket(r.Context(), schedule),
	}
}

func (h *Handler) handleDashboardScheduleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
		return
	}
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	person := h.viewer(r, restserver.Principal{ID: h.config.DashboardOperatorID, Role: "operator"})
	if r.Method == http.MethodPost {
		h.createSchedule(w, r, person, true)
		return
	}
	schedules, err := person.RecentSchedules(dashboardScheduleLimit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	assets := h.scheduleAssetIDs(schedules...)
	response := make([]dashboardScheduleResponse, 0, len(schedules))
	for _, schedule := range schedules {
		response = append(response, dashboardScheduleResponse{
			AssetID: assets[schedule.ID], Assignee: schedule.Assignee, NeedsAssignee: h.scheduleNeedsAssignee(r, schedule), ID: schedule.ID, Cron: schedule.Cron, TimeZone: schedule.TimeZone, Status: schedule.Status, Revision: schedule.Revision,
			PauseReason: schedule.PauseReason.Reason(), NextRunAt: schedule.NextRunAt(), Pending: schedule.PendingOccurrence(), Skipped: schedule.SkippedOccurrences(), OpenThreadID: person.OpenScheduleTicket(r.Context(), schedule),
			CreatedAt: schedule.CreatedAt, UpdatedAt: schedule.UpdatedAt, UpdatedBy: h.changerName(restjobs.Changer{Kind: restjobs.ChangerPerson, ID: schedule.UpdatedBy}, person.caller.ID),
		})
	}
	writeJSON(w, http.StatusOK, struct {
		Schedules []dashboardScheduleResponse `json:"schedules"`
	}{response})
}

func (h *Handler) handleDashboardScheduleRuns(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	query, err := parseScheduleRunsQuery(r)
	if err != nil || query.limit > 5 || query.beforeSequence != 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	person := h.viewer(r, caller)
	page, err := person.ScheduleRuns(id, query.beforeSequence, query.limit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	runs := make([]scheduleRunResponse, 0, len(page.Runs))
	statuses := h.agentStatuses()
	for _, run := range page.Runs {
		view := scheduleRunView(run)
		if run.Status == restjobs.StatusQueued {
			if job, err := person.Job(run.JobID); err == nil && job.Status == restjobs.StatusQueued {
				view.Waiting = h.waitingRun(job, waitingFor(job.Request.Agent, agentLabel(job.Request.Agent, statuses), statuses))
			}
		}
		if run.JobID != "" && run.ThreadID != "" {
			if ticket, _, err := person.Thread(run.ThreadID); err == nil {
				summary := restjobs.SummarizeThread(ticket)
				if !restjobs.HoldsThread(caller.ID, summary.Submitter, summary.Owner) {
					summary.Status = restjobs.TeammateThreadStatus(summary.Status)
				}
				view.State = restjobs.DeriveThreadState(summary)
			}
		}
		runs = append(runs, view)
	}
	writeJSON(w, http.StatusOK, struct {
		Runs []scheduleRunResponse `json:"runs"`
	}{runs})
}

func (h *Handler) handleSchedules(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if caller.Role != "submitter" && caller.Role != "operator" || r.Method == http.MethodPost && caller.ID == "legacy-shared" {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	person := h.viewer(r, caller)
	if _, ok := h.scheduleWriter(w, person); !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		schedules, err := person.Schedules()
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		assets := h.scheduleAssetIDs(schedules...)
		response := make([]scheduleResponse, 0, len(schedules))
		for _, schedule := range schedules {
			response = append(response, h.scheduleRow(r, person, schedule, assets[schedule.ID]))
		}
		writeJSON(w, http.StatusOK, struct {
			Schedules []scheduleResponse `json:"schedules"`
		}{response})
	case http.MethodPost:
		if caller.Role != "submitter" && (caller.Role != "operator" || caller.ID == "legacy-shared") {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		h.createSchedule(w, r, person, false)
	default:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
	}
}
func (h *Handler) handleScheduleRuns(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	if (caller.Role != "submitter" && caller.Role != "operator") || id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	query, err := parseScheduleRunsQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	page, err := h.viewer(r, caller).ScheduleRuns(id, query.beforeSequence, query.limit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	runs := make([]scheduleRunResponse, 0, len(page.Runs))
	for _, run := range page.Runs {
		runs = append(runs, scheduleRunView(run))
	}
	response := struct {
		Runs       []scheduleRunResponse `json:"runs"`
		HasMore    bool                  `json:"has_more"`
		NextBefore uint64                `json:"next_before_sequence,omitempty"`
	}{Runs: runs, HasMore: page.HasMore}
	if page.HasMore {
		response.NextBefore = page.NextBefore
	}
	writeJSON(w, http.StatusOK, response)
}

// handleScheduleRun starts one run of the schedule now. It uses the same
// admission path as a timed occurrence, so it makes a ticket too.
func (h *Handler) handleScheduleRun(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	if (caller.Role != "submitter" && caller.Role != "operator") || caller.ID == "legacy-shared" || id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	person := h.viewer(r, caller)
	changes, ok := h.scheduleWriter(w, person)
	if !ok {
		return
	}
	if !h.AcceptsWork() {
		// A teammate's ticket needs no agent. Every other answer is the same, so it tells nothing about the schedule.
		schedule, err := person.Schedule(id)
		if err != nil || schedule.Assignee.Kind != "person" {
			writeExecutionNotReady(w)
			return
		}
	}
	run, err := changes.RunNow(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, scheduleRunView(run))
}

func (h *Handler) handleScheduleHistory(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	if (caller.Role != "submitter" && caller.Role != "operator") || id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	query, err := parseScheduleHistoryQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	page, err := h.viewer(r, caller).ScheduleHistory(id, query.afterRevision, query.limit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := struct {
		Events       []restjobs.ScheduleAuditEvent `json:"events"`
		HasMore      bool                          `json:"has_more"`
		NextRevision int64                         `json:"next_revision,omitempty"`
	}{Events: page.Events, HasMore: page.HasMore}
	if page.HasMore {
		response.NextRevision = page.NextRevision
	}
	writeJSON(w, http.StatusOK, response)
}

type scheduleHistoryQuery struct {
	afterRevision int64
	limit         int
}

type scheduleRunsQuery struct {
	beforeSequence uint64
	limit          int
}

func parseScheduleRunsQuery(r *http.Request) (scheduleRunsQuery, error) {
	query := scheduleRunsQuery{limit: restjobs.DefaultScheduleHistoryLimit}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return scheduleRunsQuery{}, restjobs.ErrInvalidInput
	}
	for key, entries := range values {
		if (key != "before_sequence" && key != "limit") || len(entries) != 1 {
			return scheduleRunsQuery{}, restjobs.ErrInvalidInput
		}
	}
	if value, exists := values["before_sequence"]; exists {
		parsed, parseErr := strconv.ParseUint(value[0], 10, 64)
		if parseErr != nil || parsed == 0 || parsed > 1<<63-1 || strconv.FormatUint(parsed, 10) != value[0] {
			return scheduleRunsQuery{}, restjobs.ErrInvalidInput
		}
		query.beforeSequence = parsed
	}
	if value, exists := values["limit"]; exists {
		parsed, parseErr := strconv.Atoi(value[0])
		if parseErr != nil || parsed < 1 || parsed > restjobs.MaxScheduleHistoryLimit {
			return scheduleRunsQuery{}, restjobs.ErrInvalidInput
		}
		query.limit = parsed
	}
	return query, nil
}

func parseScheduleHistoryQuery(r *http.Request) (scheduleHistoryQuery, error) {
	query := scheduleHistoryQuery{limit: restjobs.DefaultScheduleHistoryLimit}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return scheduleHistoryQuery{}, restjobs.ErrInvalidInput
	}
	for key, entries := range values {
		if (key != "after_revision" && key != "limit") || len(entries) != 1 {
			return scheduleHistoryQuery{}, restjobs.ErrInvalidInput
		}
	}
	if value, exists := values["after_revision"]; exists {
		parsed, parseErr := strconv.ParseInt(value[0], 10, 64)
		if parseErr != nil || parsed < 0 || strconv.FormatInt(parsed, 10) != value[0] {
			return scheduleHistoryQuery{}, restjobs.ErrInvalidInput
		}
		query.afterRevision = parsed
	}
	if value, exists := values["limit"]; exists {
		parsed, parseErr := strconv.Atoi(value[0])
		if parseErr != nil || parsed < 1 || parsed > restjobs.MaxScheduleHistoryLimit {
			return scheduleHistoryQuery{}, restjobs.ErrInvalidInput
		}
		query.limit = parsed
	}
	return query, nil
}

func (h *Handler) handleSchedule(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	if (caller.Role != "submitter" && caller.Role != "operator") || id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	person := h.viewer(r, caller)
	changes, ok := h.scheduleWriter(w, person)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		if strings.HasSuffix(id, "/history") {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		schedule, err := person.Schedule(id)
		if err != nil {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		setScheduleETag(w, schedule)
		writeJSON(w, http.StatusOK, h.scheduleView(r, person, schedule))
	case http.MethodPatch:
		h.mutateSchedule(w, r, id, person, changes)
	case http.MethodDelete:
		h.removeSchedule(w, r, id, changes)
	case http.MethodOptions:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPatch+", "+http.MethodDelete)
	default:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPatch+", "+http.MethodDelete)
	}
}
func (h *Handler) createSchedule(w http.ResponseWriter, r *http.Request, person viewer, dashboard bool) {
	changes, ok := h.scheduleWriter(w, person)
	if !ok {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var body struct {
		Cron       string          `json:"cron"`
		TimeZone   string          `json:"time_zone"`
		Repository string          `json:"repository"`
		Task       string          `json:"task"`
		Assignee   json.RawMessage `json:"assignee"`
	}
	if !decodeScheduleJSON(w, r, h.config.MaxRequestBodyBytes, &body) {
		return
	}
	assignee, valid := h.scheduleAssignee(w, r, person, body.Repository, body.Assignee)
	if !valid {
		return
	}
	if (assignee == nil || assignee.Kind != "person") && !h.AcceptsWork() {
		writeExecutionNotReady(w)
		return
	}
	if err := restjobs.ValidateScheduleCron(body.Cron); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cron", "Cron must be a valid five-field expression.")
		return
	}
	if !validScheduleZone(w, body.TimeZone) {
		return
	}
	if !person.CanStartIn(strings.TrimSpace(body.Repository)) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	schedule, replayed, err := changes.Create(keys[0], restjobs.ScheduleInput{Assignee: assignee, Cron: body.Cron, TimeZone: body.TimeZone, Repository: body.Repository, Task: body.Task})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	setScheduleETag(w, schedule)
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	if dashboard {
		projected := dashboardScheduleResponse{
			AssetID: h.scheduleAssetIDs(schedule)[schedule.ID], Assignee: schedule.Assignee, NeedsAssignee: h.scheduleNeedsAssignee(r, schedule), ID: schedule.ID, Cron: schedule.Cron, TimeZone: schedule.TimeZone, Status: schedule.Status, Revision: schedule.Revision,
			PauseReason: schedule.PauseReason.Reason(), NextRunAt: schedule.NextRunAt(), Pending: schedule.PendingOccurrence(), Skipped: schedule.SkippedOccurrences(), OpenThreadID: person.OpenScheduleTicket(r.Context(), schedule),
			CreatedAt: schedule.CreatedAt, UpdatedAt: schedule.UpdatedAt, UpdatedBy: h.changerName(restjobs.Changer{Kind: restjobs.ChangerPerson, ID: schedule.UpdatedBy}, person.caller.ID),
		}
		writeJSON(w, status, struct {
			Schedule dashboardScheduleResponse `json:"schedule"`
			Replayed bool                      `json:"replayed"`
		}{projected, replayed})
		return
	}
	writeJSON(w, status, struct {
		Schedule scheduleResponse `json:"schedule"`
		Replayed bool             `json:"replayed"`
	}{h.scheduleView(r, person, schedule), replayed})
}

// validScheduleZone allows no zone too: a new schedule is then on UTC, and an edited one keeps its own.
func validScheduleZone(w http.ResponseWriter, name string) bool {
	if name == "" || restjobs.ValidateScheduleZone(name) == nil {
		return true
	}
	writeError(w, http.StatusBadRequest, "invalid_time_zone", "Give a time zone by its name, such as Europe/London.")
	return false
}

func (h *Handler) mutateSchedule(w http.ResponseWriter, r *http.Request, id string, person viewer, changes scheduleChanges) {
	revision, ok := scheduleIfMatch(w, r)
	if !ok {
		return
	}
	var body struct {
		Action     string          `json:"action"`
		Cron       string          `json:"cron"`
		TimeZone   string          `json:"time_zone"`
		Repository string          `json:"repository"`
		Task       string          `json:"task"`
		Assignee   json.RawMessage `json:"assignee"`
	}
	if !decodeScheduleJSON(w, r, h.config.MaxRequestBodyBytes, &body) {
		return
	}
	assignee, valid := h.scheduleAssignee(w, r, person, body.Repository, body.Assignee)
	if !valid {
		return
	}
	mutation := restjobs.ScheduleMutation(body.Action)
	var input *restjobs.ScheduleInput
	switch mutation {
	case restjobs.SchedulePause, restjobs.ScheduleResume:
		if assignee != nil || body.Cron != "" || body.TimeZone != "" || body.Repository != "" || body.Task != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	case restjobs.ScheduleEdit:
		if err := restjobs.ValidateScheduleCron(body.Cron); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_cron", "Cron must be a valid five-field expression.")
			return
		}
		if !validScheduleZone(w, body.TimeZone) {
			return
		}
		if !person.CanStartIn(strings.TrimSpace(body.Repository)) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		if assignee == nil && !h.keepsScheduleAssignee(r, person, id, strings.TrimSpace(body.Repository)) {
			writeScheduleAssigneeRefused(w)
			return
		}
		input = &restjobs.ScheduleInput{Assignee: assignee, Cron: body.Cron, TimeZone: body.TimeZone, Repository: body.Repository, Task: body.Task}
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	schedule, err := changes.Mutate(id, revision, mutation, input)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	setScheduleETag(w, schedule)
	writeJSON(w, http.StatusOK, h.scheduleView(r, person, schedule))
}
func (h *Handler) removeSchedule(w http.ResponseWriter, r *http.Request, id string, changes scheduleChanges) {
	revision, ok := scheduleIfMatch(w, r)
	if !ok {
		return
	}
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	schedule, err := changes.Mutate(id, revision, restjobs.ScheduleRemove, nil)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	setScheduleETag(w, schedule)
	writeJSON(w, http.StatusOK, h.scheduleView(r, changes.person, schedule))
}
func scheduleIfMatch(w http.ResponseWriter, r *http.Request) (int64, bool) {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		writeError(w, http.StatusPreconditionRequired, "precondition_required", "A strong If-Match revision is required.")
		return 0, false
	}
	if len(values) != 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return 0, false
	}
	value := values[0]
	if len(value) < 3 || value[0] != '"' || value[len(value)-1] != '"' {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return 0, false
	}
	revision, err := strconv.ParseInt(value[1:len(value)-1], 10, 64)
	if err != nil || revision < 1 || strconv.FormatInt(revision, 10) != value[1:len(value)-1] {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return 0, false
	}
	return revision, true
}
func setScheduleETag(w http.ResponseWriter, schedule restjobs.Schedule) {
	w.Header().Set("ETag", "\""+strconv.FormatInt(schedule.Revision, 10)+"\"")
}
func decodeScheduleJSON(w http.ResponseWriter, r *http.Request, max int, destination any) bool {
	contentTypes := r.Header.Values("Content-Type")
	mediaType := ""
	var err error
	if len(contentTypes) == 1 {
		mediaType, _, err = mime.ParseMediaType(contentTypes[0])
	} else {
		err = errors.New("invalid content type")
	}
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(max)))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return false
	}
	if err = validateJSONShape(body); err != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return false
	}
	allowed := map[string]bool{"cron": true, "time_zone": true, "repository": true, "task": true, "action": true, "assignee": true}
	for name := range fields {
		if !allowed[name] {
			writeError(w, http.StatusBadRequest, "unknown_field", "Request contains an unsupported field.")
			return false
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(destination) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return false
	}
	return true
}

// keepsScheduleAssignee is false when an edit moves the schedule to a project its person may not open. Someone who was
// removed stays on it until another is chosen.
func (h *Handler) keepsScheduleAssignee(r *http.Request, person viewer, id, alias string) bool {
	schedule, err := person.Schedule(id)
	if err != nil || schedule.Assignee.Kind != "person" || schedule.Repository == alias {
		return true
	}
	_, enabled := h.enabledPerson(schedule.Assignee.Owner)
	return !enabled || h.assignableOwner(r, schedule.Assignee.Owner, alias)
}

func writeScheduleAssigneeRefused(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, "invalid_request", "Choose an agent or a person.")
}

func (h *Handler) scheduleAssignee(w http.ResponseWriter, r *http.Request, person viewer, alias string, raw json.RawMessage) (*restjobs.ScheduleAssignee, bool) {
	if raw == nil {
		return nil, true
	}
	if alias = strings.TrimSpace(alias); !person.CanOpen(alias) {
		alias = "" // The answer about the assignee must not tell that the project exists.
	}
	var a restjobs.ScheduleAssignee
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&a) != nil || !a.Valid() || a.Kind == "person" && !h.assignableOwner(r, a.Owner, alias) {
		writeScheduleAssigneeRefused(w)
		return nil, false
	}
	if a.Kind == "agent" {
		if message := h.agentChoiceError(a.Agent); message != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", message)
			return nil, false
		}
	}
	return &a, true
}
