package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// This file is the one place that decides what a person may open. A handler reads tickets through a viewer
// and changes them through the narrow writers below; access_guard_test.go refuses other ways in.

// viewer is one person, and what they may open as of one read of the project access.
type viewer struct {
	locations context.Context
	h         *Handler
	caller    restserver.Principal
	// teammate is true for a submitter signed in to the dashboard, who also reads other people's tickets.
	// A submitter with an API token opens only their own.
	teammate       bool
	connectedAgent bool
	access         accessReader
	// scope holds a connected agent to one project. access then knows only that project, and nil means no such limit.
	scope *agentScope
}

// Only record head changes for checks on a ticket already opened by the caller.
func (h *Handler) markCheckedHead(ctx context.Context, step restjobs.TicketStep, head string) {
	if store, ok := h.manager.(*restjobs.PostgresStore); ok {
		store.MarkCheckedHead(ctx, step, head)
	}
}

func (h *Handler) filesStore() *restjobs.PostgresStore {
	store, _ := h.manager.(*restjobs.PostgresStore)
	return store
}

// filesOwner is only for a queued run the caller has already opened.
func (h *Handler) filesOwner(job, project string) (string, error) {
	store, ok := h.manager.(interface {
		FilesWorker(id string, notebook bool) (string, error)
	})
	if !ok {
		return "", nil
	}
	return store.FilesWorker(job, h.folders.isNotebook(project))
}

// accessReader returns who may open which project. It asks the store at the first call only.
type accessReader func() (restjobs.ProjectAccessState, error)

func (h *Handler) accessReader() accessReader {
	return sync.OnceValues(func() (restjobs.ProjectAccessState, error) {
		store, ok := h.manager.(restjobs.ProjectAccessStore)
		if !ok {
			return restjobs.ProjectAccessState{}, errThreadsUnavailable
		}
		// The store sets its own timeout. A later part of the request also uses this answer.
		state, err := store.ProjectAccess(context.Background())
		if err != nil {
			if !errors.Is(err, restjobs.ErrManagerClosed) {
				err = errThreadsUnavailable
			}
			return restjobs.ProjectAccessState{}, err
		}
		return state, nil
	})
}

// errAgentProjectGone answers an agent of one project when its person sees that project no more, or it was deleted.
var errAgentProjectGone = errors.New("the project of this agent is not available")

// scopedAccessReader is accessReader for an agent of one project.
func (h *Handler) scopedAccessReader(scope agentScope) accessReader {
	return sync.OnceValues(func() (restjobs.ProjectAccessState, error) {
		store, err := h.viewerOf(scope.person).projectGroupStore()
		if err != nil {
			return restjobs.ProjectAccessState{}, errAgentProjectGone
		}
		access, stored, err := store.StoredProjectGroups(context.Background())
		if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
			return restjobs.ProjectAccessState{}, errAgentProjectGone
		}
		if err != nil {
			if !errors.Is(err, restjobs.ErrManagerClosed) {
				err = errThreadsUnavailable
			}
			return restjobs.ProjectAccessState{}, err
		}
		return h.narrowed(scope, access, stored)
	})
}

// narrowed is the access of an agent of one project: the folders that the project holds now and its person may open.
// Every other folder is closed, as one that does not exist.
func (h *Handler) narrowed(scope agentScope, access restjobs.ProjectAccessState, stored []restjobs.ProjectGroup) (restjobs.ProjectAccessState, error) {
	person := viewer{h: h, caller: scope.person}
	project := projectGroupByID(person.projectGroups(access, stored), scope.project)
	if project == nil {
		return restjobs.ProjectAccessState{}, errAgentProjectGone
	}
	open := restjobs.ProjectAccessState{Projects: make(map[string]restjobs.ProjectAccess, len(project.Folders))}
	for _, alias := range project.Folders {
		folder := restjobs.ProjectAccess{Alias: alias}
		if !access.AllOpen {
			known, found := access.Projects[alias]
			folder.Limited = !found || known.Limited
			// The agent of an admin does not ask as an admin, who is never kept as a member.
			folder.Members = append(slices.Clone(known.Members), h.callerFor(scope.person, ActingAgent{}).ID)
		}
		open.Projects[alias] = folder
	}
	return open, nil
}

type accessContextKey struct{}

// withAccess makes every viewer of the request share one read of the project access.
func withAccess(r *http.Request, read accessReader) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), accessContextKey{}, read))
}

// recentAccess is a read of the project access that everyone typing on live pages shares for a short time.
type recentAccess struct {
	reuse time.Duration

	mu    sync.Mutex
	until time.Time
	state restjobs.ProjectAccessState
	err   error
}

// recentAccessReader is accessReader for what a live page does many times a second. Its answer is at most reuse old.
// Callers wait for a read that is on its way, so a slow store gets one at a time. An error is shared too and opens nothing.
func (h *Handler) recentAccessReader() accessReader {
	return sync.OnceValues(func() (restjobs.ProjectAccessState, error) {
		recent := &h.live.access
		recent.mu.Lock()
		defer recent.mu.Unlock()
		if !time.Now().Before(recent.until) {
			recent.state, recent.err = h.accessReader()()
			recent.until = time.Now().Add(recent.reuse)
		}
		return recent.state, recent.err
	})
}

// viewer is a person in a request: who asks, or another person the request names, such as a new assignee.
func (h *Handler) viewer(r *http.Request, person restserver.Principal) viewer {
	v := h.viewerOf(person)
	v.locations = r.Context()
	v.teammate = person.Role == "submitter" && isDashboardSubmitter(r)
	if agent, ok := actingAgent(r); ok {
		v.connectedAgent = true
		v = v.within(agent.scope())
	}
	if shared, ok := r.Context().Value(accessContextKey{}).(accessReader); ok {
		v.access = shared
	}
	return v
}

// viewerOf is a person outside a request.
func (h *Handler) viewerOf(person restserver.Principal) viewer {
	return viewer{h: h, caller: person, access: h.accessReader()}
}

func (v viewer) notebookContext() context.Context {
	if v.locations != nil {
		return v.locations
	}
	return context.Background()
}

// within holds the viewer to the project of an agent. Without a scope it changes nothing.
func (v viewer) within(scope *agentScope) viewer {
	if scope != nil {
		v.scope, v.access = scope, v.h.scopedAccessReader(*scope)
	}
	return v
}

// agentViewer is a person's connected agent outside a request.
func (h *Handler) agentViewer(person restserver.Principal, agent ActingAgent) viewer {
	agent.person = person
	v := h.viewerOf(h.callerFor(person, agent)).within(agent.scope())
	v.connectedAgent = true
	return v
}

// memoryViewer fixes project membership and folder permissions at the same read.
func (h *Handler) memoryViewer(ctx context.Context, principal restserver.Principal, agent ActingAgent) (viewer, []projectGroupView, error) {
	v := h.agentViewer(principal, agent)
	v.teammate = !v.operator()
	v.locations = ctx
	store, err := v.projectGroupStore()
	if err != nil {
		return viewer{}, nil, err
	}
	access, stored, err := store.StoredProjectGroups(ctx)
	if err != nil {
		return viewer{}, nil, err
	}
	groups := v.projectGroups(access, stored)
	v = v.at(access, stored)
	if v.scope != nil {
		return v, groups, nil
	}
	alone, err := v.standaloneProjects(groups)
	return v, append(groups, alone...), err
}

// standaloneProjects are the folders that the web app lists as projects of their own: those in none of the groups the
// person sees. The colon keeps their IDs apart from those of groups.
func (v viewer) standaloneProjects(groups []projectGroupView) ([]projectGroupView, error) {
	names, _, _, err := v.h.ProjectNames(v.caller)
	if err != nil {
		return nil, err
	}
	known, _ := v.h.knownProjects()
	var alone []projectGroupView
	for _, name := range slices.Compact(v.openNames(names)) {
		if name == "local" || projectGroupOf(groups, name) != nil { // The practice project is not listed either.
			continue
		}
		project := projectGroupView{ID: "folder:" + name, Name: name, Folders: []string{name}}
		if at := slices.IndexFunc(known, func(folder knownProject) bool { return folder.alias == name && folder.notebook }); at >= 0 {
			project.Name = cmp.Or(known[at].title, name)
		}
		alone = append(alone, project)
	}
	return alone, nil
}

// AgentFolders lists the folders that a person's connected agent can be offered.
func (h *Handler) AgentFolders(person restserver.Principal, agent ActingAgent) ([]string, error) {
	if agent.MemoryOnly {
		return nil, restjobs.ErrNotFound
	}
	names, _, _, err := h.ProjectNames(person)
	if err != nil {
		return nil, err
	}
	v := h.agentViewer(person, agent)
	if _, err := v.openProjects(); err != nil {
		return nil, err
	}
	return v.openNames(names), nil
}

// ProjectGroupTitles names the projects the person sees, by ID. It is empty on a server that cannot keep projects.
func (h *Handler) ProjectGroupTitles(ctx context.Context, person restserver.Principal) (map[string]string, error) {
	titles := map[string]string{}
	store, err := h.viewerOf(person).projectGroupStore()
	if err != nil {
		return titles, nil
	}
	access, stored, err := store.StoredProjectGroups(ctx)
	if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		return titles, nil
	}
	if err != nil {
		return nil, err
	}
	for _, project := range h.viewerOf(person).projectGroups(access, stored) {
		titles[project.ID] = project.Name
	}
	return titles, nil
}

// backgroundViewer is a person who makes no request. Everyone in one round of work shares its read of the access.
func (h *Handler) backgroundViewer(id string, access accessReader) viewer {
	role := "submitter"
	if h.isAdmin(id) {
		role = "operator"
	}
	return viewer{h: h, caller: restserver.Principal{ID: id, Role: role}, access: access}
}

// fresh is the same person with the project access read again. Work that goes on after the check uses it: each
// event of a stream, and the last check before a merge.
func (v viewer) fresh() viewer {
	v.access = v.h.accessReader()
	return v.within(v.scope)
}

// recent is fresh for an open live page, which checks before everything it sends.
func (v viewer) recent() viewer {
	v.access = v.h.recentAccessReader()
	return v.within(v.scope)
}

// at is the same person with the project access of one moment, read together with the stored projects.
func (v viewer) at(access restjobs.ProjectAccessState, stored []restjobs.ProjectGroup) viewer {
	v.access = func() (restjobs.ProjectAccessState, error) {
		if v.scope != nil {
			return v.h.narrowed(*v.scope, access, stored)
		}
		return access, nil
	}
	return v
}

// sharesScope reports whether the person may open a folder of the project that holds the agent of this request, or that
// there is no such limit.
func (v viewer) sharesScope() bool {
	if v.scope == nil {
		return true
	}
	state, err := v.access()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(slices.Collect(maps.Keys(state.Projects)), v.CanOpen)
}

func (v viewer) operator() bool { return v.caller.Role == "operator" }

// assetIDs returns the ID of each asset, and gives one to an asset that has none. Pass only what the person may see. An
// answer works without IDs, so a store that cannot number them returns fewer or none, and is not waited for long.
func (h *Handler) assetIDs(refs ...restjobs.AssetRef) map[restjobs.AssetRef]string {
	ids := make(map[restjobs.AssetRef]string, len(refs))
	store, ok := h.manager.(restjobs.AssetIDStore)
	if !ok || len(refs) == 0 {
		return ids
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	numbers, err := store.AssetNumbers(ctx, refs)
	if err != nil {
		return ids
	}
	for ref, number := range numbers {
		ids[ref] = assetID(number)
	}
	return ids
}

// Asset says what a number stands for, when the person may open it. Missing and hidden assets are both ErrNotFound.
func (v viewer) Asset(ctx context.Context, number int64) (assetResponse, error) {
	row, err := v.assetRow(ctx, number)
	return row.assetResponse, err
}

// assetRow is Asset with whether a ticket is done. The title of a page, a picture and code is left to the caller.
func (v viewer) assetRow(ctx context.Context, number int64) (assetRow, error) {
	rows, err := v.assetRows(ctx, []int64{number})
	if err != nil {
		return assetRow{}, err
	}
	if len(rows) == 0 {
		return assetRow{}, restjobs.ErrNotFound
	}
	return rows[0], nil
}

func (v viewer) assetRows(ctx context.Context, numbers []int64) ([]assetRow, error) {
	store, ok := v.h.manager.(restjobs.AssetIDStore)
	if !ok {
		return nil, nil
	}
	details, err := store.AssetsByNumber(ctx, numbers)
	if err != nil {
		return nil, err
	}
	var rows []assetRow
	for _, number := range numbers {
		if item, found := details[number]; found {
			if row, err := v.visibleAsset(number, item); err == nil {
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

func (v viewer) readsTicket(ticket restjobs.ThreadSnapshot) bool {
	return v.opensThread(ticket) && (v.operator() || restjobs.HoldsThread(v.caller.ID, ticket.Thread.Submitter, ticket.Thread.Owner) ||
		v.teammate && v.ReadsProject(restjobs.ThreadRepository(ticket)))
}

func (v viewer) visibleAsset(number int64, ref restjobs.AssetDetails) (assetRow, error) {
	answer := assetRow{assetResponse: assetResponse{AssetID: assetID(number), Kind: ref.Kind}}
	switch ref.Kind {
	case restjobs.AssetTicket:
		ticket := ref.Ticket
		if ticket == nil || !v.readsTicket(*ticket) {
			return assetRow{}, restjobs.ErrNotFound
		}
		project := restjobs.ThreadRepository(*ticket)
		answer.ID, answer.Title, answer.Project = ref.Ref, restjobs.SnapshotTitle(*ticket), project
		done := ticket.Thread.Status == restjobs.ThreadStatusDone
		answer.Done = &done
		return answer, nil
	case restjobs.AssetSchedule:
		schedule := ref.Schedule
		if schedule == nil || v.teammate || !v.operator() && schedule.Owner != v.caller.ID || !v.CanOpen(schedule.Repository) {
			return assetRow{}, restjobs.ErrNotFound
		}
		answer.ID, answer.Title, answer.Project = ref.Ref, restjobs.TaskTitle(schedule.Task), schedule.Repository
		return answer, nil
	case restjobs.AssetFile:
		answer.Project, answer.Title, _ = strings.Cut(ref.Ref, "/")
	case restjobs.AssetPage, restjobs.AssetPicture:
		answer.Project, answer.File, _ = strings.Cut(ref.Ref, "/")
	default:
		answer.Project = ref.Ref
	}
	if !v.CanOpen(answer.Project) {
		return assetRow{}, restjobs.ErrNotFound
	}
	return answer, nil
}

// foldersBeside are the folders of the project that holds the folder, among those the person may open. A folder in no
// project the person sees stands alone.
func (v viewer) foldersBeside(ctx context.Context, folder string) ([]string, error) {
	store, err := v.projectGroupStore()
	if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		return []string{folder}, nil
	}
	access, stored, err := store.StoredProjectGroups(ctx)
	if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		return []string{folder}, nil
	}
	if err != nil {
		return nil, err
	}
	if group := projectGroupOf(v.projectGroups(access, stored), folder); group != nil {
		return group.Folders, nil
	}
	return []string{folder}, nil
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

// CodeFolders names the code of every project the person may open, with its asset ID. It is in the order of the names,
// in which new IDs are given too, because the known projects come in no fixed order.
func (v viewer) CodeFolders(ctx context.Context) []codeFolder {
	var merges map[string]restjobs.CodeMerge
	if store, ok := v.h.manager.(restjobs.ReviewStore); ok {
		merges, _ = store.LatestCodeMerges(ctx)
	}
	known, _ := v.h.knownProjects()
	folders := []codeFolder{}
	var refs []restjobs.AssetRef
	for _, project := range known {
		if !project.notebook && v.CanOpen(project.alias) {
			folder := codeFolder{Folder: project.alias, UpdatedAt: project.updatedAt}
			if merge, ok := merges[project.alias]; ok && folder.UpdatedAt.IsZero() {
				folder.UpdatedAt = merge.At
				folder.UpdatedBy = v.mergeName(ctx, merge)
			}
			folders = append(folders, folder)
		}
	}
	slices.SortFunc(folders, func(a, b codeFolder) int { return cmp.Compare(a.Folder, b.Folder) })
	for _, folder := range folders {
		refs = append(refs, restjobs.AssetRef{Kind: restjobs.AssetCode, Ref: folder.Folder})
	}
	ids := v.h.assetIDs(refs...)
	for i, ref := range refs {
		folders[i].AssetID = ids[ref]
	}
	return folders
}

func (h *Handler) mergeAuthor(ctx context.Context, threadID string, number int) (string, error) {
	store, ok := h.manager.(restjobs.EntryStore)
	if !ok {
		return "", restjobs.ErrNotFound
	}
	comments, err := store.ThreadComments(ctx, threadID)
	if err != nil {
		return "", err
	}
	key := approvalKey(number)
	for _, comment := range comments {
		if comment.Key == key {
			return comment.Author, nil
		}
	}
	return "", nil
}

func (v viewer) mergeName(ctx context.Context, merge restjobs.CodeMerge) string {
	if merge.ThreadID == "" {
		return ""
	}
	snapshot, err := v.OwnThread(merge.ThreadID)
	if err != nil || !restjobs.HoldsThread(v.caller.ID, snapshot.Thread.Submitter, snapshot.Thread.Owner) {
		return ""
	}
	author, err := v.h.mergeAuthor(ctx, merge.ThreadID, merge.Number)
	if err != nil {
		return ""
	}
	if author != "" {
		return v.h.changerName(restjobs.Changer{Kind: restjobs.ChangerPerson, ID: author}, v.caller.ID)
	}
	return merge.By
}

func (v viewer) Usage(ctx context.Context, from, to time.Time) (restjobs.UsageTotals, error) {
	open, err := v.openProjects()
	if err != nil {
		return restjobs.UsageTotals{}, err
	}
	if !v.operator() {
		open = restjobs.OpenProjects{Aliases: v.Projects()}
	}
	return v.h.manager.Usage(ctx, open, from, to)
}

// openProjects is CanOpen for the lists of the store. Its error is the one to answer with.
func (v viewer) openProjects() (restjobs.OpenProjects, error) {
	switch v.caller.Role {
	case "operator":
		return restjobs.OpenProjects{All: true}, nil
	case "submitter":
		state, err := v.access()
		if err != nil {
			return restjobs.OpenProjects{}, err
		}
		open := state.OpenTo(v.caller.ID)
		if v.scope != nil {
			open.Aliases = slices.DeleteFunc(open.Aliases, func(alias string) bool { return alias == "" })
		}
		return open, nil
	}
	return restjobs.OpenProjects{}, nil
}

// CanOpen is the rule for who may see a project or notebook. An administrator opens every one, and anyone else what
// the stored project access says, or nothing when it cannot be read. Work with no project has only the other rules.
// It says nothing about whether the project can take work now; that is repositoryAllowed.
func (v viewer) CanOpen(alias string) bool {
	if v.caller.Role != "submitter" {
		return v.operator()
	}
	if alias == "" {
		return v.scope == nil // An agent of one project does no work outside it.
	}
	state, err := v.access()
	return err == nil && state.CanOpen(alias, v.caller.ID)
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

// withOpenNotes leaves out the notes a run was given from notebooks the person may not open now, also from their number.
// Notes are only left out of a full list. A list that lost some here must not say that there were more, because the
// person could then count what they may not see.
func (v viewer) withOpenNotes(job restjobs.Snapshot) restjobs.Snapshot {
	hidden := func(note restjobs.RunNote) bool { return !v.CanOpen(note.Folder) }
	if job.Verification == nil || len(job.Verification.Notes) == 0 {
		return job
	}
	evidence := *job.Verification
	evidence.Notes = slices.DeleteFunc(slices.Clone(evidence.Notes), hidden)
	if len(evidence.Notes) < len(job.Verification.Notes) {
		evidence.NotesLeftOut = nil
	} else {
		evidence.NotesLeftOut = maps.Clone(evidence.NotesLeftOut)
		maps.DeleteFunc(evidence.NotesLeftOut, func(folder string, _ int) bool { return !v.CanOpen(folder) })
	}
	job.Verification = &evidence
	return job
}

// ReadsProject reports whether the person may read what teammates did in a project. A submitter
// may only while the project is available, and a project of the projects folder stays readable while its
// Worker is away; an operator also reads what a removed project left behind.
func (v viewer) ReadsProject(alias string) bool {
	return v.CanOpen(alias) && (v.operator() || v.CanStartIn(alias) || slices.Contains(v.h.folderAliases(v.notebookContext()), alias))
}

// CanStartIn reports whether the person may give a project new work now.
func (v viewer) CanStartIn(alias string) bool {
	allowed, _, _ := v.h.repositoryAdmission(v.notebookContext(), alias)
	return v.CanOpen(alias) && allowed
}

// Projects lists the projects whose tickets a teammate reads.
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
	return v.openNames(append(aliases, h.folderAliases(v.notebookContext())...))
}

func (v viewer) openNames(aliases []string) []string {
	return slices.DeleteFunc(aliases, func(alias string) bool { return !v.CanOpen(alias) })
}

// errProjectsUnavailable answers a request for what projects hold, such as goals, when the project access cannot be read.
var errProjectsUnavailable = errors.New("projects are unavailable")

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

func (v viewer) returnedFiles(ctx context.Context, project, thread, name, job string) ([]restjobs.ReturnedFile, error) {
	store, ok := v.h.manager.(restjobs.ReturnedFileReader)
	if !ok || !v.CanOpen(project) {
		return nil, nil
	}
	return store.ReturnedFiles(ctx, project, thread, name, job)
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

// freshCopyStore limits the choice to holders who can read the queued run in full.
func (h *Handler) freshCopyStore(ticket restjobs.ThreadSnapshot, job restjobs.Snapshot, person string) *restjobs.PostgresStore {
	thread := ticket.Thread
	if thread.CompletedAt != nil || !restjobs.HoldsThread(person, thread.Submitter, thread.Owner) || !seesWholeJob(thread, job, person) {
		return nil
	}
	return h.filesStore()
}

// visibleCopies takes only terminal runs the caller sees in full.
func (h *Handler) visibleCopies(ctx context.Context, ids []string) map[string]restjobs.WorkCopy {
	var copies map[string]restjobs.WorkCopy
	if s, ok := h.manager.(interface {
		WorkCopies(context.Context, []string) (map[string]restjobs.WorkCopy, error)
	}); ok && len(ids) > 0 {
		copies, _ = s.WorkCopies(ctx, ids)
	}
	return copies
}

// Only request delivery for the latest run of an open ticket the caller holds.
type deliveryStore interface {
	Deliveries(context.Context, []string) (map[string]restjobs.Delivery, error)
	QueueDelivery(context.Context, string, bool) error
}

func (h *Handler) delivery(ctx context.Context, id string, admin bool) *deliveryView {
	return h.deliveries(ctx, []string{id}, admin)[id]
}
func (h *Handler) deliveries(ctx context.Context, ids []string, admin bool) map[string]*deliveryView {
	store, ok := h.manager.(deliveryStore)
	if !ok || h.config.RemoteWorkerAPI == nil || len(ids) == 0 {
		return nil
	}
	data, err := store.Deliveries(ctx, ids)
	if err != nil {
		return nil
	}
	views := make(map[string]*deliveryView, len(data))
	for id, d := range data {
		views[id] = h.deliveryView(id, d, admin)
	}
	return views
}

// The caller has already passed TicketOf and the ticket holder check.
func (h *Handler) queueDelivery(ctx context.Context, id string, check bool, commit, actor string) error {
	if commit != "" {
		store, ok := h.config.RemoteWorkerAPI.Store.(*restjobs.PostgresStore)
		if !ok {
			return restjobs.ErrInvalidTransition
		}
		return store.AllowDelivery(ctx, id, commit, actor)
	}
	return h.manager.(deliveryStore).QueueDelivery(ctx, id, check)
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

// Job reads a run the person may open: any for an operator, and for a submitter one they own or one that answers
// their comment while they still read its project.
func (v viewer) Job(id string) (restjobs.Snapshot, error) {
	if v.operator() {
		return v.h.manager.Get(id)
	}
	if _, err := v.openProjects(); err != nil {
		return restjobs.Snapshot{}, err
	}
	job, err := v.h.manager.GetForPrincipal(id, v.caller.ID)
	if errors.Is(err, restjobs.ErrNotFound) {
		job, err = v.replyJob(id)
	}
	return v.openedJob(job, err)
}

// openedJob hides a run whose project the person may not open, or whose ticket opensThread refuses, and the notes in
// notebooks they may not open.
func (v viewer) openedJob(job restjobs.Snapshot, err error) (restjobs.Snapshot, error) {
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	if !v.CanOpen(job.Request.Repository) {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	store, ok := v.h.manager.(restjobs.ThreadStore)
	job = v.withOpenNotes(job)
	if open.All || !ok {
		return job, nil
	}
	threadID, err := store.JobThreadID(context.Background(), job.ID)
	if err != nil {
		return restjobs.Snapshot{}, errThreadsUnavailable
	}
	if threadID != "" {
		if _, err := v.openedThread(store.GetThread(threadID)); err != nil {
			return restjobs.Snapshot{}, err
		}
	}
	return job, nil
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

// InterruptedIDs is the admin's recovery list, not a submitter's own jobs.
func (v viewer) InterruptedIDs(ctx context.Context) ([]string, error) {
	if !v.operator() {
		return nil, restjobs.ErrNotFound
	}
	reader, ok := v.h.manager.(interface {
		InterruptedIDs(context.Context) ([]string, error)
	})
	if !ok {
		return nil, nil
	} // Memory has no interrupted runs.
	return reader.InterruptedIDs(ctx)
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
// stream stops when the person may no longer read the run. It asks after the read: access that ends in between
// must not let the newest events out.
func (v viewer) JobStream(ctx context.Context, id string) (restjobs.Snapshot, restjobs.History, error) {
	job, history, err := v.h.manager.EventStreamState(ctx, id)
	if !v.operator() {
		if _, refused := v.fresh().Job(id); refused != nil {
			return restjobs.Snapshot{}, restjobs.History{}, refused
		}
	}
	return job, history, err
}

// OwnJobs lists the runs a submitter owns. The store leaves out what openedJob hides, before it cuts a page.
func (v viewer) OwnJobs(ctx context.Context, after, snapshot uint64, limit int) (restjobs.JobPage, error) {
	open, err := v.openProjects()
	if err != nil {
		return restjobs.JobPage{}, err
	}
	return v.h.manager.ListForPrincipal(ctx, v.caller.ID, open, after, snapshot, limit)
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

// ticketProof only takes jobs from a ticket already opened by the viewer.
func (h *Handler) ticketProof(ctx context.Context, snapshot restjobs.ThreadSnapshot, callerID string) map[string][]restjobs.Proof {
	store, ok := h.manager.(restjobs.ProofStore)
	if !ok {
		return nil
	}
	var ids []string
	for _, job := range snapshot.Jobs {
		if canReadReply(snapshot.Thread, job, callerID) && !job.AwaitingAnswer() {
			ids = append(ids, job.ID)
		}
	}
	files, _ := store.Proofs(ctx, ids...)
	return files
}

func (v viewer) ticketProofData(ctx context.Context, id, key string) (restjobs.Proof, []byte, error) {
	snapshot, _, err := v.Thread(id)
	if err != nil {
		return restjobs.Proof{}, nil, err
	}
	for job, files := range v.h.ticketProof(ctx, snapshot, v.caller.ID) {
		for _, f := range files {
			if f.Key != key || f.Reason != "" {
				continue
			}
			data, err := v.h.manager.(restjobs.ProofStore).ProofData(ctx, job, key)
			if err != nil || f.MediaType == "" || restjobs.ProofType(data) != f.MediaType {
				return restjobs.Proof{}, nil, restjobs.ErrNotFound
			}
			return f, data, nil
		}
	}
	return restjobs.Proof{}, nil, restjobs.ErrNotFound
}

// jobWriter admits and stops runs without reading them. Who may stop one is decided by Job first.
type jobWriter interface {
	AdmitAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.Snapshot, bool, error)
	Cancel(id string) (restjobs.Snapshot, error)
}

func (h *Handler) jobWriter() jobWriter { return h.manager }

// errGoalsUnavailable answers a server whose store has no goals.
var errGoalsUnavailable = errors.New("goals are unavailable")

func (v viewer) proposalStore() (proposalStore, bool) {
	store, ok := v.h.manager.(proposalStore)
	return store, ok
}

func (v viewer) goals() (restjobs.GoalStore, error) {
	store, ok := v.h.manager.(restjobs.GoalStore)
	if !ok {
		return nil, errGoalsUnavailable
	}
	return store, nil
}

// Goal reads a goal of a project the person reads. Missing and hidden goals are both ErrNotFound.
func (v viewer) Goal(id string) (restjobs.Goal, error) {
	store, err := v.goals()
	if err != nil {
		return restjobs.Goal{}, err
	}
	goal, err := store.GetGoal(id)
	if err == nil && !v.ReadsProject(goal.Repository) {
		return restjobs.Goal{}, restjobs.ErrNotFound
	}
	return goal, err
}

// Goals lists what Goal reads, in one project or, when project is empty, in all.
func (v viewer) Goals(project string) ([]restjobs.Goal, error) {
	store, err := v.goals()
	if err != nil {
		return nil, err
	}
	goals, err := store.ListGoals(project)
	return slices.DeleteFunc(goals, func(goal restjobs.Goal) bool { return !v.ReadsProject(goal.Repository) }), err
}

// GoalThreads excludes unreadable tickets before deriving any goal counts or results.
func (v viewer) GoalThreads(goalID string) ([]restjobs.ThreadSnapshot, error) {
	goals, err := v.goals()
	if err != nil {
		return nil, err
	}
	threads, err := v.threads()
	if err != nil {
		return nil, err
	}
	ids, err := goals.ListGoalThreadIDs(goalID)
	if err != nil {
		return nil, err
	}
	visible := v.SeesThreads()
	snapshots := make([]restjobs.ThreadSnapshot, 0, len(ids))
	for _, id := range ids {
		snapshot, err := threads.GetThread(id)
		if errors.Is(err, restjobs.ErrNotFound) {
			// A request removed since membership was read no longer belongs to the Goal's view.
			continue
		}
		if err != nil {
			return nil, err
		}
		if v.opensThread(snapshot) && visible(restjobs.ThreadReaders{Submitter: snapshot.Thread.Submitter, Owner: snapshot.Thread.Owner, Repository: restjobs.ThreadRepository(snapshot)}) {
			snapshot, _ = v.agentTicket(snapshot, nil)
			snapshots = append(snapshots, snapshot)
		}
	}
	return snapshots, nil
}

// ThreadGoal reads the goal of a ticket, or ErrNotFound when it has none the person reads.
func (v viewer) ThreadGoal(threadID string) (restjobs.Goal, error) {
	store, err := v.goals()
	if err != nil {
		return restjobs.Goal{}, err
	}
	id, err := store.ThreadGoalID(threadID)
	if err != nil || id == "" {
		return restjobs.Goal{}, restjobs.ErrNotFound
	}
	return v.Goal(id)
}

// goalWriter is the goal store without its reads. The store refuses a person who may not edit the goal.
type goalWriter interface {
	CreateGoal(actor string, input restjobs.GoalInput) (restjobs.Goal, error)
	UpdateGoal(id, actor string, operator bool, update restjobs.GoalUpdate) (restjobs.Goal, error)
	DeleteGoal(id, actor string, operator bool) error
	SetThreadGoal(actor, threadID, goalID, repository string, operator bool) error
}

// goalWriter returns the goal changes, or writes 503 when the server has no goals.
func (h *Handler) goalWriter(w http.ResponseWriter) (goalWriter, bool) {
	store, ok := h.manager.(interface {
		restjobs.GoalStore
		restjobs.ThreadStore
	})
	if !ok {
		h.writeManagerError(w, errGoalsUnavailable)
	}
	return store, ok
}

// errEventsUnavailable answers a server whose store has no events.
var errEventsUnavailable = errors.New("events are unavailable")

func (v viewer) events() (restjobs.EventStore, error) {
	store, ok := v.h.manager.(restjobs.EventStore)
	if !ok {
		return nil, errEventsUnavailable
	}
	return store, nil
}

// Event reads an event of a project the person may open, or one with no project. Missing and hidden events are both
// ErrNotFound.
func (v viewer) Event(id string) (restjobs.CalendarEvent, error) {
	store, err := v.events()
	if err != nil {
		return restjobs.CalendarEvent{}, err
	}
	return v.openedEvent(store.GetEvent(id))
}

func (v viewer) openedEvent(event restjobs.CalendarEvent, err error) (restjobs.CalendarEvent, error) {
	if err == nil && !v.CanOpen(event.Repository) {
		return restjobs.CalendarEvent{}, restjobs.ErrNotFound
	}
	return event, err
}

// Occurrences lists when the events that Event reads take place in the range. The bool is true when there are more.
func (v viewer) Occurrences(window restjobs.CalendarRange) ([]restjobs.Occurrence, bool, error) {
	store, err := v.events()
	if err != nil {
		return nil, false, err
	}
	open, err := v.openProjects()
	if err != nil {
		return nil, false, err
	}
	return store.ListCalendar(window, open)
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

// ActiveSchedules lists the active schedules of the projects the person may open, also those of others. It is wider
// than Schedules, so show no more of one than when it runs, for whom, and its title.
func (v viewer) ActiveSchedules() ([]restjobs.Schedule, error) {
	store, err := v.schedules()
	if errors.Is(err, errSchedulesUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := v.openProjects(); err != nil {
		return nil, err
	}
	schedules, err := store.ListAllSchedules()
	return slices.DeleteFunc(schedules, func(schedule restjobs.Schedule) bool {
		return schedule.Status != restjobs.ScheduleActive || !v.CanOpen(schedule.Repository)
	}), err
}

// eventChanges changes the calendar's events, and tells the open calendars. Read the event with Event first; the store
// refuses a person who may not edit it, and a revision other than the one read.
type eventChanges struct {
	person viewer
	store  restjobs.EventStore
}

// eventWriter returns the event changes for the person, or writes 503 when the server has no events.
func (h *Handler) eventWriter(w http.ResponseWriter, person viewer) (eventChanges, bool) {
	store, err := person.events()
	if err != nil {
		h.writeManagerError(w, err)
	}
	return eventChanges{person: person, store: store}, err == nil
}

func (e eventChanges) changed(err error, aliases ...string) {
	if err == nil {
		e.person.h.threadEvents.calendarChanged(aliases...)
	}
}

// Create hides the event of an earlier request with the same key when it has since closed to the person.
func (e eventChanges) Create(key string, input restjobs.EventInput) (restjobs.CalendarEvent, bool, error) {
	event, replayed, err := e.store.CreateEvent(e.person.caller.ID, key, input)
	if !replayed {
		e.changed(err, event.Repository)
	}
	event, err = e.person.openedEvent(event, err)
	return event, replayed, err
}

func (e eventChanges) Update(event restjobs.CalendarEvent, input restjobs.EventInput) (restjobs.CalendarEvent, error) {
	saved, err := e.store.UpdateEvent(event.ID, e.person.caller.ID, e.person.operator(), event.Revision, input)
	e.changed(err, event.Repository, saved.Repository)
	return saved, err
}

func (e eventChanges) Delete(event restjobs.CalendarEvent) error {
	err := e.store.DeleteEvent(event.ID, e.person.caller.ID, e.person.operator(), event.Revision)
	e.changed(err, event.Repository)
	return err
}

func (e eventChanges) Skip(event restjobs.CalendarEvent, day string) error {
	err := e.store.SkipOccurrence(event.ID, e.person.caller.ID, e.person.operator(), event.Revision, day)
	e.changed(err, event.Repository)
	return err
}

func (e eventChanges) Replace(event restjobs.CalendarEvent, day string, input restjobs.EventInput) (restjobs.CalendarEvent, error) {
	made, err := e.store.ReplaceOccurrence(event.ID, e.person.caller.ID, e.person.operator(), event.Revision, day, input)
	e.changed(err, event.Repository, made.Repository)
	return made, err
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

// errSchedulesUnavailable answers a server whose store has no schedules.
var errSchedulesUnavailable = errors.New("schedules are unavailable")

func (v viewer) schedules() (restjobs.ScheduleStore, error) {
	store, ok := v.h.manager.(restjobs.ScheduleStore)
	if !ok {
		return nil, errSchedulesUnavailable
	}
	return store, nil
}

// Schedule reads a schedule the person created, or any for an operator. Missing and hidden schedules are both ErrNotFound.
func (v viewer) Schedule(id string) (restjobs.Schedule, error) {
	store, err := v.schedules()
	if err != nil {
		return restjobs.Schedule{}, err
	}
	schedule, err := store.GetSchedule(id)
	if err == nil && (!v.operator() && schedule.Owner != v.caller.ID || !v.CanOpen(schedule.Repository)) {
		return restjobs.Schedule{}, restjobs.ErrNotFound
	}
	return schedule, err
}

// Schedules lists what Schedule reads.
func (v viewer) Schedules() ([]restjobs.Schedule, error) {
	store, err := v.schedules()
	if err != nil {
		return nil, err
	}
	if v.operator() {
		return store.ListAllSchedules()
	}
	schedules, err := store.ListSchedules(v.caller.ID)
	return slices.DeleteFunc(schedules, func(schedule restjobs.Schedule) bool { return !v.CanOpen(schedule.Repository) }), err
}

// RecentSchedules lists the newest schedules for the operator's dashboard.
func (v viewer) RecentSchedules(limit int) ([]restjobs.Schedule, error) {
	store, err := v.schedules()
	if err != nil || !v.operator() {
		return nil, err
	}
	return store.ListRecentSchedules(limit)
}

// OpenScheduleTicket is the ticket that keeps the timed runs of a schedule the person reads from starting, or empty. A
// read that fails only leaves out the way to the ticket.
func (v viewer) OpenScheduleTicket(ctx context.Context, schedule restjobs.Schedule) string {
	store, err := v.schedules()
	if err != nil {
		return ""
	}
	id, err := store.OpenScheduleTicket(ctx, schedule)
	if err != nil {
		return ""
	}
	return id
}

// ScheduleRuns lists the runs of a schedule that Schedule reads. An earlier run can name another project, so the
// store leaves out what the person may not open before it cuts a page.
func (v viewer) ScheduleRuns(id string, before uint64, limit int) (restjobs.ScheduleRunPage, error) {
	store, err := v.schedules()
	if err != nil {
		return restjobs.ScheduleRunPage{}, err
	}
	if _, err := v.Schedule(id); err != nil {
		return restjobs.ScheduleRunPage{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.ScheduleRunPage{}, err
	}
	return store.ListScheduleRuns(id, v.caller.ID, v.operator(), open, before, limit)
}

// ScheduleHistory lists the changes to a schedule that Schedule reads. They name no project.
func (v viewer) ScheduleHistory(id string, after int64, limit int) (restjobs.ScheduleAuditPage, error) {
	store, err := v.schedules()
	if err != nil {
		return restjobs.ScheduleAuditPage{}, err
	}
	if _, err := v.Schedule(id); err != nil {
		return restjobs.ScheduleAuditPage{}, err
	}
	return store.ListScheduleHistory(id, v.caller.ID, v.operator(), after, limit)
}

// scheduleChanges changes the schedules the person may open. The store refuses one they did not create.
type scheduleChanges struct {
	person viewer
	store  restjobs.ScheduleStore
}

// scheduleWriter returns the schedule changes for the person, or writes 503 when the store has no schedules.
func (h *Handler) scheduleWriter(w http.ResponseWriter, person viewer) (scheduleChanges, bool) {
	store, err := person.schedules()
	if err != nil {
		h.writeManagerError(w, err)
	}
	return scheduleChanges{person: person, store: store}, err == nil
}

// openID is the ID to change and its project, or none for a schedule the person may not open. The store then answers
// as it does for one that does not exist, whatever else is wrong with the change.
func (s scheduleChanges) openID(id string) (openID, alias string, err error) {
	schedule, err := s.store.GetSchedule(id)
	switch {
	case errors.Is(err, restjobs.ErrNotFound):
		return id, "", nil
	case err != nil:
		return "", "", err
	case !s.person.CanOpen(schedule.Repository):
		return "", "", nil
	}
	return id, schedule.Repository, nil
}

// Create hides the schedule of an earlier request with the same key when it has since closed to the person.
func (s scheduleChanges) Create(key string, input restjobs.ScheduleInput) (restjobs.Schedule, bool, error) {
	schedule, replayed, err := s.store.CreateSchedule(s.person.caller.ID, key, input)
	if err == nil && !replayed {
		s.person.h.threadEvents.calendarChanged(schedule.Repository)
	}
	if err == nil && !s.person.CanOpen(schedule.Repository) {
		return restjobs.Schedule{}, false, restjobs.ErrNotFound
	}
	return schedule, replayed, err
}

func (s scheduleChanges) Mutate(id string, revision int64, mutation restjobs.ScheduleMutation, input *restjobs.ScheduleInput) (restjobs.Schedule, error) {
	id, before, err := s.openID(id)
	if err != nil {
		return restjobs.Schedule{}, err
	}
	schedule, err := s.store.MutateScheduleAs(id, s.person.caller.ID, s.person.operator(), revision, mutation, input)
	if err == nil {
		s.person.h.threadEvents.calendarChanged(before, schedule.Repository)
	}
	return schedule, err
}

func (s scheduleChanges) RunNow(id string) (restjobs.ScheduleRun, error) {
	id, _, err := s.openID(id)
	if err != nil {
		return restjobs.ScheduleRun{}, err
	}
	return s.store.RunScheduleNow(id, s.person.caller.ID, s.person.operator())
}

// Notebooks lists the ready notebooks the person may open. It returns nil when readyNotebooks does. It also does when the
// folder report is stale and they may open none of the database's, so the answer does not tell that there are some.
func (v viewer) Notebooks() []FolderProject {
	open := slices.DeleteFunc(v.h.readyNotebooks(v.notebookContext()), func(notebook FolderProject) bool { return !v.CanOpen(notebook.Name) })
	if len(open) == 0 && !v.h.folders.fresh() {
		return nil
	}
	return open
}

// NotebookNames names what Notebooks lists, or returns nil as it does.
func (v viewer) NotebookNames() []string { return notebookNames(v.Notebooks()) }

// AskNotebook asks a notebook the person may open, wherever it is kept. The bool is false when it did not answer.
func (v viewer) AskNotebook(ctx context.Context, kind, name string) (json.RawMessage, bool) {
	return v.askNotebook(ctx, kind, name, map[string]string{})
}

func (v viewer) askNotebook(ctx context.Context, kind, name string, args map[string]string) (json.RawMessage, bool) {
	data, err := v.openNotebook(ctx, kind, name, args)
	return data, err == nil
}

// openNotebook is askNotebook for a caller that needs the reason of a failure.
func (v viewer) openNotebook(ctx context.Context, kind, name string, args map[string]string) (json.RawMessage, error) {
	if !v.CanOpen(name) {
		return nil, errProjectsUnavailable
	}
	return v.h.backend.callNotebook(ctx, kind, name, args)
}

// noteNotebook is the notebook a new note of the project that holds the folder goes in, as noteNotebook in the web app
// chooses it: the main folder, else the only notebook, else the one with the newest page. A handInRefused says that
// there is none, and any other error that it is not known now.
func (v viewer) noteNotebook(ctx context.Context, folder string) (string, error) {
	folders, main := []string{folder}, ""
	groups, _, err := v.ProjectGroups(ctx)
	if err != nil && !errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		return "", err
	}
	if group := projectGroupOf(groups, folder); group != nil {
		folders = group.Folders
		if group.Main != nil {
			main = *group.Main
		}
	}
	notebooks := v.NotebookNames()
	if notebooks == nil {
		return "", errProjectsUnavailable
	}
	notebooks = slices.DeleteFunc(notebooks, func(name string) bool { return !slices.Contains(folders, name) })
	if slices.Contains(notebooks, main) {
		return main, nil
	}
	if len(notebooks) == 0 {
		return "", handInRefused("this project has no place for notes yet")
	}
	newest, at := notebooks[0], time.Time{}
	if len(notebooks) == 1 {
		return newest, nil
	}
	for _, name := range notebooks {
		data, ok := v.AskNotebook(ctx, "list_pages", name)
		var answer struct {
			Pages []struct {
				UpdatedAt time.Time `json:"updated_at"`
			} `json:"pages"`
		}
		if !ok || json.Unmarshal(data, &answer) != nil {
			return "", errProjectsUnavailable
		}
		for _, page := range answer.Pages {
			if page.UpdatedAt.After(at) {
				newest, at = name, page.UpdatedAt
			}
		}
	}
	return newest, nil
}

// AskNotebookForDigest is AskNotebook for the weekly digest, whose readers share the answer of a call that is on its way.
func (v viewer) AskNotebookForDigest(ctx context.Context, kind, name string) (json.RawMessage, bool) {
	if !v.CanOpen(name) {
		return nil, false
	}
	return v.h.digestCalls.ask(ctx, digestCallKey{kind, name}, func(ctx context.Context) (json.RawMessage, bool) {
		data, err := v.h.backend.callNotebook(ctx, kind, name, map[string]string{})
		return data, err == nil
	})
}

// searchMemory restricts both storage homes before ranking. Old Workers may ignore the list.
func (v viewer) searchMemory(ctx context.Context, names []string, query string) projectsfolder.PageSearch {
	names = v.openNames(slices.Clone(names))
	if len(names) == 0 {
		return projectsfolder.PageSearch{}
	}
	data, err := v.h.backend.callNotebook(ctx, "search_pages", "", pageSearchArgs{Query: query, Notebooks: &names, ready: names})
	var found projectsfolder.PageSearch
	if err != nil || json.Unmarshal(data, &found) != nil {
		return projectsfolder.PageSearch{Truncated: true}
	}
	found.Results = slices.DeleteFunc(found.Results, func(page projectsfolder.SearchResult) bool { return !slices.Contains(names, page.Notebook) })
	found.Truncated = found.Truncated || !found.Limited
	return found
}

// pageSearch is what the Worker is asked to search. For a person who may not open everything it names the notebooks they
// may open, so what the Worker leaves out for its limits says nothing about the others.
func (v viewer) pageSearch(q string) pageSearchArgs {
	args := pageSearchArgs{Query: q}
	if v.h.notes != nil {
		args.ready = v.NotebookNames()
		args.stale = !v.h.folders.fresh()
	}
	if open, err := v.openProjects(); err != nil || !open.All {
		// Never null, which asks for every notebook. The empty alias stands for work without a project.
		names := slices.DeleteFunc(append([]string{}, open.Aliases...), func(alias string) bool { return alias == "" })
		slices.Sort(names)
		args.Notebooks = &names
	}
	return args
}

// OpenPages keeps the pages of a search that the person may open. For a person who may open everything the answer stays
// as the Worker sent it. An older Worker ignores the names of pageSearch and searches every notebook. Whether it left
// out more pages then says something about the others, so its answer always reads as truncated. An answer that cannot
// be read shows no page.
func (v viewer) OpenPages(answer json.RawMessage) json.RawMessage {
	nothing := json.RawMessage(`{"results":[],"truncated":true}`)
	var found projectsfolder.PageSearch
	if json.Unmarshal(answer, &found) != nil {
		return nothing
	}
	if open, err := v.openProjects(); err == nil && open.All {
		return answer
	}
	found.Truncated = found.Truncated || !found.Limited
	found.Limited = false
	found.Results = append([]projectsfolder.SearchResult{}, slices.DeleteFunc(found.Results, func(page projectsfolder.SearchResult) bool {
		return !v.CanOpen(page.Notebook)
	})...)
	kept, err := json.Marshal(found)
	if err != nil {
		return nothing
	}
	return kept
}

// projectGroupView is a project as one person sees it. It never says that something is left out.
type projectGroupView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Picture is empty when the project has none.
	Picture string `json:"picture"`
	// Main is null when the project has no main folder.
	Main *string `json:"main"`
	// Folders are those the person may open, the main folder first and then by alias.
	Folders   []string `json:"folders"`
	CanManage bool     `json:"can_manage"`
	Revision  int64    `json:"revision"`

	mine bool // The person made it.
}

// projectGroup is a stored project as the person sees it. A project is seen by the people who may open its main folder.
// Without one its maker and the admin see it.
func (v viewer) projectGroup(stored restjobs.ProjectGroup) (projectGroupView, bool) {
	mine := stored.CreatedBy != "" && stored.CreatedBy == v.caller.ID
	sees := v.operator() || mine && v.CanOpen("")
	if stored.Main != "" {
		sees = v.CanOpen(stored.Main)
	}
	if !sees {
		return projectGroupView{}, false
	}
	seen := projectGroupView{ID: stored.ID, Name: stored.Name, Picture: stored.Picture, Folders: []string{}, CanManage: mine || v.operator(), Revision: stored.Revision, mine: mine}
	if stored.Main != "" {
		seen.Main = &stored.Main
		seen.Folders = append(seen.Folders, stored.Main)
	}
	for _, alias := range v.openNames(slices.Clone(stored.Folders)) {
		if alias != stored.Main {
			seen.Folders = append(seen.Folders, alias)
		}
	}
	return seen, true
}

// projectGroups are the stored projects the person sees, by name. access is from the moment the projects were read.
func (v viewer) projectGroups(access restjobs.ProjectAccessState, stored []restjobs.ProjectGroup) []projectGroupView {
	if v.scope != nil {
		person := viewer{h: v.h, caller: v.scope.person}
		return slices.DeleteFunc(person.projectGroups(access, stored), func(project projectGroupView) bool { return project.ID != v.scope.project })
	}
	v.access = func() (restjobs.ProjectAccessState, error) { return access, nil }
	seen := []projectGroupView{}
	for _, project := range stored {
		if view, ok := v.projectGroup(project); ok {
			seen = append(seen, view)
		}
	}
	slices.SortFunc(seen, func(a, b projectGroupView) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return seen
}

func (v viewer) projectGroupStore() (restjobs.ProjectGroupStore, error) {
	store, ok := v.h.manager.(restjobs.ProjectGroupStore)
	if !ok {
		return nil, restjobs.ErrProjectGroupsUnsupported
	}
	return store, nil
}

// ProjectGroups lists the projects the person sees, each with only the folders they may open, and the code they may open
// by the same read of the access. It returns an error, never a shorter list, when the access or the projects cannot be
// read.
func (v viewer) ProjectGroups(ctx context.Context) ([]projectGroupView, []codeFolder, error) {
	store, err := v.projectGroupStore()
	if err != nil {
		return nil, nil, err
	}
	access, stored, err := store.StoredProjectGroups(ctx)
	if err != nil {
		return nil, nil, err
	}
	return v.projectGroups(access, stored), v.at(access, stored).CodeFolders(ctx), nil
}

// canvasGate decides what a person sees and moves on one canvas: the cards of folders they may open, and of the requests
// among them those they may read, on the card of their own folder. A request that does not exist is no different from
// one they may not read.
type canvasGate struct {
	person viewer
	at     canvasAddress
	// known says that the server knows the folder of the address. projects are those whose tickets a teammate reads.
	// Both are asked before the store, whose transaction must not wait for anything else.
	known    bool
	projects []string
	folders  []string
}

func (v viewer) canvasGate(at canvasAddress) canvasGate {
	return canvasGate{person: v, at: at, known: at.Folder != "" && v.h.knowsFolder(at.Folder), projects: v.ticketProjects()}
}

// open is the gate with the access and the projects of one moment. It is ErrNotFound when the person has no such project
// page. A folder in a project they see has its cards there. In a project they do not see, it stands alone to them.
func (g canvasGate) open(access restjobs.ProjectAccessState, stored []restjobs.ProjectGroup) (canvasGate, error) {
	g.person = g.person.at(access, stored)
	seen := g.person.projectGroups(access, stored)
	if g.at.Project != "" {
		project := projectGroupByID(seen, g.at.Project)
		if project == nil {
			return canvasGate{}, restjobs.ErrNotFound
		}
		g.folders = project.Folders
		return g, nil
	}
	if !g.person.mayPlace(access, g.at.Folder, g.known, seen) || projectGroupOf(seen, g.at.Folder) != nil {
		return canvasGate{}, restjobs.ErrNotFound
	}
	g.folders = []string{g.at.Folder}
	return g, nil
}

// sees returns the check for one card of an open gate. requests are who may read the tickets among the cards.
func (g canvasGate) sees(requests map[string]restjobs.ThreadReaders) func(restjobs.CanvasPlace) bool {
	reads := g.person.seesThreadsIn(g.projects)
	return func(card restjobs.CanvasPlace) bool {
		if !slices.Contains(g.folders, card.Folder) {
			return false
		}
		id, ok := card.Request()
		if !ok {
			return true
		}
		readers, ok := requests[id]
		return ok && readers.Repository == card.Folder && reads(readers)
	}
}

// shown are the places the person sees. Nothing says that one is left out.
func (g canvasGate) shown(canvas restjobs.Canvas) []restjobs.CanvasPlace {
	sees, places := g.sees(canvas.Requests), []restjobs.CanvasPlace{}
	for _, place := range canvas.Places {
		if sees(place) {
			places = append(places, place)
		}
	}
	return places
}

// Canvas returns the places of the cards the person sees on a canvas.
func (v viewer) Canvas(ctx context.Context, at canvasAddress) ([]restjobs.CanvasPlace, error) {
	store, err := v.projectGroupStore()
	if err != nil {
		return nil, err
	}
	gate := v.canvasGate(at)
	access, stored, canvas, err := store.StoredCanvas(ctx, at.home())
	if err != nil {
		return nil, err
	}
	if gate, err = gate.open(access, stored); err != nil {
		return nil, err
	}
	return gate.shown(canvas), nil
}

// MoveCards stores where cards stand, and returns those that got a place. It is ErrNotFound, and nothing is stored, when
// one is of a folder the person does not see on this canvas. The card of a request they cannot read is passed over without
// a word: they neither move it nor fill the canvas with cards that nobody sees.
func (v viewer) MoveCards(ctx context.Context, at canvasAddress, moved, rest []restjobs.CanvasPlace) (placed []restjobs.CanvasPlace, err error) {
	err = v.changeCanvas(ctx, at, func(ctx context.Context, tx *restjobs.ProjectGroupTx, gate canvasGate) error {
		for _, card := range slices.Concat(moved, rest) {
			if !slices.Contains(gate.folders, card.Folder) {
				return restjobs.ErrNotFound
			}
		}
		requests, err := tx.ThreadReaders(ctx, restjobs.CanvasRequests(slices.Concat(moved, rest)))
		if err != nil {
			return err
		}
		sees := gate.sees(requests)
		unseen := func(card restjobs.CanvasPlace) bool { return !sees(card) }
		moved, rest := slices.DeleteFunc(slices.Clone(moved), unseen), slices.DeleteFunc(slices.Clone(rest), unseen)
		if len(moved)+len(rest) == 0 {
			return nil
		}
		placed, err = tx.PlaceCards(ctx, at.home(), moved, rest)
		return err
	})
	return placed, err
}

// ClearCanvas forgets the places of the cards the person sees on a canvas, and returns them.
func (v viewer) ClearCanvas(ctx context.Context, at canvasAddress) (cleared []restjobs.CanvasPlace, err error) {
	err = v.changeCanvas(ctx, at, func(ctx context.Context, tx *restjobs.ProjectGroupTx, gate canvasGate) error {
		canvas, err := tx.Canvas(ctx, at.home())
		if err != nil {
			return err
		}
		cleared = gate.shown(canvas)
		return tx.ClearCards(ctx, at.home(), cleared)
	})
	return cleared, err
}

func (v viewer) changeCanvas(ctx context.Context, at canvasAddress, change func(context.Context, *restjobs.ProjectGroupTx, canvasGate) error) error {
	store, err := v.projectGroupStore()
	if err != nil {
		return err
	}
	gate := v.canvasGate(at)
	return store.ChangeProjectGroups(ctx, v.caller.ID, func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		stored, err := tx.StoredProjectGroups(ctx)
		if err != nil {
			return err
		}
		open, err := gate.open(tx.Access(), stored)
		if err != nil {
			return err
		}
		return change(ctx, tx, open)
	})
}

// HearsOfCards reports whether the person may hear now that these cards moved: they have that canvas and see one of the
// cards. Hearing of a change they cannot see would tell of hidden work.
func (v viewer) HearsOfCards(ctx context.Context, at canvasAddress, cards []restjobs.CanvasPlace) (bool, error) {
	store, err := v.projectGroupStore()
	if err != nil {
		return false, err
	}
	readers, ok := v.h.manager.(restjobs.ThreadChangeStore)
	if !ok {
		return false, errThreadsUnavailable
	}
	gate := v.canvasGate(at)
	access, stored, err := store.StoredProjectGroups(ctx)
	if err != nil {
		return false, err
	}
	gate, err = gate.open(access, stored)
	if errors.Is(err, restjobs.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	requests, err := readers.ThreadReaders(ctx, restjobs.CanvasRequests(cards))
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(cards, gate.sees(requests)), nil
}

// mayPlace is MayPlace of projectGroupChange, with the access of one moment.
func (v viewer) mayPlace(access restjobs.ProjectAccessState, alias string, known bool, seen []projectGroupView) bool {
	v.access = func() (restjobs.ProjectAccessState, error) { return access, nil }
	_, listed := access.Projects[alias]
	// An agent of one project moves no folder.
	return v.scope == nil && v.CanOpen(alias) && (known || listed || projectGroupOf(seen, alias) != nil)
}

// projectGroupWriter changes projects. It checks nothing: every ID it is given comes from ProjectGroups of the change.
type projectGroupWriter interface {
	Create(ctx context.Context, name, picture string) (string, error)
	Relabel(ctx context.Context, id, name, picture string) error
	Delete(ctx context.Context, id string) error
	PlaceFolder(ctx context.Context, alias, id string, main bool) error
	ChooseMain(ctx context.Context, id, alias string) error
	ForgetFolderCanvas(ctx context.Context, alias string) error
}

// projectGroupChange is one change of projects by a person. Nobody's access and no other project changes until it ends,
// so what the person sees here is what the change is decided and answered with.
type projectGroupChange struct {
	projectGroupWriter
	// ProjectGroups are the projects the person sees, with the changes made so far.
	ProjectGroups func(context.Context) ([]projectGroupView, error)
	// MayPlace reports whether the person may put the folder in a project or take it out of one. known says that the
	// server knows it. Until something is limited every name is open, also one that no folder has. A project the person
	// does not see must then not tell that it holds such a name.
	MayPlace func(alias string, known bool, seen []projectGroupView) bool
}

func (v viewer) changeProjectGroups(ctx context.Context, change func(context.Context, projectGroupChange) error) error {
	store, err := v.projectGroupStore()
	if err != nil {
		return err
	}
	return store.ChangeProjectGroups(ctx, v.caller.ID, func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		access := tx.Access()
		return change(ctx, projectGroupChange{
			projectGroupWriter: tx,
			ProjectGroups: func(ctx context.Context) ([]projectGroupView, error) {
				stored, err := tx.StoredProjectGroups(ctx)
				if err != nil {
					return nil, err
				}
				return v.projectGroups(access, stored), nil
			},
			MayPlace: func(alias string, known bool, seen []projectGroupView) bool {
				return v.mayPlace(access, alias, known, seen)
			},
		})
	})
}

// projectGroupOf is the project of a folder among those the person sees, or nil.
func projectGroupOf(seen []projectGroupView, alias string) *projectGroupView {
	for i := range seen {
		if slices.Contains(seen[i].Folders, alias) {
			return &seen[i]
		}
	}
	return nil
}
