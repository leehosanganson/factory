package restapi

import (
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type approvalStore interface {
	restjobs.ThreadStore
	restjobs.EntryStore
}

type folderApproval struct {
	store           restjobs.ThreadStore
	threadID, jobID string
	caller          restserver.Principal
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

func (a *folderApproval) current() bool {
	s, err := a.store.GetThread(a.threadID)
	return err == nil && mayApprove(s.Thread, a.caller) &&
		len(s.Jobs) > 0 && s.Jobs[len(s.Jobs)-1].ID == a.jobID &&
		restjobs.DeriveThreadState(restjobs.SummarizeThread(s)) == restjobs.ThreadStateReview
}

func folderChange(job restjobs.Snapshot) bool {
	return job.Status == restjobs.StatusSucceeded && job.Provider == nil &&
		job.Verification != nil && len(job.Verification.Changes) > 0 &&
		!slices.Contains(job.Verification.Limitations, restjobs.LimitationNotebookChecksSkipped) &&
		len(job.ID) >= 8 && folderShortIDPattern.MatchString(job.ID[:8])
}

// A missing Worker report must not turn a saved change into a simple acceptance.
func (h *Handler) needsFolderApply(job restjobs.Snapshot) bool {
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

func (h *Handler) approveFolder(w http.ResponseWriter, r *http.Request, s restjobs.ThreadSnapshot, caller restserver.Principal, store approvalStore) {
	job := s.Jobs[len(s.Jobs)-1]
	name := job.Request.Repository
	if !folderChange(job) || !projectsfolder.ValidName(name) {
		writeError(w, 422, "not_available", "There is no project change to approve.")
		return
	}
	view := h.folderStatus()
	if !view.Available {
		writeError(w, 503, "folder_unavailable", "The projects folder is unavailable. Ask an operator to check the Worker.")
		return
	}
	i := slices.IndexFunc(view.Projects, func(p folderProjectView) bool { return p.Name == name })
	if i < 0 {
		writeError(w, 503, "folder_unavailable", "The project is missing. Ask an operator to check the projects folder.")
		return
	}
	project := view.Projects[i]
	if project.Kind == projectsfolder.NotebookKind {
		writeError(w, 422, "not_available", "Review this change in the notebook.")
		return
	}
	if project.State != string(projectsfolder.StateReady) {
		writeError(w, 409, "folder_state", "The project is not ready. "+project.Reason+" Ask an operator to check the folder.")
		return
	}
	a := &folderApproval{store: store, threadID: s.Thread.ID, jobID: job.ID, caller: caller}
	f := h.folders
	f.mu.Lock()
	if result := f.results[job.ID[:8]]; result != nil && (result.Applied || result.Project != name) {
		f.mu.Unlock()
		writeError(w, 409, "already_applied", "This change cannot be applied again. Check the project.")
		return
	}
	action, ok := f.queueLocked("apply", name, job.ID[:8])
	if !ok {
		f.mu.Unlock()
		writeError(w, 409, "folder_busy", "Factory is working on the projects folder. Try again in a moment.")
		return
	}
	action.approval = a
	action.Status = "preparing"
	f.mu.Unlock()
	// The queue is volatile. Leave a durable receipt before the Worker can take the action.
	_, err := store.AddComment(r.Context(), restjobs.Comment{
		ThreadID: a.threadID, Author: caller.ID, RecordOnly: true, RequireHolder: caller.Role != "operator",
		Key:  "approve-" + action.ID,
		Body: "Requested approval of factory/" + action.ShortID + ". If the server restarts before confirmation, check the project before retrying.",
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

// threadFolderResult exposes the action only on the latest run, never on a board card.
func (h *Handler) threadFolderResult(job restjobs.Snapshot, latest bool) *FolderResult {
	if !latest || !folderChange(job) {
		return nil
	}
	result := h.folderResultFor(job)
	if result == nil || result.Project != job.Request.Repository || h.folderTaken()(result.Project) {
		return nil
	}
	f := h.folders
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.projects {
		if p.Name == result.Project && p.Kind == projectsfolder.NotebookKind {
			return nil
		}
	}
	result.CanApprove = !result.Applied
	f.expireLocked(f.now())
	for i := len(f.actions) - 1; i >= 0; i-- {
		action := f.actions[i]
		if action.approval == nil || action.approval.jobID != job.ID {
			continue
		}
		switch action.Status {
		case "failed":
			result.ApprovalError = action.Message
		case "done":
		default:
			result.Applying = true
		}
		break
	}
	return result
}
