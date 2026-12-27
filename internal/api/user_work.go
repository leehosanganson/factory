package restapi

import (
	"context"
	"net/http"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	maxUserTickets         = 20
	maxUserFinishedTickets = 5
)

type userRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Role is an agent's responsibility. People have none.
	Role string `json:"role,omitempty"`
	// Me is true for the caller.
	Me bool `json:"me"`
}

// userTickets are rows of the ticket list. More says that the caller may open others.
type userTickets struct {
	Tickets []any `json:"tickets"`
	More    bool  `json:"more"`
}

type userWorkResponse struct {
	User     userRef     `json:"user"`
	Working  userTickets `json:"working"`
	Next     userTickets `json:"next"`
	Waiting  userTickets `json:"waiting"`
	Finished userTickets `json:"finished"`
}

// user finds a person or an agent as a saved mention names them. One that is unknown, removed or disabled is not found.
func (h *Handler) user(kind, id, callerID string) (userRef, bool) {
	switch kind {
	case "agent":
		agent, known := h.agentStatuses()[id]
		return userRef{Kind: kind, ID: id, Name: agent.Label, Role: agent.Role}, known && !agent.Removed
	case "person":
		person, enabled := h.enabledPerson(id)
		return userRef{Kind: kind, ID: id, Name: h.PersonName(id), Me: id == callerID}, enabled && (person.Role == "submitter" || person.Role == "operator")
	}
	return userRef{}, false
}

// getUserWork shows what one person or agent works on, as far as the caller may open it.
func (h *Handler) getUserWork(c routeCall) {
	user, ok := h.user(c.params["kind"], c.params["id"], c.caller.ID)
	if !ok {
		writeError(c.w, http.StatusNotFound, "user_not_found", "This person or agent is not in Factory.")
		return
	}
	person, agent := user.ID, ""
	if user.Kind == "agent" {
		person, agent = "", user.ID
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), 5*time.Second)
	defer cancel()
	reader := h.viewer(c.r, c.caller)
	work, err := reader.Work(ctx, person, agent, maxUserTickets, maxUserFinishedTickets)
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	group := func(threads restjobs.ThreadWorkGroup) userTickets {
		return userTickets{Tickets: h.ticketRows(threads.Threads, reader), More: threads.More}
	}
	writeJSON(c.w, http.StatusOK, userWorkResponse{User: user, Working: group(work.Working), Next: group(work.Next), Waiting: group(work.Waiting), Finished: group(work.Finished)})
}
