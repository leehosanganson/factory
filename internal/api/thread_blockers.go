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

// blockerReader reads each linked ticket once, because many tickets of a list can wait for the same one.
type blockerReader struct {
	v    viewer
	read map[string]linkedTicket
}

func (v viewer) blockerReader() blockerReader { return blockerReader{v, map[string]linkedTicket{}} }

// ticket returns the linked ticket, or an empty one when the person may not open it.
func (r blockerReader) ticket(id string) (linkedTicket, error) {
	row, known := r.read[id]
	if known {
		return row, nil
	}
	ticket, _, err := r.v.Thread(id)
	if err == nil {
		row = linkedTicket{ID: id, Title: restjobs.SnapshotTitle(ticket)}
	} else if !errors.Is(err, restjobs.ErrNotFound) {
		return row, err
	}
	r.read[id] = row
	return row, nil
}

// split separates the tickets the person may open from the links to the others.
func (r blockerReader) split(links []restjobs.BlockerLink) (open []linkedTicket, hidden []restjobs.BlockerLink, err error) {
	open = make([]linkedTicket, 0, len(links))
	for _, link := range links {
		row, err := r.ticket(link.ID)
		if err != nil {
			return nil, nil, err
		}
		if row.ID == "" {
			hidden = append(hidden, link)
			continue
		}
		row.RelationID = "relation-" + link.RelationID
		open = append(open, row)
	}
	return open, hidden, nil
}

// hiddenBlockers names all blockers of a ticket that a person may not open. It comes from the ticket alone, so it does
// not tell how many there are.
func hiddenBlockers(threadID string) string { return "relation-" + threadID }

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
	reader := v.blockerReader()
	for _, id := range ids {
		l := links[id]
		open, hidden, err := reader.split(l.WaitingFor)
		if err != nil {
			return nil, err
		}
		row := restjobs.BlockerFields{BlockedCount: len(open), StartPending: l.Pending, StartReason: l.Reason}
		if len(hidden) > 0 {
			row.BlockedCount++
		} else if len(open) == 1 {
			row.BlockedByTitle = open[0].Title
		}
		fields[id] = row
	}
	return fields, nil
}

// blockerEntries is the history as this person may know it. The blockers they may not open count as one, so only the
// first one added and the last one removed show.
func (v viewer) blockerEntries(events []restjobs.BlockerEvent) ([]restjobs.ThreadEntry, error) {
	var entries []restjobs.ThreadEntry
	reader, waiting := v.blockerReader(), map[string]bool{}
	for _, event := range events {
		if event.Blocker == "" {
			clear(waiting) // All blockers cleared.
		} else if ticket, err := reader.ticket(event.Blocker); err != nil {
			return nil, err
		} else if ticket.ID == "" {
			before := len(waiting)
			if event.Kind == "blocker_added" || event.Kind == restjobs.BlockerReopened {
				waiting[event.Blocker] = true
			} else {
				delete(waiting, event.Blocker)
			}
			if before > 0 && len(waiting) > 0 || before == len(waiting) {
				continue
			}
		}
		if event.Kind == restjobs.BlockerFinished || event.Kind == restjobs.BlockerReopened {
			continue
		}
		entries = append(entries, event.Entry())
	}
	return entries, nil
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
		if target == hiddenBlockers(id) {
			err = v.removeHiddenBlockers(r.Context(), store, id)
			if errors.Is(err, restjobs.ErrBlockersChanged) {
				writeError(w, http.StatusConflict, "thread_changed", "This ticket changed meanwhile. Read it again.")
				return
			}
		} else {
			err = store.SetBlockerAs(id, target, c.caller.ID, v.operator(), add)
		}
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if !add {
			h.wakeStarts()
		}
	}
	links, err := store.Blockers(r.Context(), []string{id})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	reader := v.blockerReader()
	var response blockerResponse
	var hidden []restjobs.BlockerLink
	response.Blockers, hidden, err = reader.split(links[id].WaitingFor)
	if err == nil {
		response.Blocks, _, err = reader.split(links[id].Blocks)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	for _, rows := range [][]linkedTicket{response.Blockers, response.Blocks} {
		for i := range rows {
			rows[i].AssetID = h.ticketAssetID(rows[i].ID)
		}
	}
	if len(hidden) > 0 {
		response.Blockers = append(response.Blockers, linkedTicket{RelationID: hiddenBlockers(id)})
	}
	writeJSON(w, 200, response)
}

func (v viewer) removeHiddenBlockers(ctx context.Context, store restjobs.BlockerStore, id string) error {
	for range 3 {
		links, err := store.Blockers(ctx, []string{id})
		if err != nil {
			return err
		}
		expected := links[id]
		_, hidden, err := v.blockerReader().split(expected.WaitingFor)
		if err != nil {
			return err
		}
		var targets []string
		for _, link := range hidden {
			targets = append(targets, link.ID)
		}
		err = store.RemoveBlockersAs(id, targets, v.caller.ID, v.operator(), &expected)
		if !errors.Is(err, restjobs.ErrBlockersChanged) {
			return err
		}
	}
	return restjobs.ErrBlockersChanged
}

// wakeStarts lets RunPendingStarts look now. A request never waits for the starts of other people.
func (h *Handler) wakeStarts() {
	select {
	case h.startWake <- struct{}{}:
	default:
	}
}

// RunPendingStarts handles restart and retries after queue pressure. The store checks
// the assignment identity under the admission lock before consuming it.
func (h *Handler) RunPendingStarts(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	for {
		h.drainStarts(ctx)
		// Wait from here, so that a slow record does not keep the loop busy all the time.
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		case <-h.startWake:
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
	agents := h.agentStatuses()
	for _, p := range pending {
		if ctx.Err() != nil {
			return
		}
		operation := h.notebookOperation(ctx)
		allowed, known := h.assignmentIn(operation, p.Repository)
		if !known {
			continue // The folder report or its location can still become known.
		}
		agent, known := agents[p.Agent]
		if !known && p.Agent != restjobs.AgentAutomatic {
			continue // Neither is every agent saved, only reported.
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
			person := h.viewerOf(caller)
			person.locations = operation
			ticket, err := person.OwnThread(p.ThreadID)
			switch {
			case errors.Is(err, restjobs.ErrNotFound):
				reason = restjobs.CannotStart
			case err != nil:
				h.startLog.failed(ctx, "the ticket of a waiting start could not be read")
				continue
			case !allowed:
				reason = restjobs.CannotStart
			case agent.Removed:
				reason = restjobs.NeedsAssignment
			case ticket.Thread.GitHub != nil:
				if !h.refreshIssue(ctx, ticket, true) {
					reason = restjobs.CannotStart
				} else {
					p.IssueVersion = ticket.Thread.GitHub.Version
				}
			}
		}
		if err := store.ReleaseStart(p, reason); errors.Is(err, restjobs.ErrQueueFull) || errors.Is(err, restjobs.ErrManagerClosed) {
			return
		} else if err != nil {
			h.startLog.failed(ctx, "a waiting start could not be released")
		}
	}
}
