package restapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// finishKeptTimeout bounds the step after the pages changed. It goes on when the person has left the page.
const finishKeptTimeout = 5 * time.Second

// lockResult holds back another Keep or Restore of the same result until the returned func runs, so the ticket follows
// the pages and names the person whose Keep went through. A person who waits as long as a notebook call may take is
// told that the notebook is busy, and one who left waits no longer. Both get ok false, with the response written.
func (h *Handler) lockResult(w http.ResponseWriter, r *http.Request, result string) (unlock func(), ok bool) {
	wait := time.NewTimer(notebookWaitTimeout)
	defer wait.Stop()
	mine := make(chan struct{})
	for {
		other, busy := h.settling.LoadOrStore(result, mine)
		if !busy {
			return func() { h.settling.Delete(result); close(mine) }, true
		}
		select {
		case <-other.(chan struct{}):
		case <-wait.C:
			writeError(w, http.StatusConflict, "notebook_busy", notebookBusyMessage)
			return nil, false
		case <-r.Context().Done():
			return nil, false
		}
	}
}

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

// Check before restoring pages. The store checks again under lock when reopening.
func (h *Handler) checkRestore(ctx context.Context, person viewer, kept restjobs.Snapshot) error {
	goals, err := person.goals()
	if errors.Is(err, errGoalsUnavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	return h.moveKeptTicket(ctx, person, kept, func(_ context.Context, _ threadWriter, thread restjobs.ThreadSnapshot, _ string) error {
		if thread.Thread.KeptJobID != kept.ID {
			return nil
		}
		goal, err := goals.PlanningGoal(thread.Thread.ID)
		if err != nil || goal == "" {
			return err
		}
		open, err := goals.OpenPlan(goal)
		if open != "" && open != thread.Thread.ID {
			return restjobs.ErrPlanRunning
		}
		return err
	})
}

// reopenKept opens the ticket again after the pages went back, only when that Keep finished it.
func (h *Handler) reopenKept(ctx context.Context, person viewer, kept restjobs.Snapshot) error {
	return h.moveKeptTicket(ctx, person, kept, func(_ context.Context, tickets threadWriter, thread restjobs.ThreadSnapshot, _ string) error {
		_, err := tickets.ReopenKeptThreadAs(thread.Thread.ID, person.caller.ID, person.operator(), kept.ID)
		return err
	})
}

// ticketRun is the run whose ticket a result belongs to. A combine has no ticket of its own. It belongs to the ticket of
// the result it started from.
func ticketRun(result restjobs.Snapshot) string {
	if combine := result.Request.Combine; combine != nil {
		return combine.Original
	}
	return result.ID
}

func (h *Handler) moveKeptTicket(ctx context.Context, person viewer, kept restjobs.Snapshot, move func(context.Context, threadWriter, restjobs.ThreadSnapshot, string) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishKeptTimeout)
	defer cancel()
	run := ticketRun(kept)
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

// moreWaits reports whether a ticket has something open besides the result of the run named kept: a run, reply or
// combine that goes on, a question, or another change nobody settled. An earlier result in the same notebook does not count,
// because the kept one was built on it. No answer from the Worker is an error.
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
				return false, errors.New("the Worker did not say what waits")
			}
			waiting[name] = ids
		}
		if waiting[name][job.ID[:8]] {
			return true, nil
		}
	}
	return h.worksBeside(ctx, thread.Thread.ID, kept)
}
