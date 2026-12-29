package restapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type proposalStore interface {
	PlanningGoal(thread string) (string, error)
	Propose(context.Context, string, string, restjobs.GoalProposal) error
	GoalProposals(context.Context, string, string) ([]restjobs.GoalProposal, error)
	CheckGoalAccept(context.Context, string, string, string, []string) error
	ProposalPlans(context.Context, string, []string) ([]string, error)
	DismissProposals(context.Context, string, []string, string, []string, bool) error
}

type goalPlan struct {
	ThreadID string `json:"thread_id"`
	Kind     string `json:"assignee_kind"`
	Assignee string `json:"assignee"`
	Name     string `json:"assignee_name"`
	State    string `json:"state"`
	SendBack bool   `json:"can_send_back"`
}

func canSendBackPlan(s restjobs.ThreadSnapshot, caller string) bool {
	return restjobs.HoldsThread(caller, s.Thread.Submitter, s.Thread.Owner) && len(s.Jobs) > 0 && s.Thread.Agent != ""
}

// canPlan reports whether an agent can plan here now. As with any ticket, the project may still have to reach the Worker.
func (h *Handler) canPlan(v viewer, alias, agent string) bool {
	allowed, _ := h.assignmentIn(v.notebookContext(), alias)
	if _, ok := v.proposalStore(); !ok || !allowed {
		return false
	}
	statuses := h.agentStatuses()
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for _, worker := range h.harness.isolation {
		if worker.handIn && !worker.silent(h.now()) && slices.ContainsFunc(worker.ready, func(name string) bool { return (agent == "" || name == agent) && statuses[name].Ready }) {
			return true
		}
	}
	return false
}

func (h *Handler) planning(r *http.Request, v viewer, goal string) (*goalPlan, []restjobs.GoalProposal, error) {
	out := []restjobs.GoalProposal{}
	goals, err := v.goals()
	if err != nil {
		return nil, nil, err
	}
	id, err := goals.OpenPlan(goal)
	if err != nil {
		return nil, nil, err
	}
	var plan *goalPlan
	if id != "" {
		s, _, err := v.Thread(id)
		if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
			return nil, nil, err
		}
		if err == nil {
			row := goalRequestView(s, v.caller, v.teammate)
			state := string(row.State)
			// Only holders can distinguish queued work from a running plan.
			if !row.Mine && row.State == restjobs.ThreadStateWorking {
				state = "assigned"
			}
			plan = &goalPlan{ThreadID: id, State: state, Kind: "person", Assignee: s.Thread.Owner, SendBack: canSendBackPlan(s, v.caller.ID)}
			if s.Thread.Agent != "" {
				plan.Kind, plan.Assignee, plan.Name = "agent", s.Thread.Agent, agentLabel(s.Thread.Agent, h.agentStatuses())
			} else if plan.Assignee != "" {
				plan.Name = h.PersonName(plan.Assignee)
			}
		}
	}
	if store, ok := v.proposalStore(); ok {
		proposals, err := store.GoalProposals(r.Context(), goal, "")
		if err != nil {
			return nil, nil, err
		}
		visible := map[string]bool{}
		for _, p := range proposals {
			if _, ok := visible[p.ThreadID]; !ok {
				_, _, err = v.Thread(p.ThreadID)
				if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
					return nil, nil, err
				}
				visible[p.ThreadID] = err == nil
			}
			if visible[p.ThreadID] {
				out = append(out, p)
			}
		}
	}
	return plan, out, nil
}

func (h *Handler) planAction(w http.ResponseWriter, r *http.Request, caller restserver.Principal, id, action string) {
	v := h.viewer(r, caller)
	goal, err := v.Goal(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if !goal.CanEdit(caller.ID, v.operator()) {
		h.writeManagerError(w, restjobs.ErrGoalForbidden)
		return
	}
	if goal.ClosedAt != nil {
		h.writeManagerError(w, restjobs.ErrGoalClosed)
		return
	}
	if action == "plan" || action == "plan/send-back" || action == "proposals/accept" {
		keys := r.Header.Values("Idempotency-Key")
		if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 256 {
			writeError(w, 400, "invalid_request", "A single Idempotency-Key is required.")
			return
		}
	}
	if action == "plan" {
		h.startPlan(w, r, v, goal)
		return
	}
	store, ok := v.proposalStore()
	if !ok {
		h.writeManagerError(w, restjobs.ErrNotFound)
		return
	}
	if action == "plan/send-back" {
		var input struct {
			ID      string `json:"plan_id"`
			Comment string `json:"comment"`
		}
		if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"plan_id", "comment"}, &input) {
			return
		}
		if input.ID == "" {
			writeError(w, 400, "invalid_request", "Specify the planning ticket.")
			return
		}
		goals, err := v.goals()
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		thread, err := goals.OpenPlan(id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if thread != input.ID {
			writeError(w, 409, "plan_changed", "This plan is no longer open.")
			return
		}
		s, err := v.OwnThread(thread)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if !canSendBackPlan(s, caller.ID) {
			writeError(w, 409, "cannot_start", "Cannot send back this plan.")
			return
		}
		h.discussion(w, r, thread, "plan", caller, input.Comment)
		return
	}
	var input struct {
		IDs []string `json:"ids"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"ids"}, &input) {
		return
	}
	if len(input.IDs) == 0 || slices.Contains(input.IDs, "") {
		h.writeManagerError(w, restjobs.ErrInvalidInput)
		return
	}
	seen := make(map[string]bool, len(input.IDs))
	input.IDs = slices.DeleteFunc(input.IDs, func(id string) bool { duplicate := seen[id]; seen[id] = true; return duplicate })
	if action == "proposals/accept" {
		h.acceptProposals(w, r, v, goal, store, input.IDs)
		return
	}
	plans, err := store.ProposalPlans(r.Context(), id, input.IDs)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	for _, plan := range plans {
		if _, _, err = v.Thread(plan); err != nil {
			h.writeManagerError(w, err)
			return
		}
	}
	if err = store.DismissProposals(r.Context(), id, plans, caller.ID, input.IDs, action == "proposals/dismiss"); err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, 200, struct{}{})
}

func (h *Handler) startPlan(w http.ResponseWriter, r *http.Request, v viewer, g restjobs.Goal) {
	var input struct {
		Kind string `json:"assignee_kind"`
		ID   string `json:"assignee"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"assignee_kind", "assignee"}, &input) {
		return
	}
	t := restjobs.Ticket{Repository: g.Repository, PlanGoal: g.ID, GoalOperator: v.operator(), Sessions: true}
	switch input.Kind {
	case "person":
		if !h.assignableOwner(r, input.ID, g.Repository) {
			writeError(w, 400, "invalid_owner", "Choose an active person.")
			return
		}
		t.Owner = input.ID
	case "agent":
		if input.ID == "" || !h.canPlan(v, g.Repository, input.ID) {
			writeError(w, 409, "agent_unavailable", "Agent unavailable.")
			return
		}
		t.PlanAgent = input.ID
	default:
		h.writeManagerError(w, restjobs.ErrInvalidInput)
		return
	}
	snapshots, err := goalRequests(v, g.ID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	lines := []string{"Plan: " + g.Name, "Tickets you hand in are suggestions. They start no work.", g.Description}
	if g.DueDate != "" {
		lines = append(lines, "Due: "+g.DueDate)
	}
	for _, s := range snapshots {
		// The plan outlives the editor's access and can be read by anyone in this project.
		if s.Thread.CompletedAt != nil || restjobs.ThreadRepository(s) != g.Repository ||
			slices.ContainsFunc(s.Jobs, func(job restjobs.Snapshot) bool { return job.Request.Repository != g.Repository }) {
			continue
		}
		if title := restjobs.SnapshotPublicTitle(s); title != "" {
			lines = append(lines, "- "+title)
		}
	}
	t.Task = strings.Join(lines, "\n")
	writer, ok := h.threadWriter(w, v)
	if !ok {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	created, _, err := writer.CreateTicketAs(key, v.caller.ID, t)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"thread_id": created.Thread.ID})
}

type proposalTicket struct {
	ID       string `json:"proposal_id"`
	ThreadID string `json:"thread_id"`
	AssetID  string `json:"asset_id"`
}
type proposalFailure struct {
	ID   string `json:"proposal_id"`
	Code string `json:"code"`
}

func (h *Handler) acceptProposals(w http.ResponseWriter, r *http.Request, v viewer, g restjobs.Goal, store proposalStore, ids []string) {
	writer, ok := h.threadWriter(w, v)
	if !ok {
		return
	}
	if err := store.CheckGoalAccept(r.Context(), g.ID, v.caller.ID, strings.TrimSpace(r.Header.Get("Idempotency-Key")), ids); err != nil {
		h.writeManagerError(w, err)
		return
	}
	tickets := []proposalTicket{}
	failed := []proposalFailure{}
	for _, id := range ids {
		rows, err := store.GoalProposals(r.Context(), g.ID, id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		if len(rows) == 0 {
			failed = append(failed, proposalFailure{id, "not_found"})
			continue
		}
		p := rows[0]
		if _, _, err = v.Thread(p.ThreadID); err != nil {
			h.writeManagerError(w, err)
			return
		}
		if p.Accepted == "" {
			created, _, err := writer.CreateTicketAs("proposal:"+id, v.caller.ID, restjobs.Ticket{Repository: g.Repository, Task: strings.TrimSpace(p.Title + "\n\n" + p.Body), Via: p.ByName, Owner: v.caller.ID, Sessions: true, Proposal: id, ProposalGoal: g.ID, GoalOperator: v.operator()})
			switch {
			case err == nil:
				p.Accepted = created.Thread.ID
			case errors.Is(err, restjobs.ErrIdempotencyConflict):
				// Another editor may have won since the read. Return the same ticket to both.
				rows, err = store.GoalProposals(r.Context(), g.ID, id)
				if err != nil || len(rows) == 0 || rows[0].Accepted == "" {
					h.writeManagerError(w, restjobs.ErrIdempotencyConflict)
					return
				}
				p = rows[0]
			case errors.Is(err, restjobs.ErrGoalLimit):
				failed = append(failed, proposalFailure{id, "goal_limit"})
				continue
			default:
				h.writeManagerError(w, err)
				return
			}
		}
		tickets = append(tickets, proposalTicket{id, p.Accepted, h.ticketAssetID(p.Accepted)})
	}
	writeJSON(w, 200, struct {
		Tickets []proposalTicket  `json:"tickets"`
		Failed  []proposalFailure `json:"failed"`
	}{tickets, failed})
}
