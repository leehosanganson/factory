package restapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// folderApproval applies the change of jobID while latestID is still the Thread's latest run.
type folderApproval struct {
	h                         *Handler
	store                     threadWriter
	threadID, jobID, latestID string
	approver                  viewer
}

func (f *folderRegistry) approving(threadID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireLocked(f.now())
	for _, action := range f.actions {
		if action.approval != nil && action.approval.threadID == threadID && action.Status != "done" && action.Status != "failed" {
			return true
		}
	}
	return false
}

// refusal says why the Worker may not apply the change any more. The ticket can change while the approval waits.
func (a *folderApproval) refusal() string {
	const changed = "The request or project changed. Check the latest work before approving."
	person := a.approver.fresh()
	s, err := person.OwnThread(a.threadID)
	if err != nil {
		return changed
	}
	d := a.h.ticketReview(s, a.approver.caller)
	if !d.apply || d.LatestID != a.latestID || d.Result.ID != a.jobID {
		return changed
	}
	switch err := person.openTasks(context.Background(), s); {
	case errors.Is(err, restjobs.ErrTasksOpen):
		return "Nothing was applied, because this ticket has open tasks. Finish, skip or remove them, then approve again."
	case err != nil:
		return "Nothing was applied, because Factory could not read the tasks of this ticket. Approve again."
	}
	return ""
}

func folderChange(job restjobs.Snapshot) bool {
	return !job.Request.NoPublish && job.Status == restjobs.StatusSucceeded && job.Provider == nil &&
		job.Verification != nil && len(job.Verification.Changes) > 0 &&
		!slices.Contains(job.Verification.Limitations, restjobs.LimitationNotebookChecksSkipped) &&
		len(job.ID) >= 8 && folderShortIDPattern.MatchString(job.ID[:8])
}

// A missing Worker report must not turn a saved change into a simple acceptance.
func (h *Handler) needsFolderApply(job restjobs.Snapshot) bool {
	if job.Request.NoPublish {
		return false
	}
	return h.folderResultFor(job) != nil || job.Verification != nil && len(job.Verification.Changes) > 0 && !h.folderTaken()(job.Request.Repository)
}

func (h *Handler) notebookResult(job restjobs.Snapshot) bool {
	if job.Verification != nil && slices.Contains(job.Verification.Limitations, restjobs.LimitationNotebookChecksSkipped) {
		return true
	}
	if h.folders == nil {
		return false
	}
	h.folders.mu.Lock()
	defer h.folders.mu.Unlock()
	return slices.ContainsFunc(h.folders.projects, func(p FolderProject) bool {
		return p.Name == job.Request.Repository && p.Kind == projectsfolder.NotebookKind
	})
}

func (h *Handler) approveFolder(w http.ResponseWriter, r *http.Request, threadID string, decision ticketReview, approver viewer, store discussionWriter) {
	job := *decision.Result
	name := job.Request.Repository
	if !folderChange(job) || !projectsfolder.ValidName(name) {
		writeError(w, 422, "not_available", "There is no project change to approve.")
		return
	}
	view := h.folderStatus()
	if !view.Available {
		writeError(w, 503, "folder_unavailable", "Factory cannot reach this project now. Ask an admin to check that Factory's helper is running.")
		return
	}
	i := slices.IndexFunc(view.Projects, func(p folderProjectView) bool { return p.Name == name })
	if i < 0 {
		writeError(w, 503, "folder_unavailable", "Factory cannot find this project. Ask an admin to check it in Settings.")
		return
	}
	project := view.Projects[i]
	if project.Kind == projectsfolder.NotebookKind {
		writeError(w, 422, "not_available", "Review this change in the notebook.")
		return
	}
	if project.State != string(projectsfolder.StateReady) {
		writeError(w, 409, "folder_state", "The project is not ready. "+project.Reason+" Ask an admin to check it in Settings.")
		return
	}
	a := &folderApproval{h: h, store: store, threadID: threadID, jobID: job.ID, latestID: decision.LatestID, approver: approver}
	f := h.folders
	f.mu.Lock()
	if result := f.results[job.ID[:8]]; result != nil && (result.Applied || result.Project != name) {
		f.mu.Unlock()
		writeError(w, 409, "already_applied", "This change cannot be applied again. Check the project.")
		return
	}
	confirmed, decodeErr := url.PathUnescape(r.Header.Get("Factory-Open-Branch"))
	if confirmed != "" || decodeErr != nil {
		last := f.latestApprovalLocked(job.ID)
		if decodeErr != nil || last == nil || last.Mismatch == nil || last.Mismatch.Open != confirmed || last.approval.latestID != a.latestID {
			f.mu.Unlock()
			writeError(w, 409, "branch_changed", "Check the open branch and approve again.")
			return
		}
	}
	action, ok := f.queueLocked("apply", name, job.ID[:8])
	if !ok {
		f.mu.Unlock()
		writeError(w, 409, "folder_busy", "Factory is busy with other changes. Try again in a moment.")
		return
	}
	action.ConfirmedBranch = confirmed
	action.approval = a
	if job.Worker != nil {
		action.worker = job.Worker.WorkerID
	}
	action.Status = "preparing"
	f.mu.Unlock()
	// The queue is volatile. Leave a durable receipt before the Worker can take the action.
	_, err := store.AddComment(r.Context(), restjobs.Comment{
		ThreadID: a.threadID, Author: approver.caller.ID, RecordOnly: true, RequireHolder: !approver.operator(),
		Key:  "approve-" + action.ID,
		Body: "Approved these changes. If Factory restarts before it adds them to the project, check the project before you approve again.",
	})
	f.mu.Lock()
	if err != nil {
		action.Status = "failed"
		f.mu.Unlock()
		h.writeManagerError(w, err)
		return
	}
	action.Status = "queued"
	f.mu.Unlock()
	writeJSON(w, http.StatusAccepted, map[string]bool{"applying": true})
}

// threadFolderResult is the Thread's newest saved change and the run it belongs to. A board card never shows it.
func (h *Handler) threadFolderResult(d ticketReview) (string, *FolderResult) {
	job := d.folder
	if job == nil || !folderChange(*job) {
		return "", nil
	}
	result := h.folderResultFor(*job)
	if result == nil || result.Project != job.Request.Repository || h.folderTaken()(result.Project) {
		return "", nil
	}
	result.CanApprove = d.apply
	f := h.folders
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireLocked(f.now())
	if action := f.latestApprovalLocked(job.ID); action != nil {
		switch action.Status {
		case "failed":
			if action.approval.latestID != d.LatestID {
				break
			}
			result.ApprovalError = action.Message
			if action.Mismatch != nil {
				result.ApprovalError, result.OtherBranch = "", action.Mismatch
			}
		case "done":
		default:
			result.Applying = true
		}
	}
	return job.ID, result
}

func (f *folderRegistry) latestApprovalLocked(jobID string) *folderAction {
	for i := len(f.actions) - 1; i >= 0; i-- {
		action := f.actions[i]
		if action.approval != nil && action.approval.jobID == jobID {
			return action
		}
	}
	return nil
}
