package restjobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

var (
	ErrBlockersChanged = errors.New("ticket blockers changed")
	ErrThreadBlocked   = errors.New("ticket is waiting for another ticket")
	ErrBlockerCycle    = errors.New("tickets cannot wait for each other")
	ErrBlockerLimit    = errors.New("a ticket can wait for at most 20 tickets")
	ErrBlockerState    = errors.New("only an unstarted ticket can wait for an unfinished ticket in the same project")
)

// MaxBlockers is how many links one ticket keeps, also those to finished blockers. A new link drops the oldest finished
// one when there is no room. If that blocker is opened again, it no longer holds the ticket, so undo cannot pass the
// limit. An editor who fills the list learns from the limit how many blockers they may not open. That is accepted: it
// is a number only.
const MaxBlockers = 20

// BlockerFields is filled only after the viewer has checked access to the other ticket.
type BlockerFields struct {
	BlockedCount   int    `json:"blocked_count"`
	BlockedByTitle string `json:"blocked_by_title,omitempty"`
	StartPending   bool   `json:"start_pending"`
	StartReason    string `json:"start_reason,omitempty"`
}

type BlockerStore interface {
	SetBlockerAs(id, target, actor string, operator, add bool) error
	// RemoveBlockersAs removes all given links in one change, or none. If expected is non-nil,
	// the active links must still match expected.WaitingFor, including their relation IDs.
	RemoveBlockersAs(id string, targets []string, actor string, operator bool, expected *BlockerLinks) error
	Blockers(context.Context, []string) (map[string]BlockerLinks, error)
	BlockerEvents(context.Context, string) ([]BlockerEvent, error)
	// ReadyStarts returns every start that nothing holds, so that one which cannot go on does not hide another.
	ReadyStarts(context.Context) ([]PendingStart, error)
	// ReleaseStart starts the work, or ends the waiting start with a reason: the one given, or CannotStart when the
	// person who asked may no longer start it.
	ReleaseStart(PendingStart, string) error
}

type BlockerLink struct{ ID, RelationID string }
type BlockerLinks struct {
	WaitingFor, Blocks []BlockerLink
	Pending            bool
	Reason             string
}
type PendingStart struct {
	// IssueVersion is supplied only after a fresh read at release time.
	IssueVersion                               string
	ThreadID, Agent, RequestedBy, AssignmentID string
	// Repository is set by ReadyStarts.
	Repository string
}

// BlockerEvent is a line of a ticket's history. Blocker is the other ticket, which the reader may not be allowed to open.
type BlockerEvent struct {
	ID, Kind, Blocker string
	At                time.Time
}

// These kinds only keep the history right about which blockers still held a ticket. Nobody sees them as an entry.
const (
	BlockerFinished = "blocker_finished"
	BlockerReopened = "blocker_reopened"
)

const (
	NeedsAssignment = "needs_assignment"
	CannotStart     = "cannot_start"
)

type blockerEdge struct {
	relation, actor string
	addedAt         time.Time
}

type ticketWait struct {
	blockers   map[string]blockerEdge
	dependents map[string]bool
	pending    *PendingStart
	reason     string
	history    []BlockerEvent
}

// Entry is a status entry, which every version of the web app shows as an event and not as a comment.
func (e BlockerEvent) Entry() ThreadEntry {
	body := map[string]string{"blocker_added": "Added a blocker.", "blocker_removed": "Removed a blocker.", "unblocked": "All blockers cleared."}[e.Kind]
	return ThreadEntry{ID: e.ID, Kind: "status", Body: body, CreatedAt: e.At, AuthorKind: "system", Delivery: "none", Mentions: []Mention{}}
}

func (m *LocalManager) waitingFor(t *threadRecord) (links []BlockerLink) {
	for id, edge := range t.blockers {
		if b := m.threads[id]; b != nil && b.completedAt == nil {
			links = append(links, BlockerLink{id, edge.relation})
		}
	}
	return links
}

func (m *LocalManager) blocked(t *threadRecord) bool { return len(m.waitingFor(t)) > 0 }

// startedLocked uses up a waiting start and drops the links once work starts or the ticket is complete, so a blocker
// that is opened again does not hold it.
func (m *LocalManager) startedLocked(t *threadRecord) {
	t.pending, t.reason = nil, ""
	for id := range t.blockers {
		if b := m.threads[id]; b != nil {
			delete(b.dependents, t.id)
		}
	}
	t.blockers = nil
}

func (m *LocalManager) reaches(from, to string) bool {
	seen := map[string]bool{}
	stack := []string{from}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == to {
			return true
		}
		if t := m.threads[id]; !seen[id] && t != nil && t.completedAt == nil {
			seen[id] = true
			for b := range t.blockers {
				stack = append(stack, b)
			}
		}
	}
	return false
}

func (m *LocalManager) recordBlocker(t *threadRecord, kind, blocker string) {
	id, _ := newJobID()
	if len(t.history) >= m.config.MaxEventsPerJob {
		t.history = t.history[1:]
	}
	t.history = append(t.history, BlockerEvent{id, kind, blocker, time.Now().UTC()})
	m.touchThreadLocked(t.id)
}
func (m *LocalManager) releaseLocked(t *threadRecord) {
	if !m.blocked(t) {
		m.recordBlocker(t, "unblocked", "")
	}
}

func (m *LocalManager) SetBlockerAs(id, target, actor string, operator, add bool) error {
	if !add {
		return m.RemoveBlockersAs(id, []string{target}, actor, operator, nil)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.changeThreadLocked(id, actor, operator)
	if err != nil {
		return err
	}
	b := m.threads[target]
	if b == nil {
		return ErrNotFound
	}
	if _, ok := t.blockers[target]; ok {
		return nil
	}
	if t.startedAt != nil || t.completedAt != nil || len(t.jobIDs) > 0 || b.completedAt != nil || t.repository != ThreadRepository(m.threadSnapshotLocked(b)) {
		return ErrBlockerState
	}
	drop := ""
	if len(t.blockers) >= MaxBlockers {
		for other, edge := range t.blockers {
			if o := m.threads[other]; (o == nil || o.completedAt != nil) && (drop == "" || edge.addedAt.Before(t.blockers[drop].addedAt)) {
				drop = other
			}
		}
		if drop == "" {
			return ErrBlockerLimit
		}
	}
	if m.reaches(target, id) {
		return ErrBlockerCycle
	}
	relation, err := newJobID()
	if err != nil {
		return err
	}
	if drop != "" {
		m.unlinkLocked(t, drop)
	}
	if t.blockers == nil {
		t.blockers = map[string]blockerEdge{}
	}
	if b.dependents == nil {
		b.dependents = map[string]bool{}
	}
	t.blockers[target] = blockerEdge{relation, actor, time.Now().UTC()}
	b.dependents[id] = true
	m.recordBlocker(t, "blocker_added", target)
	m.touchThreadLocked(target)
	return nil
}

func (m *LocalManager) unlinkLocked(t *threadRecord, target string) {
	delete(t.blockers, target)
	if b := m.threads[target]; b != nil {
		delete(b.dependents, t.id)
	}
}

func (m *LocalManager) RemoveBlockersAs(id string, targets []string, actor string, operator bool, expected *BlockerLinks) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.changeThreadLocked(id, actor, operator)
	if err != nil {
		return err
	}
	waiting := m.waitingFor(t)
	if expected != nil && !sameBlockers(waiting, expected.WaitingFor) {
		return ErrBlockersChanged
	}
	blocked := len(waiting) > 0
	for _, target := range targets {
		if relation, ok := strings.CutPrefix(target, "relation-"); ok {
			for other, edge := range t.blockers {
				if edge.relation == relation {
					target = other
				}
			}
		}
		if _, ok := t.blockers[target]; ok {
			m.unlinkLocked(t, target)
			m.recordBlocker(t, "blocker_removed", target)
			m.touchThreadLocked(target)
		}
	}
	if blocked {
		m.releaseLocked(t)
	}
	return nil
}

// The store returns unique links in no particular order, at most MaxBlockers.
func sameBlockers(current, expected []BlockerLink) bool {
	if len(current) != len(expected) {
		return false
	}
	for _, link := range current {
		if !slices.Contains(expected, link) {
			return false
		}
	}
	return true
}

func (m *LocalManager) Blockers(ctx context.Context, ids []string) (map[string]BlockerLinks, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]BlockerLinks{}
	for _, id := range ids {
		t := m.threads[id]
		if t == nil {
			continue
		}
		links := BlockerLinks{WaitingFor: m.waitingFor(t), Pending: t.pending != nil && t.reason == "", Reason: t.reason}
		if t.completedAt == nil {
			for d := range t.dependents {
				if dep := m.threads[d]; dep != nil {
					links.Blocks = append(links.Blocks, BlockerLink{d, dep.blockers[id].relation})
				}
			}
		}
		out[id] = links
	}
	return out, ctx.Err()
}
func (m *LocalManager) BlockerEvents(ctx context.Context, id string) ([]BlockerEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil {
		return slices.Clone(t.history), ctx.Err()
	}
	return nil, ErrNotFound
}
func (m *LocalManager) ReadyStarts(ctx context.Context) ([]PendingStart, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ready []PendingStart
	for _, t := range m.threads {
		if t.pending != nil && t.reason == "" && !m.blocked(t) {
			p := *t.pending
			p.Repository = t.repository
			ready = append(ready, p)
		}
	}
	return ready, ctx.Err()
}
func (m *LocalManager) ReleaseStart(p PendingStart, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	t := m.threads[p.ThreadID]
	if t == nil || t.pending == nil || t.pending.AssignmentID != p.AssignmentID || t.reason != "" || m.blocked(t) {
		return nil
	}
	if t.agent != p.Agent || t.completedAt != nil || t.startedAt != nil || len(t.jobIDs) > 0 {
		t.pending = nil
		return nil
	}
	if t.ticket != nil && !t.ticket.GitHub.accepts(p.IssueVersion) {
		reason = CannotStart
	}
	if !m.people.Load().mayStart(p.RequestedBy, t.submitter, t.owner) {
		reason = CannotStart
	}
	if reason != "" {
		t.reason = reason
		m.touchThreadLocked(t.id)
		return nil
	}
	_, err := m.admitMemberLocked(t, p.RequestedBy, ticketRequest(t.repository, t.task, p.Agent))
	return err
}
