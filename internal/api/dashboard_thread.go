package restapi

import (
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type dashboardThreadResponse struct {
	ID        string                `json:"id"`
	Status    restjobs.ThreadStatus `json:"status"`
	CreatedAt time.Time             `json:"created_at"`
	UpdatedAt time.Time             `json:"updated_at"`
	Completed *time.Time            `json:"completed_at,omitempty"`
}

type dashboardThreadPage struct {
	Threads          []dashboardThreadResponse `json:"threads"`
	SnapshotSequence uint64                    `json:"snapshot_sequence"`
	NextSequence     uint64                    `json:"next_sequence,omitempty"`
	HasMore          bool                      `json:"has_more"`
}

type submitterThreadPage struct {
	Threads    []restjobs.ThreadSummary `json:"threads"`
	HasMore    bool                     `json:"has_more"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}

type dashboardThreadJobResponse struct {
	ID        string          `json:"id"`
	Status    restjobs.Status `json:"status"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type dashboardThreadCreateResponse struct {
	Thread   dashboardThreadResponse    `json:"thread"`
	Job      dashboardThreadJobResponse `json:"job"`
	Replayed bool                       `json:"replayed"`
}

// dashboardThreadDetailResponse carries either the redacted dashboardThreadJobResponse
// or, for Jobs the calling operator owns, the submitterThreadJobResponse projection.
type dashboardThreadDetailResponse struct {
	Thread dashboardThreadResponse `json:"thread"`
	Jobs   []any                   `json:"jobs"`
}

type submitterDashboardJobResponse struct {
	RecordedProgress *restjobs.ProgressSummary      `json:"recorded_progress,omitempty"`
	ID               string                         `json:"id"`
	Status           restjobs.Status                `json:"status"`
	CreatedAt        time.Time                      `json:"created_at"`
	UpdatedAt        time.Time                      `json:"updated_at"`
	Verification     *restjobs.VerificationEvidence `json:"verification,omitempty"`
	Reply            string                         `json:"reply,omitempty"`
	ReplyTruncated   bool                           `json:"reply_truncated,omitempty"`
}

type ownerSpecification struct {
	Repository string `json:"repository"`
	Task       string `json:"task"`
}

type submitterThreadJobResponse struct {
	submitterDashboardJobResponse
	Specification ownerSpecification `json:"specification"`
}

type submitterDashboardJobPageResponse struct {
	Thread dashboardThreadResponse      `json:"thread"`
	Jobs   []submitterThreadJobResponse `json:"jobs"`
}

type dashboardThreadAppendResponse struct {
	Thread   dashboardThreadResponse    `json:"thread"`
	Job      dashboardThreadJobResponse `json:"job"`
	Replayed bool                       `json:"replayed"`
}

func projectDashboardThreadSummaries(threads []restjobs.ThreadSummary) []dashboardThreadResponse {
	result := make([]dashboardThreadResponse, 0, len(threads))
	for _, thread := range threads {
		result = append(result, dashboardThreadResponse{ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt, Completed: thread.CompletedAt})
	}
	return result
}

func projectDashboardThread(thread restjobs.Thread) dashboardThreadResponse {
	return dashboardThreadResponse{
		ID: thread.ID, Status: thread.Status, CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt,
		Completed: thread.CompletedAt,
	}
}

func projectDashboardThreadJob(job restjobs.Snapshot) dashboardThreadJobResponse {
	return dashboardThreadJobResponse{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt}
}

// projectDashboardOperatorThreadJobs redacts Jobs that another principal submitted.
// Jobs owned by operatorID get the same specification and reply projection that
// a submitter receives for their own Thread.
func projectDashboardOperatorThreadJobs(jobs []restjobs.Snapshot, operatorID string) []any {
	result := make([]any, 0, len(jobs))
	for _, job := range jobs {
		if operatorID != "" && job.Submitter == operatorID {
			result = append(result, projectSubmitterThreadJob(job))
			continue
		}
		result = append(result, projectDashboardThreadJob(job))
	}
	return result
}

func projectSubmitterThreadJob(job restjobs.Snapshot) submitterThreadJobResponse {
	return submitterThreadJobResponse{
		submitterDashboardJobResponse: projectSubmitterDashboardJob(job),
		Specification:                 ownerSpecification{Repository: job.Request.Repository, Task: job.Request.Task},
	}
}

func projectSubmitterDashboardJob(job restjobs.Snapshot) submitterDashboardJobResponse {
	result := submitterDashboardJobResponse{ID: job.ID, Status: job.Status, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Verification: terminalVerification(job)}
	if job.Progress != nil {
		stage, state := job.Progress.Stage, job.Progress.State
		validStage := stage == "requirements" || stage == "implement" || stage == "review" || stage == "document"
		validState := state == "started" || state == "completed" || state == "failed"
		if validStage && validState {
			result.RecordedProgress = &restjobs.ProgressSummary{Stage: stage, State: state}
		}
	}
	if job.Status == restjobs.StatusSucceeded && job.Verification != nil {
		result.Reply, result.ReplyTruncated = job.Verification.Reply, job.Verification.ReplyTruncated
	}
	return result
}

func terminalVerification(job restjobs.Snapshot) *restjobs.VerificationEvidence {
	if job.Status.Terminal() && job.Verification != nil {
		evidence := *job.Verification
		evidence.Reply, evidence.ReplyTruncated = "", false
		return &evidence
	}
	return nil
}
