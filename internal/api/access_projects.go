package restapi

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Access gate for projects, folders, goals and project canvases.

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
