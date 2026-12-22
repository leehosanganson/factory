package restapi

import (
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// canReadProject reports whether a principal may read the requests of a project
// alias. A signed-in submitter may read every project it may submit to; it can
// read but never control another submitter's request. Other roles get no project
// reads from this rule.
func (h *Handler) canReadProject(principal restserver.Principal, alias string) bool {
	return principal.Role == "submitter" && h.repositoryAllowed(alias)
}

// readableProjects lists the project aliases canReadProject accepts for a
// submitter. Callers pass only submitter principals.
func (h *Handler) readableProjects() []string {
	aliases := make([]string, 0, len(h.config.RepositoryAliases))
	for alias := range h.config.RepositoryAliases {
		aliases = append(aliases, alias)
	}
	if h.config.GitHubProjectsRemote && h.github != nil {
		unlock := h.github.lockForClaim()
		aliases = append(aliases, h.github.projectAliasesLocked()...)
		unlock()
	}
	if h.gitLinkOffered() {
		aliases = append(aliases, h.gitLinks.aliases()...)
	}
	return aliases
}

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
	CanAccept        bool                           `json:"can_accept,omitempty"`
	FolderResult     *FolderResult                  `json:"folder_result,omitempty"`
	FolderReview     bool                           `json:"folder_review,omitempty"`
	ID               string                         `json:"id"`
	Status           restjobs.Status                `json:"status"`
	CreatedAt        time.Time                      `json:"created_at"`
	UpdatedAt        time.Time                      `json:"updated_at"`
	Verification     *restjobs.VerificationEvidence `json:"verification,omitempty"`
	PullRequest      *ownerPullRequest              `json:"pull_request,omitempty"`
	Changes          []restjobs.ChangedFile         `json:"changes,omitempty"`
	ChangesTruncated bool                           `json:"changes_truncated,omitempty"`
	// Interrupted is true while a running Job that a restart cut off waits for an operator.
	Interrupted    bool                     `json:"interrupted,omitempty"`
	AwaitingAnswer *restjobs.AwaitingAnswer `json:"awaiting_answer,omitempty"`
}

// teammateThreadDetailResponse is a Thread a teammate can read. ReadOnly is always true.
type teammateThreadDetailResponse struct {
	Thread   teammateThreadRow           `json:"thread"`
	Jobs     []teammateThreadJobResponse `json:"jobs"`
	ReadOnly bool                        `json:"read_only"`
	Goal     *goalRef                    `json:"goal,omitempty"`
}

// teammateStatus is the Thread status a teammate sees. needs_answer means the owner's
// agent is waiting on the owner, so a teammate sees the request as still in progress.
// need_attention and the terminal statuses pass through unchanged.
func teammateStatus(status restjobs.ThreadStatus) restjobs.ThreadStatus {
	if status == restjobs.ThreadStatusNeedsAnswer {
		return restjobs.ThreadStatusInProgress
	}
	return status
}

func (h *Handler) projectTeammateThreadRow(thread restjobs.ThreadSummary, callerID string) teammateThreadRow {
	mine := thread.Submitter == callerID
	holds := restjobs.HoldsThread(callerID, thread.Submitter, thread.Owner)
	row := dashboardThreadResponse{ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt, Completed: thread.CompletedAt, Title: thread.Title, threadCheckFields: summaryCheck(thread), threadOwnerFields: h.threadOwner(thread.Owner, callerID), threadDueDateFields: threadDueDateFields{DueDate: thread.DueDate}, threadBoardFields: summaryBoardFields(thread)}
	row.Project = thread.Repository
	h.setTicketFields(&row, thread.Task, thread.Agent, holds)
	if !holds {
		row.Status = teammateStatus(thread.Status)
	}
	h.setLatestJob(&row, thread, mine, holds)
	return teammateThreadRow{dashboardThreadResponse: row, Mine: holds}
}

func (h *Handler) projectTeammateThreadDetail(snapshot restjobs.ThreadSnapshot, callerID string) teammateThreadDetailResponse {
	jobs := make([]teammateThreadJobResponse, 0, len(snapshot.Jobs))
	for index, job := range snapshot.Jobs {
		projected := projectTeammateThreadJob(job, index == len(snapshot.Jobs)-1)
		projected.Interrupted = h.interrupted(job)
		if result := h.threadFolderResult(job, index == len(snapshot.Jobs)-1); result != nil {
			if restjobs.HoldsThread(callerID, snapshot.Thread.Submitter, snapshot.Thread.Owner) {
				projected.FolderResult = result
			} else {
				projected.FolderReview = result.CanApprove
			}
		}
		jobs = append(jobs, projected)
	}
	summary := restjobs.SummarizeThread(snapshot)
	row := teammateThreadRow{
		dashboardThreadResponse: dashboardThreadResponse{
			ID: snapshot.Thread.ID, Status: teammateStatus(snapshot.Thread.Status), CreatedAt: snapshot.Thread.CreatedAt, UpdatedAt: snapshot.Thread.UpdatedAt,
			Completed: snapshot.Thread.CompletedAt, Title: summary.Title, threadCheckFields: summaryCheck(summary),
			threadOwnerFields:   h.threadOwner(snapshot.Thread.Owner, callerID),
			threadDueDateFields: threadDueDateFields{DueDate: snapshot.Thread.DueDate},
			threadBoardFields:   boardFields(snapshot.Thread),
		},
	}
	row.Project = restjobs.ThreadRepository(snapshot)
	h.setLatestJob(&row.dashboardThreadResponse, summary, false, false)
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
	result := teammateThreadJobResponse{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Verification: terminalVerification(job)}
	if job.Status.Terminal() && job.Verification != nil {
		result.Changes, result.ChangesTruncated = job.Verification.Changes, job.Verification.ChangesTruncated
	}
	if job.Status == restjobs.StatusSucceeded && job.Provider != nil && job.Provider.URL != "" {
		result.PullRequest = &ownerPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
	}
	return result
}
