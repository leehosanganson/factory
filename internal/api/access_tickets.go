package restapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Access gate for tickets, discussions, tasks, notices and saved requests.

// Only record head changes for checks on a ticket already opened by the caller.
func (h *Handler) markCheckedHead(ctx context.Context, step restjobs.TicketStep, head string) {
	if store, ok := h.manager.(*restjobs.PostgresStore); ok {
		store.MarkCheckedHead(ctx, step, head)
	}
}

func (v viewer) readsTicket(ticket restjobs.ThreadSnapshot) bool {
	return v.opensThread(ticket) && (v.operator() || restjobs.HoldsThread(v.caller.ID, ticket.Thread.Submitter, ticket.Thread.Owner) ||
		v.teammate && v.ReadsProject(restjobs.ThreadRepository(ticket)))
}

// folderThreads lists the newest tickets of the folders that Thread would open. more is true when it stopped early.
func (v viewer) folderThreads(ctx context.Context, folders []string) (threads []restjobs.ThreadSummary, more bool, err error) {
	store, err := v.threads()
	if errors.Is(err, errThreadsUnavailable) {
		return nil, false, nil
	}
	open, err := v.openProjects()
	if err != nil {
		return nil, false, err
	}
	folders = v.openNames(slices.Clone(folders))
	// A teammate reads the tickets of a project only while it is there, and an API token of a member only those they hold.
	var readable []string
	switch {
	case v.operator():
		readable = folders
	case v.teammate:
		projects := v.Projects()
		readable = slices.DeleteFunc(slices.Clone(folders), func(folder string) bool { return !slices.Contains(projects, folder) })
	}
	list := func(before, snapshot uint64) (restjobs.ThreadPage, error) {
		return v.agentPage(store.ListThreadsForRepositories(ctx, readable, open, before, snapshot, restjobs.MaxThreadListLimit))
	}
	if len(readable) == 0 {
		list = func(before, snapshot uint64) (restjobs.ThreadPage, error) {
			return v.HeldThreads(ctx, before, snapshot, restjobs.MaxThreadListLimit)
		}
	}
	var before, snapshot uint64
	for range maxListedTickets / restjobs.MaxThreadListLimit {
		page, err := list(before, snapshot)
		if err != nil {
			return nil, false, err
		}
		for _, thread := range page.Threads {
			if slices.Contains(folders, thread.Repository) {
				threads = append(threads, thread)
			}
		}
		if !page.HasMore {
			return threads, false, nil
		}
		before, snapshot = page.NextSequence, page.SnapshotSequence
	}
	return threads, true, nil
}

// opensThread reports whether the person may open the project of a ticket and of all its runs. A follow-up can name
// another project, and a ticket shows all its runs.
func (v viewer) opensThread(thread restjobs.ThreadSnapshot) bool {
	return v.CanOpen(restjobs.ThreadRepository(thread)) &&
		!slices.ContainsFunc(thread.Jobs, func(job restjobs.Snapshot) bool { return !v.CanOpen(job.Request.Repository) })
}

// openedThread hides a ticket that opensThread refuses, as if it did not exist, and the notes in notebooks the person
// may not open.
func (v viewer) openedThread(thread restjobs.ThreadSnapshot, err error) (restjobs.ThreadSnapshot, error) {
	if err == nil && !v.opensThread(thread) {
		return restjobs.ThreadSnapshot{}, restjobs.ErrNotFound
	}
	for i, job := range thread.Jobs {
		thread.Jobs[i] = v.withOpenNotes(job)
	}
	return v.agentTicket(thread, err)
}

// An imported ticket's live text is for human review. Connected agents can read
// earlier job requests, but never the mutable report or its derived criteria.
func (v viewer) agentTicket(thread restjobs.ThreadSnapshot, err error) (restjobs.ThreadSnapshot, error) {
	if v.connectedAgent && thread.Thread.GitHub != nil {
		thread.Thread.Task = ""
		thread.Thread.GitHub = &restjobs.GitHubIssue{Number: thread.Thread.GitHub.Number, Title: "GitHub issue"}
	}
	return thread, err
}

func (v viewer) agentPage(page restjobs.ThreadPage, err error) (restjobs.ThreadPage, error) {
	if v.connectedAgent {
		for i := range page.Threads {
			row := &page.Threads[i]
			if row.GitHub != nil {
				row.Title, row.Task, row.GitHub = "GitHub issue", "", nil
			}
		}
	}
	return page, err
}

// errThreadsUnavailable answers a server whose store has no tickets.
var errThreadsUnavailable = errors.New("thread operations are unavailable")

// An issue can be dispatched to a different project from the one connected
// to its source. Check all source mappings without looking up an issue number.
func (v viewer) canOpenIssueSource(source string) bool {
	if v.operator() {
		return true
	}
	access, err := v.access()
	if err != nil || access.AllOpen {
		return err == nil
	}
	var aliases []string
	if g := v.h.github; g != nil {
		g.mu.RLock()
		for _, project := range g.projects {
			if strings.EqualFold(project.Repository, source) {
				aliases = append(aliases, project.Alias)
			}
		}
		for alias, repo := range g.reserved {
			if strings.EqualFold(repo, source) {
				aliases = append(aliases, alias)
			}
		}
		g.mu.RUnlock()
	}
	for repo, alias := range v.h.config.GitHubWebhook.Sources {
		if strings.EqualFold(repo, source) {
			aliases = append(aliases, alias)
		}
	}
	closed := func(alias string) bool { return !v.CanOpen(alias) }
	if len(aliases) == 0 || slices.ContainsFunc(aliases, closed) {
		return false
	}
	if store, ok := v.h.manager.(interface {
		GitHubSourceProjects(context.Context, string) ([]string, error)
	}); ok {
		prior, err := store.GitHubSourceProjects(v.notebookContext(), source)
		return err == nil && !slices.ContainsFunc(prior, closed)
	}
	return true
}

// Publish the complete file-backed connection list before a new alias becomes usable.
func (h *Handler) syncGitHubConnections(ctx context.Context, projects []GitHubProject) error {
	store, ok := h.manager.(interface {
		SyncGitHubConnections(context.Context, map[string]string) error
	})
	if !ok {
		return nil
	}
	aliases := make(map[string]string, len(projects))
	for _, project := range projects {
		aliases[project.Alias] = project.Repository
	}
	return store.SyncGitHubConnections(ctx, aliases)
}

// The caller supplies an already visible ticket, or a ticket selected by the background check.
func (h *Handler) issueStore() restjobs.GitHubTicketStore {
	store, _ := h.manager.(restjobs.GitHubTicketStore)
	return store
}

func (v viewer) threads() (restjobs.ThreadStore, error) {
	store, ok := v.h.manager.(restjobs.ThreadStore)
	if !ok {
		return nil, errThreadsUnavailable
	}
	return store, nil
}

func (v viewer) threadCriteria(ctx context.Context, thread restjobs.ThreadSnapshot) ([]restjobs.Criterion, error) {
	store, err := v.threads()
	if err != nil {
		return nil, err
	}
	return store.ThreadCriteria(ctx, thread.Thread.ID)
}

// ticketTasks reads the tasks of a ticket the person has open.
func (v viewer) ticketTasks(ctx context.Context, thread restjobs.ThreadSnapshot) ([]restjobs.TicketTask, error) {
	store, err := v.threads()
	if err != nil {
		return nil, err
	}
	return store.TicketTasks(ctx, thread.Thread.ID)
}

// taskList reads a ticket with its tasks. With their own key, a submitter reads only tickets they hold; the person of a
// task reads its list too while they may open the ticket in the web app, and nothing else of the ticket.
func (v viewer) taskList(ctx context.Context, id string) (restjobs.ThreadSnapshot, []restjobs.TicketTask, error) {
	reader := v
	reader.teammate = v.teammate || v.caller.Role == "submitter" && !v.connectedAgent
	thread, teammate, err := reader.Thread(id)
	if err != nil {
		return restjobs.ThreadSnapshot{}, nil, err
	}
	tasks, err := v.ticketTasks(ctx, thread)
	if err == nil && teammate && !v.teammate && !slices.ContainsFunc(tasks, func(t restjobs.TicketTask) bool { return t.Person == v.caller.ID }) {
		err = restjobs.ErrNotFound
	}
	if err != nil {
		return restjobs.ThreadSnapshot{}, nil, err
	}
	return thread, tasks, nil
}

// threadAssets reads the links of a ticket the person has open. Which of the assets they may open is not decided here.
func (v viewer) threadAssets(ctx context.Context, thread restjobs.ThreadSnapshot) ([]restjobs.ThreadAsset, error) {
	store, err := v.threads()
	if err != nil {
		return nil, err
	}
	return store.ThreadAssets(ctx, thread.Thread.ID)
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
	thread, err = v.openedThread(store.GetThreadForRepositories(id, v.Projects()))
	// The store already filtered by project; this repeats the rule so it stays the gate.
	if err == nil && !v.ReadsProject(restjobs.ThreadRepository(thread)) {
		return restjobs.ThreadSnapshot{}, false, restjobs.ErrNotFound
	}
	return thread, err == nil, err
}

// OwnThread reads a ticket the person may change: one they created or are assigned, and any for an operator.
// Every other read of a ticket starts here, so an answer about a missing ticket also needs the project access.
func (v viewer) OwnThread(id string) (restjobs.ThreadSnapshot, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadSnapshot{}, err
	}
	if _, err := v.openProjects(); err != nil {
		return restjobs.ThreadSnapshot{}, err
	}
	if v.operator() {
		return v.agentTicket(store.GetThread(id))
	}
	return v.openedThread(store.GetThreadForPrincipal(id, v.caller.ID))
}

// linkOwnThread puts an asset that a tool of the person made on a ticket the person may change.
func (v viewer) linkOwnThread(ctx context.Context, id string, asset restjobs.ThreadAsset) error {
	if _, err := v.OwnThread(id); err != nil {
		return err
	}
	store, err := v.threads()
	if err != nil {
		return err
	}
	return store.LinkThreadAsset(ctx, id, asset)
}

// TicketOf reads the ticket of a run as OwnThread does, with the changes the person may make to it.
func (v viewer) TicketOf(ctx context.Context, jobID string) (restjobs.ThreadSnapshot, threadWriter, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadSnapshot{}, nil, err
	}
	id, err := store.JobThreadID(ctx, jobID)
	if err == nil && id == "" {
		err = restjobs.ErrNotFound
	}
	if err != nil {
		return restjobs.ThreadSnapshot{}, nil, err
	}
	thread, err := v.OwnThread(id)
	return thread, threadChanges{person: v, store: store}, err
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
	thread, err = v.openedThread(store.GetThread(id))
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
	if blockers, ok := v.h.manager.(restjobs.BlockerStore); ok {
		events, err := blockers.BlockerEvents(ctx, thread.Thread.ID)
		if err != nil {
			return nil, nil, err
		}
		entries, err := v.blockerEntries(events)
		if err != nil {
			return nil, nil, err
		}
		comments = append(comments, entries...)
	}
	replies, err := store.ThreadReplies(ctx, thread.Thread.ID)
	return comments, replies, err
}

func (h *Handler) blockerStore() (restjobs.BlockerStore, error) {
	store, ok := h.manager.(restjobs.BlockerStore)
	if !ok {
		return nil, errThreadsUnavailable
	}
	return store, nil
}

// OwnThreads lists what OwnThread reads.
func (v viewer) OwnThreads(ctx context.Context, before, snapshot uint64, limit int) (restjobs.ThreadPage, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	if !v.operator() {
		return v.HeldThreads(ctx, before, snapshot, limit)
	}
	return v.agentPage(store.ListThreads(ctx, before, snapshot, limit))
}

// HeldThreads lists the tickets the person created or is assigned, also for an operator.
func (v viewer) HeldThreads(ctx context.Context, before, snapshot uint64, limit int) (restjobs.ThreadPage, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	return v.agentPage(store.ListThreadsForPrincipal(ctx, v.caller.ID, open, before, snapshot, limit))
}

// ProjectThreads lists the tickets of every project a teammate reads.
func (v viewer) ProjectThreads(ctx context.Context, before, snapshot uint64, limit int) (restjobs.ThreadPage, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.ThreadPage{}, err
	}
	return v.agentPage(store.ListThreadsForRepositories(ctx, v.Projects(), open, before, snapshot, limit))
}

// errNotificationsUnavailable answers a server whose store has no inbox.
var errNotificationsUnavailable = errors.New("notifications are unavailable")

// Notices lists the person's inbox without what is about a ticket they may not open now.
func (v viewer) Notices(ctx context.Context, before int64, limit int) (restjobs.NotificationPage, error) {
	store, ok := v.h.manager.(restjobs.NotificationStore)
	if !ok {
		return restjobs.NotificationPage{}, errNotificationsUnavailable
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.NotificationPage{}, err
	}
	return store.ListNotificationsForPrincipal(ctx, v.caller.ID, open, before, limit)
}

// SeesThreads returns the rule Thread applies, for tickets that are already read. It reads the
// projects when called, so a project taken away stops at the next event.
func (v viewer) SeesThreads() func(restjobs.ThreadReaders) bool {
	return v.seesThreadsIn(v.ticketProjects())
}

// ticketProjects are the projects whose tickets a teammate reads although they do not hold them.
func (v viewer) ticketProjects() []string {
	if v.teammate {
		return v.Projects()
	}
	return []string{}
}

func (v viewer) seesThreadsIn(projects []string) func(restjobs.ThreadReaders) bool {
	return func(thread restjobs.ThreadReaders) bool {
		if !v.CanOpen(thread.Repository) || slices.ContainsFunc(thread.JobRepositories, func(alias string) bool { return !v.CanOpen(alias) }) {
			return false
		}
		return v.operator() || restjobs.HoldsThread(v.caller.ID, thread.Submitter, thread.Owner) ||
			thread.Repository != "" && slices.Contains(projects, thread.Repository)
	}
}

// threadWriter is the ticket store without its reads. Each change names the person, and the store itself refuses
// one who does not hold the ticket. threadChanges first refuses one who may not open it.
type threadWriter interface {
	ChangeTicketStep(context.Context, string, string, bool, string, string, string, string, *restjobs.ShownAssignment) (restjobs.AgentAssignment, error)
	StartTicketSteps(id, key, actor string, operator bool, builder, checker, feedback string, shown *restjobs.ShownAssignment) (restjobs.AgentAssignment, error)
	ChangeCriterionAs(id, actor string, operator bool, change restjobs.CriterionChange) (restjobs.Criterion, error)
	ChangeTicketTaskAs(id, actor string, operator bool, change restjobs.TaskChange) (restjobs.TaskList, error)
	AddThreadAssetAs(id, actorID string, operator bool, asset restjobs.ThreadAsset) (restjobs.ThreadAsset, error)
	AdmitSessionThreadAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, bool, error)
	AdmitThreadAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, bool, error)
	AdmitThreadJobAs(threadID, idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, restjobs.Snapshot, bool, error)
	AssignTicketAs(id, key, actor string, operator bool, agent string, start bool, change restjobs.AssignmentChange) (restjobs.AgentAssignment, error)
	AssignThreadDatesAs(id, actorID string, operator bool, dueDate string, startDate *string) (restjobs.ThreadSnapshot, error)
	SetThreadWorkingAs(id, actorID string, operator, working bool, shown *restjobs.ShownAssignment) (restjobs.ThreadSnapshot, error)
	AssignThreadOwnerWithBacklogAs(id, actorID string, operator bool, newOwner string, backlog *bool, shown *restjobs.ShownAssignment) (restjobs.ThreadSnapshot, error)
	RestoreThreadOwnerAs(id, actorID string, operator bool, earlier restjobs.OwnerChoice, revision int64, shown *restjobs.ShownAssignment) (restjobs.ThreadSnapshot, error)
	CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (restjobs.ThreadSnapshot, error)
	CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval restjobs.ApprovedReview) (restjobs.ThreadSnapshot, error)
	CompleteThreadAs(id, principalID string, operator bool) (restjobs.ThreadSnapshot, error)
	CreateTicketAs(idempotencyKey, principalID string, ticket restjobs.Ticket) (restjobs.ThreadSnapshot, bool, error)
	FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (restjobs.ThreadSnapshot, error)
	MoveThreadAs(id, actorID string, operator bool, above, below string, backlog *bool) (restjobs.ThreadSnapshot, error)
	RemoveThreadAssetAs(id, actorID string, operator bool, number int64) error
	ReopenKeptThreadAs(id, principalID string, operator bool, keptID string) (restjobs.ThreadSnapshot, error)
	SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (restjobs.ThreadSnapshot, error)
	SetThreadPriorityAs(id, actorID string, operator bool, priority string) (restjobs.ThreadSnapshot, error)
}

// threadWriter returns the ticket changes for the person, or writes 503 when the store has no tickets.
func (h *Handler) threadWriter(w http.ResponseWriter, person viewer) (threadWriter, bool) {
	store, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		h.writeManagerError(w, errThreadsUnavailable)
	}
	return threadChanges{person: person, store: store}, ok
}

// discussionWriter changes a ticket and adds to its discussion: a comment, or the record of an approval. LiveSteerReady
// says only whether a run takes messages now.
type discussionWriter interface {
	threadWriter
	SaveApprovedReview(ctx context.Context, id string, approval restjobs.ApprovedReview) error
	AddComment(context.Context, restjobs.Comment) (restjobs.ThreadEntry, error)
	LiveSteerReady(ctx context.Context, jobID string) (bool, error)
}

// discussionWriter returns ticket changes with comments for the person, or writes 503 when the store lacks either.
func (h *Handler) discussionWriter(w http.ResponseWriter, person viewer) (discussionWriter, bool) {
	store, ok := h.manager.(restjobs.ThreadStore)
	entries, hasEntries := h.manager.(restjobs.EntryStore)
	if !ok || !hasEntries {
		h.writeManagerError(w, errThreadsUnavailable)
		return nil, false
	}
	return threadChanges{person: person, store: store, entries: entries}, true
}

// threadChanges asks whether the person may open a ticket before each change to it. It embeds no store, so a new
// change must be written here. A merge or a project change that already happened is recorded with the access read
// before it.
type threadChanges struct {
	person  viewer
	store   restjobs.ThreadStore
	entries restjobs.EntryStore // nil for a threadWriter
}

func (t threadChanges) check(id string) error {
	open, err := t.person.openProjects()
	if err != nil || open.All {
		return err
	}
	_, err = t.person.openedThread(t.store.GetThread(id))
	return err
}

// created hides the ticket of an earlier request with the same key when it has since closed to the person.
func (t threadChanges) created(thread restjobs.ThreadSnapshot, replayed bool, err error) (restjobs.ThreadSnapshot, bool, error) {
	thread, err = t.person.openedThread(thread, err)
	return thread, replayed, err
}

func (t threadChanges) AdmitThreadAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, bool, error) {
	return t.created(t.store.AdmitThreadAs(idempotencyKey, principalID, request))
}

func (t threadChanges) AdmitSessionThreadAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, bool, error) {
	store, ok := t.store.(interface {
		AdmitSessionThreadAs(string, string, restjobs.Request) (restjobs.ThreadSnapshot, bool, error)
	})
	if !ok {
		return restjobs.ThreadSnapshot{}, false, errThreadsUnavailable
	}
	return t.created(store.AdmitSessionThreadAs(idempotencyKey, principalID, request))
}

func (t threadChanges) CreateTicketAs(idempotencyKey, principalID string, ticket restjobs.Ticket) (restjobs.ThreadSnapshot, bool, error) {
	return t.created(t.store.CreateTicketAs(idempotencyKey, principalID, ticket))
}

func (t threadChanges) AdmitThreadJobAs(threadID, idempotencyKey, principalID string, request restjobs.Request) (restjobs.ThreadSnapshot, restjobs.Snapshot, bool, error) {
	if err := t.check(threadID); err != nil {
		return restjobs.ThreadSnapshot{}, restjobs.Snapshot{}, false, err
	}
	return t.store.AdmitThreadJobAs(threadID, idempotencyKey, principalID, request)
}

func (t threadChanges) ChangeTicketStep(ctx context.Context, id, actor string, operator bool, job, kind, previous, next string, shown *restjobs.ShownAssignment) (restjobs.AgentAssignment, error) {
	if err := t.check(id); err != nil {
		return restjobs.AgentAssignment{}, err
	}
	store, ok := t.store.(interface {
		ChangeTicketStep(context.Context, string, string, bool, string, string, string, string, ...*restjobs.ShownAssignment) (restjobs.AgentAssignment, error)
	})
	if !ok {
		return restjobs.AgentAssignment{}, errThreadsUnavailable
	}
	return store.ChangeTicketStep(ctx, id, actor, operator, job, kind, previous, next, shown)
}

func (t threadChanges) StartTicketSteps(id, key, actor string, operator bool, builder, checker, feedback string, shown *restjobs.ShownAssignment) (restjobs.AgentAssignment, error) {
	if err := t.check(id); err != nil {
		return restjobs.AgentAssignment{}, err
	}
	store, ok := t.store.(interface {
		StartTicketStepsWithFeedback(string, string, string, bool, string, string, string, *restjobs.ShownAssignment) (restjobs.AgentAssignment, error)
	})
	if !ok {
		return restjobs.AgentAssignment{}, errThreadsUnavailable
	}
	return store.StartTicketStepsWithFeedback(id, key, actor, operator, builder, checker, feedback, shown)
}

func (t threadChanges) AssignTicketAs(id, key, actor string, operator bool, agent string, start bool, change restjobs.AssignmentChange) (restjobs.AgentAssignment, error) {
	if err := t.check(id); err != nil {
		return restjobs.AgentAssignment{}, err
	}
	result, err := t.store.AssignTicketAs(id, key, actor, operator, agent, start, change)
	result.Thread, err = t.person.agentTicket(result.Thread, err)
	return result, err
}

// change makes one change to a ticket the person may open.
func (t threadChanges) change(id string, change func() (restjobs.ThreadSnapshot, error)) (restjobs.ThreadSnapshot, error) {
	if err := t.check(id); err != nil {
		return restjobs.ThreadSnapshot{}, err
	}
	return t.person.agentTicket(change())
}

// complete is a change that finishes a ticket. Work that waited for it can start now.
func (t threadChanges) complete(id string, change func() (restjobs.ThreadSnapshot, error)) (restjobs.ThreadSnapshot, error) {
	thread, err := t.change(id, change)
	if err == nil {
		t.person.h.wakeStarts()
	}
	return thread, err
}

func (t threadChanges) ChangeCriterionAs(id, actor string, operator bool, change restjobs.CriterionChange) (restjobs.Criterion, error) {
	if err := t.check(id); err != nil {
		return restjobs.Criterion{}, err
	}
	return t.store.ChangeCriterionAs(id, actor, operator, change)
}

func (t threadChanges) ChangeTicketTaskAs(id, actor string, operator bool, change restjobs.TaskChange) (restjobs.TaskList, error) {
	if err := t.check(id); err != nil {
		return restjobs.TaskList{}, err
	}
	return t.store.ChangeTicketTaskAs(id, actor, operator, change)
}

func (t threadChanges) AddThreadAssetAs(id, actorID string, operator bool, asset restjobs.ThreadAsset) (restjobs.ThreadAsset, error) {
	if err := t.check(id); err != nil {
		return restjobs.ThreadAsset{}, err
	}
	return t.store.AddThreadAssetAs(id, actorID, operator, asset)
}

func (t threadChanges) RemoveThreadAssetAs(id, actorID string, operator bool, number int64) error {
	if err := t.check(id); err != nil {
		return err
	}
	return t.store.RemoveThreadAssetAs(id, actorID, operator, number)
}

func (t threadChanges) AssignThreadDatesAs(id, actorID string, operator bool, dueDate string, startDate *string) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.AssignThreadDatesAs(id, actorID, operator, dueDate, startDate)
	})
}

func (t threadChanges) SetThreadWorkingAs(id, actorID string, operator, working bool, shown *restjobs.ShownAssignment) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.SetThreadWorkingAs(id, actorID, operator, working, shown)
	})
}

func (t threadChanges) AssignThreadOwnerWithBacklogAs(id, actorID string, operator bool, newOwner string, backlog *bool, shown *restjobs.ShownAssignment) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.AssignThreadOwnerWithBacklogAs(id, actorID, operator, newOwner, backlog, shown)
	})
}

func (t threadChanges) RestoreThreadOwnerAs(id, actorID string, operator bool, earlier restjobs.OwnerChoice, revision int64, shown *restjobs.ShownAssignment) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.RestoreThreadOwnerAs(id, actorID, operator, earlier, revision, shown)
	})
}

func (t threadChanges) CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (restjobs.ThreadSnapshot, error) {
	return t.complete(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.CompleteLatestThreadAs(id, principalID, operator, jobID, issueVersion...)
	})
}

func (t threadChanges) SaveApprovedReview(ctx context.Context, id string, approval restjobs.ApprovedReview) error {
	if err := t.check(id); err != nil {
		return err
	}
	store, ok := t.store.(restjobs.ReviewStore)
	if !ok {
		return errThreadsUnavailable
	}
	return store.SaveReview(ctx, approval.JobID, approval.Number, approval.Record)
}

func (t threadChanges) CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval restjobs.ApprovedReview) (restjobs.ThreadSnapshot, error) {
	return t.complete(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.CompleteApprovedThreadAs(id, principalID, operator, jobID, approval)
	})
}

func (t threadChanges) FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (restjobs.ThreadSnapshot, error) {
	return t.complete(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.FinishKeptThreadAs(id, principalID, operator, latestID, keptID)
	})
}

func (t threadChanges) ReopenKeptThreadAs(id, principalID string, operator bool, keptID string) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.ReopenKeptThreadAs(id, principalID, operator, keptID)
	})
}

func (t threadChanges) CompleteThreadAs(id, principalID string, operator bool) (restjobs.ThreadSnapshot, error) {
	return t.complete(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.CompleteThreadAs(id, principalID, operator)
	})
}

func (t threadChanges) MoveThreadAs(id, actorID string, operator bool, above, below string, backlog *bool) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.MoveThreadAs(id, actorID, operator, above, below, backlog)
	})
}

func (t threadChanges) SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.SetThreadLabelsAs(id, actorID, operator, labels)
	})
}

func (t threadChanges) SetThreadPriorityAs(id, actorID string, operator bool, priority string) (restjobs.ThreadSnapshot, error) {
	return t.change(id, func() (restjobs.ThreadSnapshot, error) {
		return t.store.SetThreadPriorityAs(id, actorID, operator, priority)
	})
}

func (t threadChanges) AddComment(ctx context.Context, comment restjobs.Comment) (restjobs.ThreadEntry, error) {
	if err := t.check(comment.ThreadID); err != nil {
		return restjobs.ThreadEntry{}, err
	}
	return t.entries.AddComment(ctx, comment)
}

func (t threadChanges) LiveSteerReady(ctx context.Context, jobID string) (bool, error) {
	return t.entries.LiveSteerReady(ctx, jobID)
}

// DatedThreads lists the tickets Thread reads whose dates touch the range, at most limit. The bool is true when there
// are more.
func (v viewer) DatedThreads(ctx context.Context, dates restjobs.ThreadDates, limit int) ([]restjobs.ThreadSummary, bool, error) {
	store, err := v.threads()
	if err != nil {
		return nil, false, err
	}
	open, err := v.openProjects()
	if err != nil {
		return nil, false, err
	}
	holder, projects := v.caller.ID, v.ticketProjects()
	if v.operator() {
		holder, projects = "", nil
	}
	var found []restjobs.ThreadSummary
	var before, snapshot uint64
	for {
		page, err := v.agentPage(store.ListDatedThreads(ctx, dates, holder, projects, open, before, snapshot, min(limit-len(found), restjobs.MaxThreadListLimit)))
		if err != nil {
			return nil, false, err
		}
		found = append(found, page.Threads...)
		if !page.HasMore || len(found) >= limit {
			return found, page.HasMore, nil
		}
		before, snapshot = page.NextSequence, page.SnapshotSequence
	}
}

// Work lists the tickets Thread reads that one person or agent works on, has next, waits with and finished. Exactly one
// of them is named.
func (v viewer) Work(ctx context.Context, person, agent string, limit, finished int) (restjobs.ThreadWork, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.ThreadWork{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.ThreadWork{}, err
	}
	query := restjobs.ThreadWorkQuery{Person: person, Agent: agent, Open: open, Limit: limit, FinishedLimit: finished}
	if !v.operator() {
		query.Reader, query.Projects = v.caller.ID, v.ticketProjects()
	}
	return store.ListThreadWork(ctx, query)
}

// errTemplatesUnavailable answers a server whose store has no saved requests.
var errTemplatesUnavailable = errors.New("request templates are unavailable")

func (v viewer) templates() (restjobs.RequestTemplateStore, error) {
	store, ok := v.h.manager.(restjobs.RequestTemplateStore)
	if !ok {
		return nil, errTemplatesUnavailable
	}
	return store, nil
}

// Template reads a saved request, also one whose project can no longer take work.
func (v viewer) Template(id string) (restjobs.RequestTemplate, error) {
	store, err := v.templates()
	if err != nil {
		return restjobs.RequestTemplate{}, err
	}
	template, err := store.GetRequestTemplate(id)
	if err == nil && !v.CanOpen(template.Repository) {
		return restjobs.RequestTemplate{}, restjobs.ErrNotFound
	}
	return template, err
}

// Templates lists what Template reads, in one project or, when project is empty, in all.
func (v viewer) Templates(project string) ([]restjobs.RequestTemplate, error) {
	store, err := v.templates()
	if err != nil {
		return nil, err
	}
	templates, err := store.ListRequestTemplates(project)
	return slices.DeleteFunc(templates, func(template restjobs.RequestTemplate) bool { return !v.CanOpen(template.Repository) }), err
}

// templateChanges is the saved request store without its reads. The store refuses a person who may not edit one.
type templateChanges interface {
	CreateRequestTemplate(actor string, input restjobs.RequestTemplateInput) (restjobs.RequestTemplate, error)
	UpdateRequestTemplate(id, actor string, operator bool, input restjobs.RequestTemplateInput) (restjobs.RequestTemplate, error)
	DeleteRequestTemplate(id, actor string, operator bool) error
}

// templateChanges returns the saved request changes, or writes 503 when the server has no saved requests.
func (h *Handler) templateChanges(w http.ResponseWriter) (templateChanges, bool) {
	store, ok := h.manager.(restjobs.RequestTemplateStore)
	if !ok {
		h.writeManagerError(w, errTemplatesUnavailable)
	}
	return store, ok
}
