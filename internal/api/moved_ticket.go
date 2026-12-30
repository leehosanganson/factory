package restapi

import (
	"cmp"
	"context"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type freshChoice struct {
	Job         string `json:"job"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Revision    uint64 `json:"revision"`
}

// Only a holder who can see the run may leave its local work behind. Recheck
// the exact choice under the same lock used for moves and Worker claims.
func (h *Handler) freshChoice(ctx context.Context, ticket restjobs.ThreadSnapshot, person string, confirm *freshChoice) *freshChoice {
	store := h.freshCopyStore(ticket, person)
	if store == nil {
		return nil
	}
	job := ticket.Jobs[len(ticket.Jobs)-1]
	agent, project := job.Request.Agent, job.Request.Repository
	if job.Status != restjobs.StatusQueued || job.CancellationRequested || agent == "" || h.folders.isNotebook(project) {
		return nil
	}
	for _, run := range ticket.Jobs {
		if run.Request.Repository != project || run.Provider != nil && run.Provider.Provider == restjobs.ProviderGitHub {
			return nil
		}
	}
	source, err := store.FilesWorker(job.ID, false)
	if err != nil || source == "" {
		return nil
	}
	limited := h.limitedProject(project)
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	a := h.harness.agents[agent]
	if a == nil || a.moved == 0 {
		return nil
	}
	target := a.created.worker
	w := h.harness.isolation[target]
	if target == "" || target == source || slices.Contains(w.former, source) || !w.moveAgents || !h.workerThereLocked(target) || h.harness.compute[target].paused {
		return nil
	}
	if w.offer == nil || !slices.Contains(w.offer.projects, project) || !slices.Contains(w.offer.agents, agent) || limited && !w.sandboxed || !h.readyOnLocked(target, a.current()) {
		return nil
	}
	choice := freshChoice{Job: job.ID, Source: cmp.Or(h.harness.compute[source].name, source), Destination: cmp.Or(h.harness.compute[target].name, target), Revision: a.moved}
	if confirm != nil && *confirm != choice {
		return nil
	}
	allowed, err := store.FreshCopy(ctx, ticket.Thread.ID, job.ID, person, target, agent, a.moved, confirm != nil)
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
		writeError(w, http.StatusConflict, "ticket_changed", "The ticket or computer changed. Check the ticket again.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
