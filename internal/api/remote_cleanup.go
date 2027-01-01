package restapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type remoteCleanupStore interface {
	GetThread(string) (restjobs.ThreadSnapshot, error)
	JobThreadID(context.Context, string) (string, error)
	Deliveries(context.Context, []string) (map[string]restjobs.Delivery, error)
}

// remoteCleanup tells a Worker whether a ticket is finished, for the copy that is named by the ticket or by one of its
// jobs. A merge and a completion by hand both finish it. Whether the copy may go is the Worker's decision: only it can
// see work that never left the computer, so the answer names the commits that surely arrived. An unknown ticket is
// "not finished", so its copy stays.
func remoteCleanup(h *Handler, c routeCall) {
	var req struct {
		ID string `json:"id"`
	}
	if !decodeRemoteWorkerJSON(c.w, c.r, &req, 1024) {
		return
	}
	store, ok := h.config.RemoteWorkerAPI.Store.(remoteCleanupStore)
	if !ok {
		writeNotFound(c.w)
		return
	}
	if !remoteJobIDPattern.MatchString(req.ID) {
		writeError(c.w, http.StatusBadRequest, "invalid_request", "Expected the ID of a ticket or a job.")
		return
	}
	unavailable := func() {
		writeError(c.w, http.StatusServiceUnavailable, "unavailable", "The ticket cannot be read now.")
	}
	ticket, err := store.GetThread(req.ID)
	if errors.Is(err, restjobs.ErrNotFound) {
		var id string
		if id, err = store.JobThreadID(c.r.Context(), req.ID); err == nil {
			if id == "" {
				c.w.WriteHeader(http.StatusNoContent)
				return
			}
			ticket, err = store.GetThread(id)
		}
	}
	if errors.Is(err, restjobs.ErrNotFound) {
		c.w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		unavailable()
		return
	}
	finished := ticket.Thread.CompletedAt != nil && len(ticket.Jobs) > 0
	ids, sent := make([]string, 0, len(ticket.Jobs)), []string{}
	for _, job := range ticket.Jobs {
		finished = finished && job.Status.Terminal() && job.Request.Repository == ticket.Jobs[0].Request.Repository
		ids = append(ids, job.ID)
		if job.Provider != nil && job.Provider.Commit != "" {
			sent = append(sent, job.Provider.Commit)
		}
	}
	// A computer with its own key hears only of a ticket that it worked on.
	ran, err := ranByCaller(c.r, ids)
	if err != nil {
		unavailable()
		return
	}
	if !finished || len(ran) == 0 {
		c.w.WriteHeader(http.StatusNoContent)
		return
	}
	// A row here is work that is held, refused, unclear or on its way.
	waiting, err := store.Deliveries(c.r.Context(), ids)
	if err != nil {
		unavailable()
		return
	}
	if len(waiting) > 0 {
		c.w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(c.w, http.StatusOK, struct {
		ID          string    `json:"id"`
		Thread      string    `json:"thread_id"`
		Repository  string    `json:"repository"`
		Sent        []string  `json:"sent_commits"`
		CompletedAt time.Time `json:"completed_at"`
	}{req.ID, ticket.Thread.ID, ticket.Jobs[0].Request.Repository, sent, *ticket.Thread.CompletedAt})
}
