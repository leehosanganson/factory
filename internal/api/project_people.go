package restapi

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// projectPeopleRequestBytes bounds the body of a change to who may open a project.
const projectPeopleRequestBytes = 64 << 10

// Why this server does not offer to limit a project.
const (
	limitNeedsStorage = "storage"
	limitNeedsWorker  = "no_worker"
	limitNeedsSandbox = "no_sandbox"
	limitNeedsNames   = "names_unknown"
)

var limitRefusals = map[string]string{
	limitNeedsStorage: "Choosing who can open a project needs PostgreSQL storage.",
	limitNeedsWorker:  "Choosing who can open a project needs Factory's helper to be connected.",
	limitNeedsSandbox: "Choosing who can open a project needs every Factory helper to use the sandbox.",
	limitNeedsNames:   "Factory does not know every project yet. Try again when Factory's helper has sent its list of projects.",
}

// ProjectPeopleResponse is who may open every project and notebook this server knows.
type ProjectPeopleResponse struct {
	Projects []ProjectPeopleView   `json:"projects"`
	People   []ProjectPersonView   `json:"people"`
	Limiting ProjectLimitingStatus `json:"limiting"`
}

// ProjectPeopleView is who may open one project. An administrator always may, and is not among the members.
type ProjectPeopleView struct {
	Project  string `json:"project"`
	Notebook bool   `json:"notebook,omitempty"`
	Title    string `json:"title,omitempty"`
	Limited  bool   `json:"limited"`
	// Members are the IDs of the people let in while the project is limited.
	Members  []string `json:"members"`
	Revision int64    `json:"revision"`
}

// ProjectPersonView is someone who can be let in. Off is set for a member whose account is switched off or gone.
type ProjectPersonView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Admin bool   `json:"admin,omitempty"`
	Off   bool   `json:"off,omitempty"`
}

// ProjectLimitingStatus is whether a project can be limited now, and the reason when it cannot.
type ProjectLimitingStatus struct {
	Offered bool   `json:"offered"`
	Reason  string `json:"reason,omitempty"`
}

// knownProject is a project or notebook this server knows, also one that is offline or disconnected now.
type knownProject struct {
	alias, title string
	notebook     bool
	updatedAt    time.Time
}

// knownProjects lists every project this server knows by name. complete is false when a source of names could not be
// read, so some may be missing.
func (h *Handler) knownProjects() (projects []knownProject, complete bool) {
	for _, alias := range h.connectedAliases() {
		projects = append(projects, knownProject{alias: alias})
	}
	folders, complete := h.folders.known(h.folderWorkers())
	kept, err := h.databaseNotebooks(context.Background())
	folders, complete = append(kept, folders...), complete && err == nil
	for _, folder := range folders {
		if !slices.ContainsFunc(projects, func(known knownProject) bool { return known.alias == folder.Name }) {
			projects = append(projects, knownProject{alias: folder.Name, title: folder.Title, updatedAt: folder.UpdatedAt, notebook: folder.Kind == projectsfolder.NotebookKind})
		}
	}
	return projects, complete
}

// limiting reports whether a project can be limited. Runs of a limited project need the sandbox, so every connected
// Worker has to use it. The first limit also needs every name, because it closes the projects it does not know.
func (h *Handler) limiting(access restjobs.ProjectAccessState, complete bool) ProjectLimitingStatus {
	reason := ""
	switch connected, sandboxed := h.workerSandboxes(); {
	case !h.limitsProjects():
		reason = limitNeedsStorage
	case h.config.HelperInProcess:
		reason = limitNeedsSandbox
	case connected == 0:
		reason = limitNeedsWorker
	case sandboxed < connected:
		reason = limitNeedsSandbox
	case access.AllOpen && !complete:
		reason = limitNeedsNames
	}
	return ProjectLimitingStatus{Offered: reason == "", Reason: reason}
}

// limitsProjects reports whether the store keeps who may open a project. The memory store does not.
func (h *Handler) limitsProjects() bool {
	_, local := h.manager.(*restjobs.LocalManager)
	_, ok := h.manager.(restjobs.ProjectAccessStore)
	return ok && !local
}

// projectPeople is what an administrator sees, as of one read of the access.
func (h *Handler) projectPeople(access restjobs.ProjectAccessState) ProjectPeopleResponse {
	known, complete := h.knownProjects()
	for alias, entry := range access.Projects {
		// A folder that no Worker told about since this server started. Its members can still be taken out.
		if entry.Limited && len(entry.Members) > 0 && !slices.ContainsFunc(known, func(project knownProject) bool { return project.alias == alias }) {
			known = append(known, knownProject{alias: alias})
		}
	}
	response := ProjectPeopleResponse{Projects: []ProjectPeopleView{}, People: []ProjectPersonView{}, Limiting: h.limiting(access, complete)}
	members := map[string]bool{}
	for _, project := range known {
		view := projectPeopleView(project, access)
		for _, member := range view.Members {
			members[member] = true
		}
		response.Projects = append(response.Projects, view)
	}
	slices.SortFunc(response.Projects, func(a, b ProjectPeopleView) int { return cmp.Compare(a.Project, b.Project) })
	for _, person := range h.people() {
		if !person.Enabled || person.Role != "submitter" && person.Role != "operator" {
			continue
		}
		delete(members, person.ID)
		response.People = append(response.People, ProjectPersonView{ID: person.ID, Name: h.PersonName(person.ID), Admin: h.isAdmin(person.ID)})
	}
	for id := range members {
		response.People = append(response.People, ProjectPersonView{ID: id, Name: h.PersonName(id), Off: true})
	}
	slices.SortFunc(response.People, func(a, b ProjectPersonView) int {
		if a.Admin != b.Admin {
			if a.Admin {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return response
}

func projectPeopleView(project knownProject, access restjobs.ProjectAccessState) ProjectPeopleView {
	entry := access.Projects[project.alias]
	return ProjectPeopleView{
		Project: project.alias, Notebook: project.notebook, Title: project.title,
		Limited: access.Limited(project.alias), Members: append([]string{}, entry.Members...), Revision: entry.Revision,
	}
}

func (h *Handler) listProjectPeople(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	access, err := h.accessReader()()
	if err != nil {
		h.writeManagerError(w, errProjectsUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, h.projectPeople(access))
}

// setProjectPeople changes who may open one project. Opening a project and taking a member out always work.
func (h *Handler) setProjectPeople(w http.ResponseWriter, r *http.Request, alias, admin string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	var input struct {
		Limited  *bool    `json:"limited"`
		Members  []string `json:"members"`
		Revision *int64   `json:"revision"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, projectPeopleRequestBytes) {
		return
	}
	if input.Limited == nil || input.Revision == nil || *input.Revision < 0 || !*input.Limited && len(input.Members) > 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	// No project is added or removed between reading the names and saving the first limit.
	h.projectAddMu.Lock()
	defer h.projectAddMu.Unlock()
	access, err := h.accessReader()()
	if err != nil {
		h.writeManagerError(w, errProjectsUnavailable)
		return
	}
	now := h.projectPeople(access)
	at := slices.IndexFunc(now.Projects, func(project ProjectPeopleView) bool { return project.Project == alias })
	if at < 0 {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	project := now.Projects[at]
	if project.Revision != *input.Revision {
		h.writeManagerError(w, restjobs.ErrProjectAccessConflict)
		return
	}
	change := restjobs.ProjectAccessChange{Alias: alias, Limited: *input.Limited, Revision: *input.Revision, ChangedBy: admin}
	adds := !project.Limited
	for _, member := range input.Members {
		if h.isAdmin(member) {
			continue // Always let in, and never stored.
		}
		if !slices.Contains(project.Members, member) {
			if _, enabled := h.enabledPerson(member); !enabled {
				writeError(w, http.StatusBadRequest, "unknown_person", "Choose people who have an account.")
				return
			}
			adds = true
		}
		change.Members = append(change.Members, member)
	}
	if change.Limited && adds && !now.Limiting.Offered {
		writeError(w, http.StatusConflict, "limiting_unavailable", limitRefusals[now.Limiting.Reason])
		return
	}
	if !change.Limited && access.AllOpen {
		writeJSON(w, http.StatusOK, project) // Every project is open already.
		return
	}
	known, _ := h.knownProjects()
	for _, other := range known {
		change.KnownAliases = append(change.KnownAliases, other.alias)
	}
	store, ok := h.manager.(restjobs.ProjectAccessStore)
	if !ok {
		h.writeManagerError(w, errProjectsUnavailable)
		return
	}
	saved, err := store.SetProjectAccess(r.Context(), change)
	if errors.Is(err, restjobs.ErrProjectAccessConflict) || errors.Is(err, restjobs.ErrInvalidInput) {
		h.writeManagerError(w, err)
		return
	}
	if err != nil {
		h.writeManagerError(w, errProjectsUnavailable)
		return
	}
	project.Limited, project.Members, project.Revision = saved.Limited, append([]string{}, saved.Members...), saved.Revision
	writeJSON(w, http.StatusOK, project)
}

// closeProjectName forgets who could open a project, before its name is free or taken again. While it fails the project
// stays as it is, so a name is never left open to the people of another project.
func (h *Handler) closeProjectName(ctx context.Context, alias string) error {
	store, ok := h.manager.(restjobs.ProjectAccessStore)
	if !ok {
		return nil
	}
	return store.RemoveProjectAccess(ctx, alias, h.config.DashboardOperatorID)
}

var errNewProjectNames = githubFailure{status: http.StatusServiceUnavailable, code: "projects_unavailable", message: "Projects are unavailable. Try again."}

// closeNewProjectName is closeProjectName for a project that is being added, and its error says what failed.
func (h *Handler) closeNewProjectName(ctx context.Context) func(alias string) error {
	return func(alias string) error {
		if err := h.closeProjectName(ctx, alias); err != nil {
			return errNewProjectNames
		}
		return nil
	}
}
