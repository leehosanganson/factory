package restapi

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func (h *Handler) reviewDestinationLocked(project string) restjobs.RemotePublicationPolicy {
	if found, _, ok := h.github.projectLocked(project); ok {
		return restjobs.RemotePublicationPolicy{Provider: restjobs.ProviderGitHub, Repository: found.Repository, BaseBranch: found.BaseBranch}
	}
	if h.config.RemoteWorkerAPI != nil {
		return h.config.RemoteWorkerAPI.PublicationPolicies[project]
	}
	return restjobs.RemotePublicationPolicy{}
}

func (h *Handler) reviewDestination(project string) restjobs.RemotePublicationPolicy {
	release := h.github.lockForClaim()
	defer release()
	return h.reviewDestinationLocked(project)
}

type freshChoice struct {
	Job         string `json:"job"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Revision    uint64 `json:"revision"`
}

// Only a holder who can see the run may leave its local work behind. Recheck
// the exact choice under the same lock used for moves and Worker claims.
func (h *Handler) freshChoice(ctx context.Context, ticket restjobs.ThreadSnapshot, person string, confirm *freshChoice) *freshChoice {
	index := slices.IndexFunc(ticket.Jobs, func(j restjobs.Snapshot) bool { return !j.Status.Terminal() })
	if index < 1 {
		return nil
	}
	job := ticket.Jobs[index]
	store := h.freshCopyStore(ticket, job, person)
	if store == nil {
		return nil
	}
	start := restjobs.TicketStart{PriorWork: true, Away: true, Fresh: true}
	var step bool
	for _, s := range ticket.Steps {
		if s.JobID == job.ID {
			step = true
			if s.Kind == "check" {
				start.Review = &restjobs.StepReview{}
			}
			break
		}
	}
	if start.Source() == restjobs.WaitForFiles {
		return nil
	}
	agent, project := job.Request.Agent, job.Request.Repository
	inDB, _ := h.isDatabaseNotebook(ctx, project)
	if job.Status != restjobs.StatusQueued || job.CancellationRequested || inDB {
		return nil
	}
	dest := h.reviewDestination(project)
	hasReview := slices.ContainsFunc(ticket.Jobs[:index], func(run restjobs.Snapshot) bool {
		return run.Request.Repository == project && run.Provider != nil && run.Provider.Provider == restjobs.ProviderGitHub
	})
	if hasReview && dest.Provider != restjobs.ProviderGitHub {
		return nil
	}
	files, err := store.LocalFiles(job.ID, false, dest)
	source, missing := files.Worker, files.Missing
	if err != nil || source == "" {
		return nil
	}
	limited := h.limitedProject(project)
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	var target string
	var revision uint64
	if a := h.harness.agents[agent]; a != nil {
		revision = a.moved
	}
	if !missing && revision == 0 {
		return nil
	}
	// An unassigned ticket can use any ready offer. Keep the choice stable
	// when several Workers are ready at the same time.
	for id, w := range h.harness.isolation {
		if !missing && (id == source || slices.Contains(w.former, source)) || !h.workerThereLocked(id) || h.harness.compute[id].paused {
			continue
		}
		if step && !w.ticketSteps || !w.ticketStart && (files.NeedsStart || revision == 0 || !w.moveAgents) || hasReview && !w.movePR || limited && !w.sandboxed || w.offer == nil || !slices.Contains(w.offer.projects, project) {
			continue
		}
		if (target == "" || id < target) && slices.ContainsFunc(w.offer.agents, func(name string) bool {
			a := h.harness.agents[name]
			return (agent == "" || agent == name) && a != nil && (a.moved == 0 || a.created.worker == id) && h.readyOnLocked(id, a.current())
		}) {
			target = id
		}
	}
	if target == "" {
		return nil
	}
	choice := freshChoice{Job: job.ID, Source: cmp.Or(h.harness.compute[source].name, source), Destination: cmp.Or(h.harness.compute[target].name, target), Revision: revision}
	if confirm != nil && *confirm != choice {
		return nil
	}
	allowed, err := store.FreshCopy(ctx, ticket.Thread.ID, job.ID, person, target, agent, revision, confirm != nil)
	if err != nil || !allowed {
		return nil
	}
	return &choice
}

func (h *Handler) startFresh(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	var input freshChoice
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"job", "source", "destination", "revision"}, &input) {
		return
	}
	ticket, err := h.viewer(r, caller).OwnThread(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if h.freshChoice(r.Context(), ticket, caller.ID, &input) == nil {
		writeError(w, http.StatusConflict, "ticket_changed", "The ticket or compute changed. Check the ticket again.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
