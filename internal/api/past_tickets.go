package restapi

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// pastTicketStore is optional: without it, or without asset IDs, an agent gets no past tickets.
type pastTicketStore interface {
	restjobs.AssetIDStore
	PastTickets(ctx context.Context, folders []string, jobID, threadID string) ([]restjobs.PastTicket, error)
}

// remotePastTicketDTO is one finished ticket. Its texts are as people and agents wrote them; the Worker makes them safe.
type remotePastTicketDTO struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Finished time.Time `json:"finished"`
	// Request is missing when the person the run is for sees only the title of this ticket.
	Request string `json:"request,omitempty"`
	// Answer is missing when no run of the ticket left one.
	Answer string `json:"answer,omitempty"`
}

// pastTickets are the finished tickets of sharedFolders, the newest first and only as many as fit in a claim. Everyone
// who may open them reads the title and the answer. What was asked is for the people of the ticket and administrators,
// as it is for a mentioned agent.
func (h *Handler) pastTickets(ctx context.Context, job restjobs.Snapshot) ([]remotePastTicketDTO, error) {
	store, ok := h.manager.(pastTicketStore)
	if !ok {
		return nil, nil
	}
	folders, err := h.sharedFolders(ctx, job.Request.Repository)
	if err != nil {
		return nil, err
	}
	person, own := job.Submitter, ""
	if reply := job.Request.Reply; reply != nil {
		person, own = reply.RequestedBy, reply.ThreadID
	}
	tickets, err := store.PastTickets(ctx, folders, job.ID, own)
	if err != nil {
		return nil, err
	}
	refs := make([]restjobs.AssetRef, len(tickets))
	for i, ticket := range tickets {
		refs[i] = restjobs.AssetRef{Kind: restjobs.AssetTicket, Ref: ticket.ThreadID}
	}
	numbers, err := store.AssetNumbers(ctx, refs)
	if err != nil {
		return nil, err
	}
	admin := h.isAdmin(person)
	var list []remotePastTicketDTO
	size := 0
	for i, ticket := range tickets {
		past := remotePastTicketDTO{
			ID: assetID(numbers[refs[i]]), Title: restjobs.TaskTitle(ticket.Task), Finished: ticket.Finished.UTC(),
			Answer: cutPastText(shownReply(&restjobs.VerificationEvidence{Reply: ticket.Answer, AwaitingAnswer: &restjobs.AwaitingAnswer{Question: ticket.Question}})),
		}
		if admin || restjobs.HoldsThread(person, ticket.Submitter, ticket.Owner) {
			past.Request = cutPastText(ticket.Task)
		}
		// Measured as it is sent, because some characters take six bytes there.
		written, err := json.Marshal(past)
		if err != nil {
			return nil, err
		}
		if size += len(written) + len(","); size > restjobs.MaxPastTicketsBytes {
			break
		}
		list = append(list, past)
	}
	return list, nil
}

// cutPastText cuts what was asked or answered to half the text of one ticket, on a whole character, and says so.
func cutPastText(text string) string {
	const limit, mark = restjobs.MaxPastTicketBytes / 2, "\n[The rest is left out.]"
	if len(text) <= limit {
		return text
	}
	end := limit - len(mark)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.TrimSpace(text[:end]) + mark
}
