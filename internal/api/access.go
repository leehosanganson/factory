package restapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// This file and the access_*.go files named in access_guard_test.go are the one place that decides what a person
// may open. A handler reads through a viewer and changes tickets through the narrow writers in access_tickets.go.
// The guard test refuses other ways in.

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
