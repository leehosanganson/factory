package restapi

import (
	"context"
	"errors"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// replyPrompt writes what a mentioned agent is told, when a Worker takes its reply. The agent sees what the person who
// mentioned it sees now: the full ticket text when the person may change the ticket, and the title when they only read
// its discussion. The error is ErrNotFound when the person can no longer open the ticket.
func (h *Handler) replyPrompt(ctx context.Context, request restjobs.Request) (string, error) {
	person := h.backgroundViewer(request.Reply.RequestedBy, h.accessReader())
	thread, err := person.OwnThread(request.Reply.ThreadID)
	readsText := err == nil
	if errors.Is(err, restjobs.ErrNotFound) {
		thread, err = person.Discussion(request.Reply.ThreadID)
	}
	if err != nil {
		return "", err
	}
	comments, replies, err := person.Entries(ctx, thread)
	if err != nil {
		return "", err
	}
	told := restjobs.ReplyContext{Agent: request.Reply.AgentName, Title: restjobs.SnapshotTitle(thread), Discussion: request.Task}
	if readsText {
		told.Ticket = thread.Thread.Task
		if len(thread.Jobs) > 0 {
			told.Ticket = thread.Jobs[0].Request.Task
		}
	}
	for _, entry := range timeline(thread, comments, replies, person.caller.ID) {
		if entry.Kind == "result" || entry.Kind == "question" {
			told.LastRun = entry.Body
		}
	}
	return told.Prompt(), nil
}
