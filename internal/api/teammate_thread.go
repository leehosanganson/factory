package restapi

import (
	restserver "github.com/leehosanganson/factory/internal/server"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// teammateThreadRow is a Thread listed in a project for a caller who may read but
// not own it. Mine marks the Threads the caller created or is assigned, which open
// with controls.
type teammateThreadRow struct {
	dashboardThreadResponse
	Mine bool `json:"mine"`
}

type teammateThreadPage struct {
	Threads    []teammateThreadRow `json:"threads"`
	HasMore    bool                `json:"has_more"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// teammateThreadJobResponse is the part of a Job a teammate may see: the pull
// request and What changed, plus the check results that go with them. Replies,
// agent fields, controls, progress and worker details stay with the submitter.
// AwaitingAnswer is only for the person the Thread is assigned to, who may answer it.
type teammateThreadJobResponse struct {
	Proof            []restjobs.Proof               `json:"proof,omitempty"`
	Steps            []restjobs.Step                `json:"steps,omitempty"`
	Delivery         *deliveryView                  `json:"delivery,omitempty"`
	FailureReason    string                         `json:"failure_reason,omitempty"`
	CanAccept        bool                           `json:"can_accept,omitempty"`
	FolderResult     *FolderResult                  `json:"folder_result,omitempty"`
	ID               string                         `json:"id"`
	Status           restjobs.Status                `json:"status"`
	CreatedAt        time.Time                      `json:"created_at"`
	UpdatedAt        time.Time                      `json:"updated_at"`
	Verification     *restjobs.VerificationEvidence `json:"verification,omitempty"`
	PullRequest      *ownerPullRequest              `json:"pull_request,omitempty"`
	Changes          []restjobs.ChangedFile         `json:"changes,omitempty"`
	ChangesTruncated bool                           `json:"changes_truncated,omitempty"`
	// Notes are the project's notes the run was given, from the notebooks the reader may open.
	Notes      []restjobs.RunNote `json:"notes,omitempty"`
	NotesTotal int                `json:"notes_total,omitempty"`
	// Interrupted is true while a running Job that a restart cut off waits for an operator.
	Interrupted    bool                     `json:"interrupted,omitempty"`
	AwaitingAnswer *restjobs.AwaitingAnswer `json:"awaiting_answer,omitempty"`
}

// teammateThreadDetailResponse is a Thread a teammate can read. ReadOnly is always true.
type teammateThreadDetailResponse struct {
	criteriaFields
	Thread   teammateThreadRow           `json:"thread"`
	Jobs     []teammateThreadJobResponse `json:"jobs"`
	ReadOnly bool                        `json:"read_only"`
	Goal     *goalRef                    `json:"goal,omitempty"`
	Assets   []any                       `json:"assets,omitempty"`
}

func (h *Handler) projectTeammateThreadRow(thread restjobs.ThreadSummary, callerID, assetID string) teammateThreadRow {
	mine := thread.Submitter == callerID
	holds := restjobs.HoldsThread(callerID, thread.Submitter, thread.Owner)
	row := dashboardThreadResponse{BlockerFields: thread.BlockerFields, AssetID: assetID, ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt, StartedAt: thread.StartedAt, Completed: thread.CompletedAt, Title: thread.Title, threadCheckFields: summaryCheck(thread), threadOwnerFields: h.threadOwner(thread.Owner, callerID), threadDueDateFields: threadDueDateFields{DueDate: thread.DueDate, StartDate: thread.StartDate}, threadBoardFields: summaryBoardFields(thread)}
	if thread.GitHub != nil {
		row.GitHubNumber = thread.GitHub.Number
	}
	row.Project = thread.Repository
	h.setTicketFields(&row, thread.Task, thread.Agent, holds)
	if !holds {
		row.Status = restjobs.TeammateThreadStatus(thread.Status)
	}
	if holds {
		row.UpdatedBy = h.changerName(thread.UpdatedBy, callerID)
	}
	h.setLatestJob(&row, thread, callerID, mine, holds)
	return teammateThreadRow{dashboardThreadResponse: row, Mine: holds}
}

func (h *Handler) projectTeammateThreadDetail(snapshot restjobs.ThreadSnapshot, callerID string) teammateThreadDetailResponse {
	jobs := make([]teammateThreadJobResponse, 0, len(snapshot.Jobs))
	folderJob, folder := h.threadFolderResult(h.ticketReview(snapshot, restserver.Principal{ID: callerID}))
	newest := snapshot.NewestInLines()
	for _, job := range snapshot.Jobs {
		projected := projectTeammateThreadJob(job, newest[job.ID])
		h.showCheckComputer(projected.Verification, job.Worker, false)
		projected.Interrupted = h.interrupted(job)
		if job.ID == folderJob && restjobs.HoldsThread(callerID, snapshot.Thread.Submitter, snapshot.Thread.Owner) {
			projected.FolderResult = folder
		}
		jobs = append(jobs, projected)
	}
	summary := restjobs.SummarizeThread(snapshot)
	row := teammateThreadRow{
		dashboardThreadResponse: dashboardThreadResponse{
			BlockerFields: snapshot.Thread.BlockerFields,
			AssetID:       h.ticketAssetID(snapshot.Thread.ID), ID: snapshot.Thread.ID, Via: snapshot.Thread.Via, ViaFor: h.filedFor(snapshot.Thread), Status: restjobs.TeammateThreadStatus(snapshot.Thread.Status), CreatedAt: snapshot.Thread.CreatedAt, UpdatedAt: snapshot.Thread.UpdatedAt,
			StartedAt: snapshot.Thread.StartedAt, Completed: snapshot.Thread.CompletedAt, Title: summary.Title, threadCheckFields: summaryCheck(summary),
			threadOwnerFields:   h.threadOwner(snapshot.Thread.Owner, callerID),
			threadDueDateFields: threadDueDateFields{DueDate: snapshot.Thread.DueDate, StartDate: snapshot.Thread.StartDate},
			threadBoardFields:   boardFields(snapshot.Thread),
		},
	}
	row.GitHub = snapshot.Thread.GitHub
	if row.GitHub != nil {
		row.GitHubNumber = row.GitHub.Number
	}
	row.Project = restjobs.ThreadRepository(snapshot)
	h.setLatestJob(&row.dashboardThreadResponse, summary, callerID, false, false)
	h.setTicketFields(&row.dashboardThreadResponse, "", snapshot.Thread.Agent, false)
	return teammateThreadDetailResponse{Thread: row, Jobs: jobs, ReadOnly: true}
}

// projectTeammateThreadJob mirrors the owner's rules for What changed and the
// pull request: changes appear once the Job is terminal, and the pull request
// appears only after the Job succeeded. The latest Job awaiting the owner's answer
// reads as running, with no verification, changes or pull request, so the Job
// status agrees with the Thread status and hints at nothing.
func projectTeammateThreadJob(job restjobs.Snapshot, latest bool) teammateThreadJobResponse {
	if latest && job.AwaitingAnswer() {
		return teammateThreadJobResponse{ID: job.ID, Status: restjobs.StatusRunning, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt}
	}
	result := teammateThreadJobResponse{Steps: job.Steps, ID: job.ID, FailureReason: job.Failure().Reason(), Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Verification: terminalVerification(job)}
	if job.Status.Terminal() && job.Verification != nil {
		result.Changes, result.ChangesTruncated = job.Verification.Changes, job.Verification.ChangesTruncated
		result.Notes, result.NotesTotal = job.Verification.Notes, job.Verification.NotesTotal()
	}
	if job.Status == restjobs.StatusSucceeded && job.Provider != nil && job.Provider.URL != "" {
		result.PullRequest = &ownerPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
	}
	return result
}
