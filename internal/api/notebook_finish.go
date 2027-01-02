package restapi

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// finishKeptTimeout bounds the step after the pages changed. It goes on when the person has left the page.
const finishKeptTimeout = 5 * time.Second

// finishKept finishes the ticket of a result whose pages the person kept, when nothing else on it waits. The pages
// stay kept when it cannot: a person who may not finish the ticket leaves it open. An error means that trying
// again may finish it.
func (h *Handler) finishKept(ctx context.Context, person viewer, kept restjobs.Snapshot) error {
	return h.moveKeptTicket(ctx, person, kept, func(ctx context.Context, tickets threadWriter, thread restjobs.ThreadSnapshot, run string) error {
		if len(thread.Jobs) == 0 {
			return restjobs.ErrNotFound
		}
		if waits, err := h.moreWaits(ctx, person, thread, run); waits || err != nil {
			return err
		}
		_, err := tickets.FinishKeptThreadAs(thread.Thread.ID, person.caller.ID, person.operator(), thread.Jobs[len(thread.Jobs)-1].ID, kept.ID)
		if errors.Is(err, restjobs.ErrTasksOpen) {
			return nil // The pages are kept, and the ticket stays open for its tasks.
		}
		return err
	})
}

func (h *Handler) moveKeptTicket(ctx context.Context, person viewer, kept restjobs.Snapshot, move func(context.Context, threadWriter, restjobs.ThreadSnapshot, string) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishKeptTimeout)
	defer cancel()
	run := kept.ID
	person = person.fresh()
	thread, tickets, err := person.TicketOf(ctx, run)
	if err == nil {
		err = move(ctx, tickets, thread, run)
	}
	if errors.Is(err, restjobs.ErrNotFound) {
		return nil
	}
	if err != nil {
		log.Printf("notebook: the ticket of a kept result did not change: %v", err)
	}
	return err
}

// moreWaits reports whether a ticket has something open besides the result of the run named kept: a run or reply
// that goes on, a question, or another change nobody settled. An earlier result in the same notebook does not count,
// because the kept one was built on it.
func (h *Handler) moreWaits(ctx context.Context, person viewer, thread restjobs.ThreadSnapshot, kept string) (bool, error) {
	switch restjobs.DeriveThreadState(restjobs.SummarizeThread(thread)) {
	case restjobs.ThreadStateReview, restjobs.ThreadStateFailed, restjobs.ThreadStateStopped:
	default:
		return true, nil
	}
	decision := h.ticketReview(thread, person.caller)
	if decision.published != nil && decision.published.Provider.Provider == restjobs.ProviderGitHub || decision.apply || h.folders != nil && h.folders.approving(thread.Thread.ID) {
		return true, nil
	}
	at := slices.IndexFunc(thread.Jobs, func(job restjobs.Snapshot) bool { return job.ID == kept })
	waiting := map[string]map[string]bool{}
	for i, job := range thread.Jobs {
		if !job.Status.Terminal() {
			return true, nil
		}
		name := job.Request.Repository
		if i == at || i < at && name == thread.Jobs[at].Request.Repository ||
			job.Status != restjobs.StatusSucceeded || job.Verification == nil || len(job.Verification.Changes) == 0 || !h.notebookResult(job) {
			continue
		}
		if _, asked := waiting[name]; !asked {
			ids, ok := notebookWaitingShortIDs(ctx, person, name)
			if !ok {
				return false, errors.New("the database did not say what waits")
			}
			waiting[name] = ids
		}
		if waiting[name][job.ID[:8]] {
			return true, nil
		}
	}
	return h.worksBeside(ctx, thread.Thread.ID)
}

// worksBeside reports whether a ticket has a queued or running reply that is not in its list of runs.
func (h *Handler) worksBeside(ctx context.Context, threadID string) (bool, error) {
	jobs, err := h.manager.UnfinishedJobs(ctx)
	return slices.ContainsFunc(jobs, func(job restjobs.Snapshot) bool {
		return job.Request.Reply != nil && job.Request.Reply.ThreadID == threadID
	}), err
}
