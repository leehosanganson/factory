package restapi

import (
	"context"
	"errors"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// replyPrompt writes what a mentioned agent is told, when a Worker takes its reply. The agent sees what the person who
// mentioned it can still read: the ticket text (frozen at admission for imports), or just the title when they only read
// its discussion. The error is ErrNotFound when the person can no longer open the ticket or the project. project says that
// the agent gets a copy of the project, and handIn that it can leave new notes and tickets. The second result names the
// ticket when that copy may start from its earlier work: not while a run is changing it, and not when the ticket is done.
func (h *Handler) replyPrompt(ctx context.Context, request restjobs.Request, project, handIn bool) (string, string, error) {
	person := h.backgroundViewer(request.Reply.RequestedBy, h.accessReader())
	thread, err := person.OwnThread(request.Reply.ThreadID)
	readsText := err == nil
	if errors.Is(err, restjobs.ErrNotFound) {
		thread, err = person.Discussion(request.Reply.ThreadID)
	}
	if err != nil {
		return "", "", err
	}
	if !person.CanOpen(request.Repository) {
		return "", "", restjobs.ErrNotFound
	}
	comments, replies, err := person.Entries(ctx, thread)
	if err != nil {
		return "", "", err
	}
	told := restjobs.ReplyContext{Agent: request.Reply.AgentName, Discussion: request.Task, Project: project, HandIn: handIn}
	if thread.Thread.GitHub != nil {
		// A reply queued before snapshots existed cannot safely use the live report.
		if request.ReviewedTask == "" {
			return "", "", restjobs.ErrNotFound
		}
		told.Title = request.ReviewedTitle
		if readsText {
			told.Ticket = request.ReviewedTask
		}
	} else {
		told.Title = restjobs.SnapshotTitle(thread)
		if readsText {
			told.Ticket = thread.Thread.Task
			if len(thread.Jobs) > 0 {
				told.Ticket = thread.Jobs[0].Request.Task
			}
		}
	}
	var question, exchange string
	for _, entry := range timeline(thread, comments, replies, person.caller.ID) {
		if readsText && entry.Kind == "question" {
			question = entry.Body
		} else if question != "" && entry.Kind == "request" {
			exchange = "Question: " + question + "\nAnswer: " + entry.Body + "\n"
			question = ""
		}
		if entry.Kind == "result" || entry.Kind == "question" {
			told.LastRun = entry.Body
		}
	}
	told.LastRun = exchange + told.LastRun
	earlier := ""
	if project && thread.Thread.CompletedAt == nil && len(thread.Jobs) > 0 && !slices.ContainsFunc(thread.Jobs, func(job restjobs.Snapshot) bool { return !job.Status.Terminal() }) {
		earlier = thread.Thread.ID
	}
	return told.Prompt(), earlier, nil
}
