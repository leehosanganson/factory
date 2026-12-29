package restapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type linkedTicket struct {
	RelationID string `json:"relation_id"`
	ID         string `json:"id,omitempty"`
	AssetID    string `json:"asset_id,omitempty"`
	Title      string `json:"title,omitempty"`
}
type blockerResponse struct {
	Blockers []linkedTicket `json:"blockers"`
	Blocks   []linkedTicket `json:"blocks"`
}

func (v viewer) linkedTicket(link restjobs.BlockerLink) (linkedTicket, error) {
	row := linkedTicket{RelationID: "relation-" + link.RelationID}
	ticket, _, err := v.Thread(link.ID)
	if errors.Is(err, restjobs.ErrNotFound) {
		return row, nil
	}
	if err != nil {
		return row, err
	}
	row.ID = link.ID
	row.Title = restjobs.SnapshotTitle(ticket)
	return row, nil
}

func (v viewer) linkedTickets(edges []restjobs.BlockerLink, includeHidden bool) ([]linkedTicket, error) {
	rows := make([]linkedTicket, 0, len(edges))
	for _, edge := range edges {
		row, err := v.linkedTicket(edge)
		if err != nil {
			return nil, err
		}
		if row.ID != "" {
			row.AssetID = v.h.ticketAssetID(row.ID)
		} else if !includeHidden {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (v viewer) blockerFields(ctx context.Context, ids []string) (map[string]restjobs.BlockerFields, error) {
	store, err := v.h.blockerStore()
	if err != nil {
		return nil, err
	}
	links, err := store.Blockers(ctx, ids)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]restjobs.BlockerFields, len(ids))
	titles := map[string]string{} // Many tickets of a list can wait for the same one.
	for _, id := range ids {
		l := links[id]
		row := restjobs.BlockerFields{BlockedCount: len(l.WaitingFor), StartPending: l.Pending, StartReason: l.Reason}
		if row.BlockedCount == 1 {
			link := l.WaitingFor[0]
			title, known := titles[link.ID]
			if !known {
				ticket, err := v.linkedTicket(link)
				if err != nil {
					return nil, err
				}
				title = ticket.Title
				titles[link.ID] = title
			}
			row.BlockedByTitle = title
		}
		fields[id] = row
	}
	return fields, nil
}
func (v viewer) fillBlockers(ctx context.Context, rows []restjobs.ThreadSummary) error {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	fields, err := v.blockerFields(ctx, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		rows[i].BlockerFields = fields[rows[i].ID]
	}
	return nil
}

var blockerID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func (h *Handler) threadBlockers(c routeCall) {
	w, r, id := c.w, c.r, c.params["id"]
	v := h.viewer(r, c.caller)
	store, err := h.blockerStore()
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		_, _, err = v.Thread(id)
	} else {
		_, err = v.OwnThread(id)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		h.writeManagerError(w, restjobs.ErrInvalidInput)
		return
	}
	if r.Method != http.MethodGet {
		target := c.params["blocker_id"]
		add := r.Method == http.MethodPut
		opaque := !add && strings.HasPrefix(target, "relation-")
		if !blockerID.MatchString(strings.TrimPrefix(target, "relation-")) || add && strings.HasPrefix(target, "relation-") {
			h.writeManagerError(w, restjobs.ErrInvalidInput)
			return
		}
		if !opaque {
			if _, _, err = v.Thread(target); err != nil {
				h.writeManagerError(w, err)
				return
			}
		}
		if err := store.SetBlockerAs(id, target, c.caller.ID, v.operator(), add); err != nil {
			h.writeManagerError(w, err)
			return
		}
		if !add {
			h.drainStarts(r.Context())
		}
	}
	links, err := store.Blockers(r.Context(), []string{id})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	var response blockerResponse
	response.Blockers, err = v.linkedTickets(links[id].WaitingFor, true)
	if err == nil {
		response.Blocks, err = v.linkedTickets(links[id].Blocks, false)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, 200, response)
}

// RunPendingStarts handles restart and retries after queue pressure. The store checks
// the assignment identity under the admission lock before consuming it.
func (h *Handler) RunPendingStarts(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		h.drainStarts(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// startFailures says once a minute for each kind that waiting starts fail. It names no ticket and no person.
type startFailures struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (f *startFailures) failed(ctx context.Context, what string) {
	if ctx.Err() != nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if time.Since(f.last[what]) < time.Minute {
		return
	}
	if f.last == nil {
		f.last = map[string]time.Time{}
	}
	f.last[what] = time.Now()
	log.Printf("blockers: %s; it will be tried again", what)
}

func (h *Handler) drainStarts(ctx context.Context) {
	store, err := h.blockerStore()
	if err != nil {
		return
	}
	pending, err := store.ReadyStarts(ctx)
	if err != nil {
		h.startLog.failed(ctx, "waiting starts could not be read")
		return
	}
	for _, p := range pending {
		if ctx.Err() != nil {
			return
		}
		caller, enabled := h.enabledPerson(p.RequestedBy)
		if h.isAdmin(p.RequestedBy) {
			caller = restserver.Principal{ID: p.RequestedBy, Role: "operator"}
			enabled = true
		}
		reason := ""
		if !enabled {
			reason = restjobs.CannotStart
		} else {
			ticket, err := h.viewerOf(caller).OwnThread(p.ThreadID)
			switch {
			case errors.Is(err, restjobs.ErrNotFound):
				reason = restjobs.CannotStart
			case err != nil:
				h.startLog.failed(ctx, "the ticket of a waiting start could not be read")
				continue
			case !h.assignmentAllowed(restjobs.ThreadRepository(ticket)):
				reason = restjobs.CannotStart
			case p.Agent != restjobs.AgentAutomatic && h.agentChoiceError(p.Agent) != "":
				reason = restjobs.NeedsAssignment
			}
		}
		if err := store.ReleaseStart(p, reason); errors.Is(err, restjobs.ErrQueueFull) || errors.Is(err, restjobs.ErrManagerClosed) {
			return
		} else if err != nil {
			h.startLog.failed(ctx, "a waiting start could not be released")
		}
	}
}
