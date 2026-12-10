package restapi

import (
	"context"
	"net/http"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type dashboardJobDetail struct {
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
}

func (h *Handler) writeDashboardJob(w http.ResponseWriter, ctx context.Context, job restjobs.Snapshot) {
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
		evidence.Reply, evidence.ReplyTruncated = "", false
		evidence.Changes, evidence.ChangesTruncated = nil, false
		// The question the agent asked is shown only to the Thread owner's projection.
		evidence.AwaitingAnswer = nil
		job.Verification = &evidence
	}
	writeJSON(w, http.StatusOK, dashboardJobDetail{
		ID: job.ID, Submitter: job.Submitter, Status: job.Status, CancellationRequested: job.CancellationRequested,
		CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, Provider: job.Provider,
		Verification: job.Verification, Worker: job.Worker, Progress: job.Progress, RecoveryState: state,
		FolderResult: folderResult,
	})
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
