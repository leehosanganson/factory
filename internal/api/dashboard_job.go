package restapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type dashboardJobDetail struct {
	CloseCheckFailed      bool                           `json:"close_check_failed,omitempty"`
	CanClose              bool                           `json:"can_close,omitempty"`
	Agent                 string                         `json:"agent,omitempty"`
	ID                    string                         `json:"id"`
	Submitter             string                         `json:"submitted_by"`
	Status                restjobs.Status                `json:"status"`
	CancellationRequested bool                           `json:"cancellation_requested,omitempty"`
	CreatedAt             time.Time                      `json:"created_at"`
	UpdatedAt             time.Time                      `json:"updated_at"`
	Provider              *restjobs.ProviderOutcome      `json:"provider,omitempty"`
	Verification          *restjobs.VerificationEvidence `json:"verification,omitempty"`
	Worker                *restjobs.WorkerSummary        `json:"worker,omitempty"`
	Progress              *restjobs.ProgressSummary      `json:"progress,omitempty"`
	RecoveryState         string                         `json:"recovery_state"`
	// FolderResult names the projects-folder branch that holds this job's result, when it has one.
	FolderResult *FolderResult `json:"folder_result,omitempty"`
	// Title is the task's first line, set only when the operator sent the request; see dashboardJobRow.
	Title         string `json:"title,omitempty"`
	SubmitterName string `json:"submitter_name"`
}

// dashboardJobRow is a Recent requests row for the dashboard operator. Title is the
// task's first line and is set only on the operator's own requests, because the task
// stays owner-only. SubmitterName names who sent the request, so rows stay apart.
type dashboardJobRow struct {
	ID            string          `json:"id"`
	Status        restjobs.Status `json:"status"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Title         string          `json:"title,omitempty"`
	SubmitterName string          `json:"submitter_name"`
	// RequestStatus is the request's own status, as the board shows it. Only the newest run of a request
	// carries it; an older run is a plain finished run. It never says what the agent asked.
	RequestStatus restjobs.ThreadStatus `json:"request_status,omitempty"`
	RequestClosed bool                  `json:"request_closed,omitempty"`
}

type dashboardJobPage struct {
	Jobs             []dashboardJobRow `json:"jobs"`
	SnapshotSequence uint64            `json:"snapshot_sequence"`
	NextSequence     uint64            `json:"next_sequence,omitempty"`
	HasMore          bool              `json:"has_more"`
}

func (h *Handler) projectDashboardJobPage(page restjobs.JobPage, operatorID string) dashboardJobPage {
	rows := make([]dashboardJobRow, 0, len(page.Jobs))
	for _, job := range page.Jobs {
		row := dashboardJobRow{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, SubmitterName: h.PersonName(job.Submitter), RequestStatus: job.RequestStatus, RequestClosed: job.RequestClosed}
		if operatorID != "" && job.Submitter == operatorID {
			row.Title = job.Title
		}
		rows = append(rows, row)
	}
	return dashboardJobPage{Jobs: rows, SnapshotSequence: page.SnapshotSequence, NextSequence: page.NextSequence, HasMore: page.HasMore}
}

func (h *Handler) writeDashboardJob(w http.ResponseWriter, ctx context.Context, job restjobs.Snapshot, operatorID string) {
	state := "unavailable"
	if reader, ok := h.manager.(restjobs.RecoveryReader); ok {
		if status, needed, err := reader.ReadRecoveryNeeded(ctx, job.ID); err == nil && status == job.Status {
			state = "not_needed"
			if needed {
				state = "needs_operator"
			}
		}
	}
	// Read the folder result before the change list is stripped below; it needs the changes.
	folderResult := h.folderResultFor(job)
	if job.Verification != nil {
		evidence := *job.Verification
		evidence.Reply, evidence.ReplyTruncated, evidence.Report = "", false, nil
		evidence.Changes, evidence.ChangesTruncated = nil, false
		evidence.Notes, evidence.NotesLeftOut = nil, nil
		// What a check printed goes with the changed lines.
		evidence.Checks = restjobs.ChecksWithoutOutput(evidence.Checks)
		// Only the owner sees where the job ran and which service it used.
		evidence.Run = nil
		// The question the agent asked is shown only to the Thread owner's projection.
		evidence.AwaitingAnswer = nil
		job.Verification = &evidence
	}
	detail := dashboardJobDetail{
		ID: job.ID, Submitter: job.Submitter, Status: job.Status, CancellationRequested: job.CancellationRequested,
		CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Provider: job.Provider,
		Verification: job.Verification, Worker: job.Worker, Progress: job.Progress, RecoveryState: state,
		FolderResult: folderResult, SubmitterName: h.PersonName(job.Submitter),
	}
	if operatorID != "" && job.Submitter == operatorID {
		detail.Title = restjobs.TaskTitle(job.Request.Task)
	}
	if state == "needs_operator" {
		detail.Agent = h.interruptedAgent(job)
		if reader, ok := h.manager.(restjobs.ProviderRecoveryReader); ok && job.Provider == nil && h.config.ResolveInterrupted != nil {
			_, err := reader.ReadProviderRecovery(job.ID)
			detail.CanClose = errors.Is(err, restjobs.ErrProviderRecoveryUnavailable)
			detail.CloseCheckFailed = err != nil && !detail.CanClose
		}
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) interruptedAgent(job restjobs.Snapshot) string {
	name := job.ClaimedAgent
	if name == "" {
		name = job.Request.Agent
	}
	if name == "" || name == restjobs.AgentAutomatic {
		return ""
	}
	if label := agentLabel(name, h.agentStatuses()); label != "" {
		return label
	}
	return name
}

// The dashboard lists interrupted runs separately: a newer attempt can be healthy,
// and the interrupted one can be much older than the recent tickets window.
func (h *Handler) listInterrupted(w http.ResponseWriter, r *http.Request, v viewer) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || query.Get("interrupted") != "true" || len(query["interrupted"]) != 1 || len(query["after"]) > 1 || len(query) != 1+len(query["after"]) {
		writeError(w, 400, "invalid_request", "Request is invalid.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ids, err := v.InterruptedIDs(ctx)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	type row struct {
		ID            string    `json:"id"`
		ThreadID      string    `json:"thread_id,omitempty"`
		Title         string    `json:"title,omitempty"`
		SubmitterName string    `json:"submitter_name"`
		Agent         string    `json:"agent,omitempty"`
		Computer      string    `json:"computer,omitempty"`
		UpdatedAt     time.Time `json:"updated_at"`
	}
	page := struct {
		Jobs  []row `json:"jobs"`
		Count int   `json:"recovery_needed"`
		More  bool  `json:"has_more"`
	}{Jobs: []row{}, Count: len(ids)}
	for _, id := range ids {
		if id <= query.Get("after") {
			continue
		}
		if len(page.Jobs) == 10 {
			page.More = true
			break
		}
		job, err := v.Job(id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if job.Status != restjobs.StatusRunning {
			page.Count--
			continue
		}
		item := row{ID: id, SubmitterName: h.PersonName(job.Submitter), Agent: h.interruptedAgent(job), UpdatedAt: job.UpdatedAt}
		if job.Worker != nil {
			item.Computer = job.Worker.WorkerID
		}
		if job.Submitter == v.caller.ID {
			item.Title = restjobs.TaskTitle(job.Request.Task)
		}
		if store, err := v.threads(); err == nil {
			threadID, err := store.JobThreadID(ctx, id)
			if err != nil {
				h.writeManagerError(w, err)
				return
			}
			if threadID != "" {
				thread, err := v.OwnThread(threadID)
				if err != nil {
					h.writeManagerError(w, err)
					return
				}
				item.ThreadID = threadID
				item.Title = restjobs.SnapshotPublicTitle(thread)
				if restjobs.HoldsThread(v.caller.ID, thread.Thread.Submitter, thread.Thread.Owner) {
					item.Title = restjobs.SnapshotTitle(thread)
				}
			}
		}
		page.Jobs = append(page.Jobs, item)
	}
	writeJSON(w, http.StatusOK, page)
}

// jobSnapshotView is the job snapshot a teammate sees, plus where a folder job's result is kept.
type jobSnapshotView struct {
	restjobs.Snapshot
	FolderResult *FolderResult `json:"folder_result,omitempty"`
}

// folderResultFor returns the job's projects-folder result, or nil when it has none.
// The in-memory record carries the applied and undone hints when this Controller saw
// the publish; otherwise the result is rebuilt from the stored job.
func (h *Handler) folderResultFor(job restjobs.Snapshot) *FolderResult {
	if h.folders == nil {
		return nil
	}
	if result, ok := h.folders.resultFor(job.ID); ok {
		return &result
	}
	if result, ok := h.folders.storedFolderResult(job); ok {
		return &result
	}
	return nil
}
