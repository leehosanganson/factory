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

// folderApproval applies the change of jobID while latestID is still the Thread's latest run.
type folderApproval struct {
	h                         *Handler
	store                     restjobs.ThreadStore
	threadID, jobID, latestID string
	caller                    restserver.Principal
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
	if err != nil || !mayApprove(s.Thread, a.caller) || len(s.Jobs) == 0 || s.Jobs[len(s.Jobs)-1].ID != a.latestID {
		return false
	}
	change := a.h.waitingFolderChange(s)
	return change != nil && change.ID == a.jobID
}

// newestFolderChange is the newest run whose change the Worker saved in the projects folder, applied or not. It is nil
// until the latest run ends, because that run may replace the change. A later run that failed, was stopped, was cut off
// by a restart or changed nothing saved nothing, and a saved change is a branch of its own that no later run rewrites.
func (h *Handler) newestFolderChange(s restjobs.ThreadSnapshot) *restjobs.Snapshot {
	if len(s.Jobs) == 0 || !s.Jobs[len(s.Jobs)-1].Status.Terminal() {
		return nil
	}
	for i := len(s.Jobs) - 1; i >= 0; i-- {
		job := s.Jobs[i]
		if job.Provider != nil {
			return nil
		}
		if job.Status != restjobs.StatusSucceeded || job.Verification == nil || len(job.Verification.Changes) == 0 {
			continue
		}
		if h.notebookResult(job) || !h.needsFolderApply(job) {
			return nil
		}
		return &job
	}
	return nil
}

// waitingFolderChange is the saved change that Approve applies now, or nil. Every view and the approval itself use it.
// An open question comes first: the answer may change the work.
func (h *Handler) waitingFolderChange(s restjobs.ThreadSnapshot) *restjobs.Snapshot {
	switch restjobs.DeriveThreadState(restjobs.SummarizeThread(s)) {
	case restjobs.ThreadStateReview, restjobs.ThreadStateFailed, restjobs.ThreadStateStopped:
	default:
		return nil
	}
	change := h.newestFolderChange(s)
	if change == nil {
		return nil
	}
	if result := h.folderResultFor(*change); result != nil && result.Applied {
		return nil
	}
	return change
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

func (h *Handler) approveFolder(w http.ResponseWriter, r *http.Request, s restjobs.ThreadSnapshot, job restjobs.Snapshot, caller restserver.Principal, store approvalStore) {
	name := job.Request.Repository
	if !folderChange(job) || !projectsfolder.ValidName(name) {
		writeError(w, 422, "not_available", "There is no project change to approve.")
		return
	}
	view := h.folderStatus()
	if !view.Available {
		writeError(w, 503, "folder_unavailable", "The projects folder is unavailable. Ask an admin to check the Worker.")
		return
	}
	i := slices.IndexFunc(view.Projects, func(p folderProjectView) bool { return p.Name == name })
	if i < 0 {
		writeError(w, 503, "folder_unavailable", "The project is missing. Ask an admin to check the projects folder.")
		return
	}
	project := view.Projects[i]
	if project.Kind == projectsfolder.NotebookKind {
		writeError(w, 422, "not_available", "Review this change in the notebook.")
		return
	}
	if project.State != string(projectsfolder.StateReady) {
		writeError(w, 409, "folder_state", "The project is not ready. "+project.Reason+" Ask an admin to check the folder.")
		return
	}
	a := &folderApproval{h: h, store: store, threadID: s.Thread.ID, jobID: job.ID, latestID: s.Jobs[len(s.Jobs)-1].ID, caller: caller}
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

// threadFolderResult is the Thread's newest saved change and the run it belongs to. A board card never shows it.
func (h *Handler) threadFolderResult(s restjobs.ThreadSnapshot) (string, *FolderResult) {
	job := h.newestFolderChange(s)
	if job == nil || !folderChange(*job) {
		return "", nil
	}
	result := h.folderResultFor(*job)
	if result == nil || result.Project != job.Request.Repository || h.folderTaken()(result.Project) {
		return "", nil
	}
	result.CanApprove = h.waitingFolderChange(s) != nil
	f := h.folders
	f.mu.Lock()
	defer f.mu.Unlock()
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
	return job.ID, result
}
