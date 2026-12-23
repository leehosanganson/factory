package restapi

import (
	"context"
	"errors"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// This file is the one place that decides what a person may open. A handler reads tickets through a viewer
// and changes them through the narrow writers below; access_guard_test.go refuses other ways in.

// viewer is the person behind one request.
type viewer struct {
	h      *Handler
	caller restserver.Principal
	// teammate is true for a submitter signed in to the dashboard, who also reads other people's tickets.
	// A submitter with an API token opens only their own.
	teammate bool
}

func (h *Handler) viewer(r *http.Request, caller restserver.Principal) viewer {
	v := h.viewerOf(caller)
	v.teammate = caller.Role == "submitter" && isDashboardSubmitter(r)
	return v
}

// viewerOf is a person who is not the one asking, such as a possible assignee.
func (h *Handler) viewerOf(person restserver.Principal) viewer {
	return viewer{h: h, caller: person}
}

func (v viewer) operator() bool { return v.caller.Role == "operator" }

// CanOpen is the rule for who may see a project or notebook. Every signed-in person sees every one. It says
// nothing about whether the project can take work now; that is repositoryAllowed.
func (v viewer) CanOpen(string) bool {
	return v.caller.Role == "submitter" || v.caller.Role == "operator"
}

// ReadsProject reports whether the person may read what teammates did in a project. A submitter
// may only while the project is available; an operator also reads what a removed project left behind.
func (v viewer) ReadsProject(alias string) bool {
	return v.CanOpen(alias) && (v.operator() || v.h.repositoryAllowed(alias))
}

// Projects lists the projects whose tickets a teammate reads. It leaves out projects of the projects folder.
func (v viewer) Projects() []string {
	h := v.h
	aliases := make([]string, 0, len(h.config.RepositoryAliases))
	for alias := range h.config.RepositoryAliases {
		aliases = append(aliases, alias)
	}
	if h.config.GitHubProjectsRemote && h.github != nil {
		unlock := h.github.lockForClaim()
		aliases = append(aliases, h.github.projectAliasesLocked()...)
		unlock()
	}
	if h.gitLinkOffered() {
		aliases = append(aliases, h.gitLinks.aliases()...)
	}
	return slices.DeleteFunc(aliases, func(alias string) bool { return !v.CanOpen(alias) })
}

// errThreadsUnavailable answers a server whose store has no tickets.
var errThreadsUnavailable = errors.New("thread operations are unavailable")

func (v viewer) threads() (restjobs.ThreadStore, error) {
	store, ok := v.h.manager.(restjobs.ThreadStore)
	if !ok {
		return nil, errThreadsUnavailable
	}
	return store, nil
}

// Thread reads a ticket the person may open. A submitter opens what they created or are assigned; teammate
// is true when they only read it from a project they see, with no controls. Missing and hidden tickets are both ErrNotFound.
func (v viewer) Thread(id string) (thread restjobs.ThreadSnapshot, teammate bool, err error) {
	thread, err = v.OwnThread(id)
	if !errors.Is(err, restjobs.ErrNotFound) || !v.teammate {
		return thread, false, err
	}
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadSnapshot{}, false, err
	}
	thread, err = store.GetThreadForRepositories(id, v.Projects())
	// The store already filtered by project; this repeats the rule so it stays the gate.
	if err == nil && !v.ReadsProject(restjobs.ThreadRepository(thread)) {
		return restjobs.ThreadSnapshot{}, false, restjobs.ErrNotFound
	}
	return thread, err == nil, err
}

// OwnThread reads a ticket the person may change: one they created or are assigned, and any for an operator.
func (v viewer) OwnThread(id string) (restjobs.ThreadSnapshot, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadSnapshot{}, err
	}
	var thread restjobs.ThreadSnapshot
	if v.operator() {
		thread, err = store.GetThread(id)
	} else {
		thread, err = store.GetThreadForPrincipal(id, v.caller.ID)
	}
	if err == nil && !v.CanOpen(restjobs.ThreadRepository(thread)) {
		return restjobs.ThreadSnapshot{}, restjobs.ErrNotFound
	}
	return thread, err
}

// Discussion reads a ticket for its timeline and comments. It is wider than Thread: a submitter with
// an API token may also discuss the tickets of a project they read.
func (v viewer) Discussion(id string) (restjobs.ThreadSnapshot, error) {
	thread, err := v.OwnThread(id)
	if !errors.Is(err, restjobs.ErrNotFound) || v.operator() {
		return thread, err
	}
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadSnapshot{}, err
	}
	thread, err = store.GetThread(id)
	if err == nil && !v.ReadsProject(restjobs.ThreadRepository(thread)) {
		return restjobs.ThreadSnapshot{}, restjobs.ErrNotFound
	}
	return thread, err
}

// Entries reads the comments and agent replies of a ticket that Discussion returned.
func (v viewer) Entries(ctx context.Context, thread restjobs.ThreadSnapshot) ([]restjobs.ThreadEntry, []restjobs.ThreadReply, error) {
	store, ok := v.h.manager.(restjobs.EntryStore)
	if !ok {
		return nil, nil, errThreadsUnavailable
	}
	comments, err := store.ThreadComments(ctx, thread.Thread.ID)
	if err != nil {
		return nil, nil, err
	}
	replies, err := store.ThreadReplies(ctx, thread.Thread.ID)
	return comments, replies, err
}

// OwnThreads lists what OwnThread reads.
func (v viewer) OwnThreads(ctx context.Context, before, snapshot uint64, limit int) (restjobs.ThreadPage, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	var page restjobs.ThreadPage
	if v.operator() {
		page, err = store.ListThreads(ctx, before, snapshot, limit)
	} else {
		page, err = store.ListThreadsForPrincipal(ctx, v.caller.ID, before, snapshot, limit)
	}
	page.Threads = slices.DeleteFunc(page.Threads, func(thread restjobs.ThreadSummary) bool { return !v.CanOpen(thread.Repository) })
	return page, err
}

// ProjectThreads lists the tickets of every project a teammate reads.
func (v viewer) ProjectThreads(ctx context.Context, before, snapshot uint64, limit int) (restjobs.ThreadPage, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	return store.ListThreadsForRepositories(ctx, v.Projects(), before, snapshot, limit)
}

// SeesThreads returns the rule Thread applies, for tickets that are already read. It reads the
// projects when called, so a project taken away stops at the next event.
func (v viewer) SeesThreads() func(restjobs.ThreadReaders) bool {
	projects := []string{}
	if v.teammate {
		projects = v.Projects()
	}
	return func(thread restjobs.ThreadReaders) bool {
		if !v.CanOpen(thread.Repository) {
			return false
		}
		return v.operator() || restjobs.HoldsThread(v.caller.ID, thread.Submitter, thread.Owner) ||
			thread.Repository != "" && slices.Contains(projects, thread.Repository)
	}
}

// threadWriter is the ticket store without its reads. Each change names the person, and the store itself refuses
// one who does not hold the ticket.
type threadWriter interface {
	AdmitThreadAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, bool, error)
	AdmitThreadJobAs(threadID, idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, restjobs.Snapshot, bool, error)
	AssignThreadAgentAs(id, idempotencyKey, actorID string, operator bool, agent string) (restjobs.AgentAssignment, error)
	AssignThreadDueDateAs(id, actorID string, operator bool, dueDate string) (restjobs.ThreadSnapshot, error)
	AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string) (restjobs.ThreadSnapshot, error)
	CompleteLatestThreadAs(id, principalID string, operator bool, jobID string) (restjobs.ThreadSnapshot, error)
	CompleteThreadAs(id, principalID string, operator bool) (restjobs.ThreadSnapshot, error)
	CreateTicketAs(idempotencyKey, principalID string, ticket restjobs.Ticket) (restjobs.ThreadSnapshot, bool, error)
	MoveThreadAs(id, actorID string, operator bool, above, below string) (restjobs.ThreadSnapshot, error)
	SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (restjobs.ThreadSnapshot, error)
	SetThreadPriorityAs(id, actorID string, operator bool, priority string) (restjobs.ThreadSnapshot, error)
}

// threadWriter returns the ticket changes, or writes 503 when the store has no tickets.
func (h *Handler) threadWriter(w http.ResponseWriter) (threadWriter, bool) {
	store, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		h.writeManagerError(w, errThreadsUnavailable)
	}
	return store, ok
}

// discussionWriter changes a ticket and adds to its discussion: a comment, or the record of an approval. LiveSteerReady
// says only whether a run takes messages now.
type discussionWriter interface {
	threadWriter
	AddComment(context.Context, restjobs.Comment) (restjobs.ThreadEntry, error)
	LiveSteerReady(ctx context.Context, jobID string) (bool, error)
}

// discussionWriter returns ticket changes with comments, or writes 503 when the store lacks either.
func (h *Handler) discussionWriter(w http.ResponseWriter) (discussionWriter, bool) {
	store, ok := h.manager.(interface {
		restjobs.ThreadStore
		restjobs.EntryStore
	})
	if !ok {
		h.writeManagerError(w, errThreadsUnavailable)
	}
	return store, ok
}

// Job reads a run the person may open: any for an operator, and for a submitter one they own or one that answers
// their comment while they still read its project.
func (v viewer) Job(id string) (restjobs.Snapshot, error) {
	var job restjobs.Snapshot
	var err error
	if v.operator() {
		job, err = v.h.manager.Get(id)
	} else {
		job, err = v.h.manager.GetForPrincipal(id, v.caller.ID)
		if errors.Is(err, restjobs.ErrNotFound) {
			job, err = v.replyJob(id)
		}
	}
	return v.openedJob(job, err)
}

func (v viewer) openedJob(job restjobs.Snapshot, err error) (restjobs.Snapshot, error) {
	if err == nil && !v.CanOpen(job.Request.Repository) {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	return job, err
}

// Only the API knows which projects a submitter can read. A requester who
// still has discussion access through the project keeps their own reply Job.
func (v viewer) replyJob(id string) (restjobs.Snapshot, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	job, err := store.Get(id)
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	if job.Submitter != v.caller.ID || job.Request.Reply == nil || !v.ReadsProject(job.Request.Repository) {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	if _, err := store.GetThreadForRepositories(job.Request.Reply.ThreadID, []string{job.Request.Repository}); err != nil {
		return restjobs.Snapshot{}, err
	}
	return job, nil
}

// JobDetail is Job with the Worker and progress its history knows.
func (v viewer) JobDetail(id string) (restjobs.Snapshot, error) {
	job, err := v.Job(id)
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	if history, err := v.h.manager.History(id); err == nil {
		if job.Worker == nil {
			job.Worker = history.Worker
		}
		if job.Progress == nil {
			job.Progress = history.Progress
		}
	}
	return job, nil
}

// JobHistory reads the events of a run that Job reads.
func (v viewer) JobHistory(id string) (restjobs.History, error) {
	if _, err := v.Job(id); err != nil {
		return restjobs.History{}, err
	}
	return v.h.manager.History(id)
}

// JobStream reads the state and events of a run that Job reads. It asks again at every call, so an open
// stream stops when the person may no longer read the run.
func (v viewer) JobStream(ctx context.Context, id string) (restjobs.Snapshot, restjobs.History, error) {
	job, history, err := v.h.manager.EventStreamState(ctx, id)
	if err == nil && !v.operator() {
		_, err = v.Job(id)
	}
	if job, err = v.openedJob(job, err); err != nil {
		return restjobs.Snapshot{}, restjobs.History{}, err
	}
	return job, history, nil
}

// OwnJobs lists the runs a submitter owns. A summary names no project, so this list does not ask CanOpen.
func (v viewer) OwnJobs(ctx context.Context, after, snapshot uint64, limit int) (restjobs.JobPage, error) {
	return v.h.manager.ListForPrincipal(ctx, v.caller.ID, after, snapshot, limit)
}

// DownloadJob reads a run whose files the person may take away. An operator can still download a run they
// started by assigning an agent, even when they do not hold the ticket. Other operators get no such access.
func (v viewer) DownloadJob(id string) (restjobs.Snapshot, error) {
	if !v.operator() {
		return v.Job(id)
	}
	job, err := v.h.manager.GetForPrincipal(id, v.caller.ID)
	if errors.Is(err, restjobs.ErrNotFound) {
		store, storeErr := v.threads()
		if storeErr != nil || !store.IsInitialThreadJob(id) {
			return restjobs.Snapshot{}, err
		}
		if job, err = store.Get(id); err != nil || job.Submitter != v.caller.ID {
			return restjobs.Snapshot{}, restjobs.ErrNotFound
		}
	}
	return v.openedJob(job, err)
}

// jobWriter admits and stops runs without reading them. Who may stop one is decided by Job first.
type jobWriter interface {
	AdmitAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.Snapshot, bool, error)
	Cancel(id string) (restjobs.Snapshot, error)
}

func (h *Handler) jobWriter() jobWriter { return h.manager }
