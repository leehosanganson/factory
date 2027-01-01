package restapi

import (
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type ticketReview struct {
	restjobs.TicketReview
	state                 restjobs.ThreadState
	pr, folder, published *restjobs.Snapshot
	folderAction, invalid bool
	apply, accept, merge  bool
	stale                 bool
}

// Resolve delivery for the one result chosen by ReviewDecision. Only ordinary
// tickets can fall back to changes from earlier runs.
func (h *Handler) ticketReview(s restjobs.ThreadSnapshot, caller restserver.Principal) ticketReview {
	d := ticketReview{TicketReview: s.ReviewDecision(), state: restjobs.DeriveThreadState(restjobs.SummarizeThread(s))}
	job, current := d.Result, s.Current()
	if job == nil {
		d.stale = len(current.Steps) > 0
		return d
	}
	// Approval of a non-publishing run must never target an older pull request or folder result.
	if job.Request.NoPublish {
		d.published = h.publishedResult(s)
	} else if len(current.Steps) == 0 {
		d.folder = h.newestFolderChange(current)
		d.published = h.publishedResult(s)
		answer := job.Request.UpdateOf == "" && job.Status == restjobs.StatusSucceeded && job.Provider == nil && job.Verification != nil && job.Verification.AnswerOnly()
		if !answer && d.published != nil && d.published.Provider.Provider == restjobs.ProviderGitHub {
			d.pr = d.published
			d.Result = d.pr
		}
	} else {
		switch {
		case job.Provider != nil && job.Provider.Provider == restjobs.ProviderGitHub:
			d.pr = job
			d.published = job
		case job.Provider == nil && h.needsFolderApply(*job) && !h.notebookResult(*job):
			d.folder = job
		case job.Provider != nil || job.Verification == nil || !job.Verification.AnswerOnly() || h.notebookResult(*job):
			d.stale = true
			return d
		}
	}
	allowed := mayApprove(s.Thread, caller)
	if d.folder != nil {
		switch d.state {
		case restjobs.ThreadStateReview, restjobs.ThreadStateFailed, restjobs.ThreadStateStopped:
			if result := h.folderResultFor(*d.folder); result == nil || !result.Applied {
				d.apply = allowed
				if d.pr == nil {
					d.Result = d.folder
				}
			}
		}
	}
	// Only a question on the current turn blocks approval, not one on a recovered change.
	pending := job.AwaitingAnswer()
	job = d.Result
	d.invalid = pending || h.notebookResult(*job) || job.Provider != nil && job.Provider.Number < 1
	// Let the folder endpoint explain a missing or already-applied destination. Never accept it as text.
	d.folderAction = d.apply || h.needsFolderApply(*job)
	d.merge = allowed && d.pr != nil && s.Thread.CompletedAt == nil && restprovider.ValidHeadSHA(d.pr.Provider.Commit)
	d.accept = allowed && d.pr == nil && !d.folderAction && d.state == restjobs.ThreadStateReview && job.Status == restjobs.StatusSucceeded && h.acceptOnly(*job)
	return d
}

func (d ticketReview) refusal() *mergeRefusal {
	switch d.state {
	case restjobs.ThreadStateDone:
		if d.pr != nil {
			return nil // A completed GitHub merge can be retried.
		}
		return &mergeRefusal{status: 409, code: "thread_closed", message: "This request is already done."}
	case restjobs.ThreadStateWorking, restjobs.ThreadStateQueued:
		return &mergeRefusal{status: 409, code: "run_in_progress", message: "Work is still in progress. Wait for it to finish."}
	case restjobs.ThreadStateReview:
	default:
		if !d.stale && !d.apply && d.Result.ID == d.LatestID {
			return &mergeRefusal{status: 422, code: "not_available", message: "There is no finished result to approve. Send it back for changes."}
		}
	}
	if d.stale {
		return &staleCheckRefusal
	}
	if d.invalid || !d.folderAction && !d.accept && d.pr == nil {
		return &mergeRefusal{status: 422, code: "not_available", message: "This result cannot be approved here."}
	}
	return nil
}

// Ordinary tickets retain their published result for links even if the newest answer supersedes it.
func (h *Handler) publishedResult(s restjobs.ThreadSnapshot) *restjobs.Snapshot {
	result := restjobs.SummarizeThread(s).Result
	if len(s.Jobs) == 0 || result == nil || result.Provider == nil || slices.ContainsFunc(s.Jobs, h.working) {
		return nil
	}
	if s = s.Current(); len(s.Jobs) == 0 {
		return nil
	}
	latest := s.Jobs[len(s.Jobs)-1]
	if !latest.Status.Terminal() || latest.AwaitingAnswer() || h.notebookResult(latest) || result.Request.Repository != latest.Request.Repository {
		return nil
	}
	if latest.Status == restjobs.StatusFailed && latest.CanUpdate(result.ID) {
		return result
	}
	if latest.ID != result.ID && latest.Provider != nil {
		return nil
	}
	return result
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
