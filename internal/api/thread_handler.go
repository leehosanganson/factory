package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
)

// notificationResponse is a notice with the title of its Thread, while the caller may still open it.
type notificationResponse struct {
	restjobs.ThreadNotification
	Title string `json:"title,omitempty"`
}

type notificationPageResponse struct {
	Notifications []notificationResponse `json:"notifications"`
	HasMore       bool                   `json:"has_more"`
	NextCursor    int64                  `json:"next_cursor,omitempty"`
}

func (h *Handler) listNotifications(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	query := r.URL.Query()
	for key, values := range query {
		if (key != "limit" && key != "before") || len(values) != 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	limit := restjobs.DefaultNotificationListLimit
	if raw, exists := query["limit"]; exists {
		parsed, err := strconv.Atoi(raw[0])
		if err != nil || parsed < 1 || parsed > restjobs.MaxNotificationListLimit {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		limit = parsed
	}
	var before int64
	if raw, exists := query["before"]; exists {
		parsed, err := strconv.ParseInt(raw[0], 10, 64)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		before = parsed
	}
	person := h.viewer(r, caller)
	page, err := person.Notices(r.Context(), before, limit)
	if errors.Is(err, errNotificationsUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "notifications_unavailable", "Notifications are unavailable.")
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := notificationPageResponse{Notifications: make([]notificationResponse, 0, len(page.Notifications)), HasMore: page.HasMore, NextCursor: page.NextCursor}
	titles := make(map[string]string, len(page.Notifications))
	for _, notice := range page.Notifications {
		title, read := titles[notice.ThreadID]
		if !read {
			// A Thread the caller may not open, or that is gone, keeps its notice without a title.
			if snapshot, _, err := person.Thread(notice.ThreadID); err == nil {
				title = restjobs.SnapshotTitle(snapshot)
			}
			titles[notice.ThreadID] = title
		}
		response.Notifications = append(response.Notifications, notificationResponse{ThreadNotification: notice, Title: title})
	}
	writeJSON(w, http.StatusOK, response)
}

// threadListRow is a Thread listed for an API token caller.
type threadListRow struct {
	restjobs.ThreadSummary
	AssetID string `json:"asset_id,omitempty"`
}

type threadListPage struct {
	Threads          []threadListRow `json:"threads"`
	SnapshotSequence uint64          `json:"snapshot_sequence"`
	NextSequence     uint64          `json:"next_sequence,omitempty"`
	HasMore          bool            `json:"has_more"`
}

func (h *Handler) listThreads(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if r.URL.Query().Has("cursor") || r.URL.Query().Has("scope") {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	query, err := parseThreadListQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	page, err := h.viewer(r, caller).OwnThreads(ctx, query.before, query.snapshot, query.limit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if err := h.viewer(r, caller).fillBlockers(ctx, page.Threads); err != nil {
		h.writeManagerError(w, err)
		return
	}
	if isDashboardOperator(r) {
		writeJSON(w, http.StatusOK, dashboardThreadPage{SupportsBacklog: true, Threads: h.projectDashboardThreadSummaries(page.Threads, caller.ID), SnapshotSequence: page.SnapshotSequence, NextSequence: page.NextSequence, HasMore: page.HasMore})
		return
	}
	assets := h.ticketAssetIDs(page.Threads)
	rows := make([]threadListRow, len(page.Threads))
	for i, summary := range page.Threads {
		summary.State = restjobs.DeriveThreadState(summary)
		rows[i] = threadListRow{ThreadSummary: summary, AssetID: assets[summary.ID]}
	}
	writeJSON(w, http.StatusOK, threadListPage{Threads: rows, SnapshotSequence: page.SnapshotSequence, NextSequence: page.NextSequence, HasMore: page.HasMore})
}

func (h *Handler) listThreadsForPrincipal(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	principalID := caller.ID
	if _, hasBefore := r.URL.Query()["before_sequence"]; hasBefore {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if _, hasSnapshot := r.URL.Query()["snapshot_sequence"]; hasSnapshot {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for key := range r.URL.Query() {
		if key != "limit" && key != "cursor" && key != "scope" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	query, err := parseThreadListQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	// scope=project lists every request in the projects this submitter may read;
	// its cursors are kept apart from the caller's own listing.
	projectScope := query.scope == "project"
	if projectScope && !isDashboardSubmitter(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	kind := "thread"
	if projectScope {
		kind = "project-thread"
	}
	if raw, exists := r.URL.Query()["cursor"]; exists {
		state, ok := h.lookupSubmitterCursorKind(raw[0], principalID, kind)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		query.before, query.snapshot = state.after, state.snapshot
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	person := h.viewer(r, caller)
	var page restjobs.ThreadPage
	if projectScope {
		page, err = person.ProjectThreads(ctx, query.before, query.snapshot, query.limit)
	} else {
		page, err = person.OwnThreads(ctx, query.before, query.snapshot, query.limit)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if err := person.fillBlockers(ctx, page.Threads); err != nil {
		h.writeManagerError(w, err)
		return
	}
	cursor := ""
	if page.HasMore {
		var ok bool
		cursor, ok = h.storeSubmitterCursorKind(principalID, kind, page.NextSequence, page.SnapshotSequence)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "cursor_capacity", "Pagination capacity is full.")
			return
		}
	}
	if projectScope {
		assets := h.ticketAssetIDs(page.Threads)
		rows := make([]teammateThreadRow, 0, len(page.Threads))
		for _, thread := range page.Threads {
			rows = append(rows, h.projectTeammateThreadRow(thread, principalID, assets[thread.ID]))
		}
		writeJSON(w, http.StatusOK, teammateThreadPage{Threads: rows, HasMore: page.HasMore, NextCursor: cursor})
		return
	}
	writeJSON(w, http.StatusOK, submitterThreadPage{SupportsBacklog: true, Threads: h.projectDashboardThreadSummaries(page.Threads, principalID), HasMore: page.HasMore, NextCursor: cursor})
}

type threadListQuery struct {
	before   uint64
	snapshot uint64
	limit    int
	// scope is "project" for a submitter's project listing; empty for the default.
	scope string
}

func parseThreadListQuery(r *http.Request) (threadListQuery, error) {
	query := threadListQuery{limit: restjobs.DefaultThreadListLimit}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return threadListQuery{}, restjobs.ErrInvalidInput
	}
	for key, entries := range values {
		if (key != "limit" && key != "before_sequence" && key != "snapshot_sequence" && key != "cursor" && key != "scope") || len(entries) != 1 || entries[0] == "" {
			return threadListQuery{}, restjobs.ErrInvalidInput
		}
	}
	if value, exists := values["scope"]; exists {
		if value[0] != "project" {
			return threadListQuery{}, restjobs.ErrInvalidInput
		}
		query.scope = value[0]
	}
	if value, exists := values["limit"]; exists {
		parsed, err := strconv.Atoi(value[0])
		if err != nil || parsed < 1 || parsed > restjobs.MaxThreadListLimit {
			return threadListQuery{}, restjobs.ErrInvalidInput
		}
		query.limit = parsed
	}
	if value, exists := values["cursor"]; exists {
		// Cursor resolution is handled by the caller because it is principal-bound.
		if value[0] == "" {
			return threadListQuery{}, restjobs.ErrInvalidInput
		}
	}
	for key, target := range map[string]*uint64{"before_sequence": &query.before, "snapshot_sequence": &query.snapshot} {
		if value, exists := values[key]; exists {
			parsed, err := strconv.ParseUint(value[0], 10, 64)
			if err != nil || parsed == 0 {
				return threadListQuery{}, restjobs.ErrInvalidInput
			}
			*target = parsed
		}
	}
	_, hasBefore := values["before_sequence"]
	_, hasSnapshot := values["snapshot_sequence"]
	if hasBefore != hasSnapshot || values.Has("cursor") && hasBefore {
		return threadListQuery{}, restjobs.ErrInvalidInput
	}
	return query, nil
}

func (h *Handler) completeThread(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	person := h.viewer(r, caller)
	threadStore, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	latest := ""
	if _, agent := actingAgent(r); agent {
		if latest, ok = h.agentMayComplete(w, person, threadID); !ok {
			return
		}
	}
	if h.folders != nil && h.folders.approving(threadID) {
		if caller.Role != "operator" {
			if _, err := person.OwnThread(threadID); err != nil {
				h.writeManagerError(w, err)
				return
			}
		}
		writeError(w, http.StatusConflict, "merge_in_progress", "Wait for the project change to finish before closing this request.")
		return
	}
	snapshot, err := threadStore.CompleteLatestThreadAs(threadID, caller.ID, caller.Role == "operator", latest)
	if err != nil {
		switch {
		case errors.Is(err, restjobs.ErrThreadClosed):
			writeError(w, http.StatusConflict, "thread_closed", "Thread is already completed.")
		case latest != "" && errors.Is(err, restjobs.ErrNotFound):
			writeError(w, http.StatusConflict, "thread_changed", "This ticket changed meanwhile. Read it again.")
		default:
			h.writeManagerError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, h.completedThreadView(r, snapshot, caller))
}

type addThreadJobResponse struct {
	Thread   restjobs.Thread   `json:"thread"`
	Job      restjobs.Snapshot `json:"job"`
	Replayed bool              `json:"replayed"`
}

// inheritedAgent is the agent a follow-up takes when its body omits "agent": the agent assigned
// to the Thread when one is, or else the explicit choice the Thread's latest Job carried. An
// Automatic run or assignment never pins a name, and a choice the Controller no longer knows
// falls back to Automatic instead of stranding the follow-up.
func (h *Handler) inheritedAgent(threadID string, person viewer) string {
	thread, err := person.OwnThread(threadID)
	if err != nil {
		return ""
	}
	return h.followupAgent(thread)
}

func (h *Handler) followupAgent(thread restjobs.ThreadSnapshot) string {
	name := thread.Thread.Agent
	thread = thread.Current()
	if thread.StepTurn() == restjobs.AgentTurn {
		name = thread.Steps[len(thread.Steps)-1].Agent
	}
	if name == restjobs.AgentAutomatic {
		return ""
	}
	if name == "" && thread.StepTurn() == "" && len(thread.Jobs) > 0 {
		last := thread.Jobs[len(thread.Jobs)-1]
		name = last.Request.Agent
	}
	if h.agentChoiceError(name) != "" {
		return ""
	}
	return name
}

func (h *Handler) addThreadJob(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	person := h.viewer(r, caller)
	threadStore, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	contentTypes := r.Header.Values("Content-Type")
	if len(contentTypes) != 1 {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	mediaType, _, err := mime.ParseMediaType(contentTypes[0])
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(h.config.MaxRequestBodyBytes)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		}
		return
	}
	if !utf8.Valid(body) || validateJSONShape(body) != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	for name := range fields {
		if name != "repository" && name != "task" && name != "agent" && name != "no_publish" && name != "update_of" {
			writeError(w, http.StatusBadRequest, "unknown_field", "Request contains an unsupported field.")
			return
		}
	}
	var request restjobs.Request
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	request.Repository = strings.TrimSpace(request.Repository)
	if !restjobs.ValidAgentName(request.Agent) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if message := h.agentChoiceError(request.Agent); message != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", message)
		return
	}
	if len(request.Task) > h.config.MaxTaskBytes {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if !person.CanStartIn(request.Repository) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	principalID := caller.ID
	current, err := person.OwnThread(threadID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if string(fields["no_publish"]) == "null" || request.NoPublish && (request.UpdateOf != "" || h.noPublishUnavailable(r, request.Repository)) {
		writeError(w, 400, "invalid_request", "Use no_publish only for a new run on a code project.")
		return
	}
	if _, update := fields["update_of"]; update {
		var valid bool
		for _, source := range current.Jobs {
			if source.ID == request.UpdateOf && source.Worker != nil && source.Request.Repository == request.Repository && source.Provider != nil && source.Provider.Provider == restjobs.ProviderGitHub && source.Status == restjobs.StatusSucceeded {
				valid = true
				break
			}
		}
		if !valid || request.Agent != "" {
			writeError(w, 400, "invalid_request", "This result cannot be updated.")
			return
		}
	}
	if _, named := fields["agent"]; !named {
		request.AgentOmitted = true
		request.Agent = h.followupAgent(current)
	}
	if version := r.Header.Get("Factory-Issue-Version"); version != "" {
		// Start again carries no task. Older pages copied the last specification.
		if jobs := current.Current().Jobs; current.Thread.GitHub != nil && len(jobs) > 0 && request.UpdateOf == "" {
			last := jobs[len(jobs)-1]
			if _, sent := fields["task"]; !sent || (last.Status == restjobs.StatusFailed || last.Status == restjobs.StatusCanceled) && request.Task == last.Request.Task {
				request.Task = current.Thread.Task
			}
		}
		request.IssueVersion, ok = h.issueReview(w, r, person, current, version)
		if !ok {
			return
		}
	}
	if request.UpdateOf == "" {
		if jobs := current.Current().Jobs; len(jobs) > 0 {
			last := jobs[len(jobs)-1]
			if last.Request.NoPublish && (last.AwaitingAnswer() || (last.Status == restjobs.StatusFailed || last.Status == restjobs.StatusCanceled) && last.Request.Task == strings.TrimSpace(request.Task)) {
				request.NoPublish = true
			}
		}
		if request.NoPublish && len(current.Steps) > 0 {
			writeError(w, 400, "invalid_request", "A build and check cannot skip publication.")
			return
		}
	}
	snapshot, job, replayed, err := threadStore.AdmitThreadJobAs(threadID, keys[0], principalID, request)
	if errors.Is(err, restjobs.ErrInvalidTransition) {
		writeError(w, http.StatusConflict, "step_changed", "The step changed. Refresh the ticket.")
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if isDashboardOperator(r) || isDashboardSubmitter(r) {
		writeJSON(w, http.StatusAccepted, dashboardThreadAppendResponse{Thread: h.projectDashboardThread(snapshot, caller.ID), Job: projectDashboardThreadJob(job), Replayed: replayed})
		return
	}
	writeJSON(w, http.StatusAccepted, addThreadJobResponse{Thread: snapshot.Thread, Job: job, Replayed: replayed})
}
