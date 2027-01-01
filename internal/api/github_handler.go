package restapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// GitHubProjectView is the browser's view of a connected repository.
type GitHubProjectView struct {
	Alias      string `json:"alias"`
	Repository string `json:"repository"`
	BaseBranch string `json:"base_branch"`
}

// GitHubStatus is all the browser learns about the GitHub connection. It never
// includes the token, only its last four characters.
type GitHubStatus struct {
	Available     bool                `json:"available"`
	Connected     bool                `json:"connected"`
	Login         string              `json:"login"`
	TokenLastFour string              `json:"token_last_four"`
	Projects      []GitHubProjectView `json:"projects"`
}

const githubUnavailableMessage = "Connecting GitHub needs the Controller's setup directory and model key secret."

// githubProject returns a connected project and the token that serves it. It
// is the lookup that job claims will use.
func (h *Handler) githubProject(alias string) (GitHubProject, string, bool) {
	if h.github == nil {
		return GitHubProject{}, "", false
	}
	return h.github.project(alias)
}

// repositoryAllowed reports that the project can take work now. Whether a person may see it is for viewer to say.
func (h *Handler) repositoryAllowed(alias string) bool {
	allowed, _, _ := h.repositoryAdmission(context.Background(), alias)
	return allowed
}

// Use one folder report for both admission and the choice of Thread type.
func (h *Handler) repositoryAdmission(ctx context.Context, alias string) (allowed, folder bool, err error) {
	if _, ok := h.config.RepositoryAliases[alias]; ok {
		return true, false, nil
	}
	if h.folders != nil && !h.folderTaken()(alias) {
		if err := h.refuseInDatabase(ctx, alias); err == errNotebookNotAvailable {
			return true, true, nil
		} else if err != nil {
			return false, true, err
		}
		return h.folders.readyProject(alias), true, nil
	}
	if !h.config.GitHubProjectsRemote {
		return false, false, nil
	}
	if _, ok := h.gitLinks.project(alias); ok {
		return true, false, nil
	}
	_, _, ok := h.githubProject(alias)
	return ok, false, nil
}

func (h *Handler) githubStatus() GitHubStatus {
	status := GitHubStatus{Projects: []GitHubProjectView{}}
	if h.github == nil {
		return status
	}
	connected, login, lastFour, projects := h.github.snapshot()
	status.Available, status.Connected, status.Login, status.TokenLastFour = true, connected, login, lastFour
	for _, project := range projects {
		status.Projects = append(status.Projects, GitHubProjectView{Alias: project.Alias, Repository: project.Repository, BaseBranch: project.BaseBranch})
	}
	return status
}

func (h *Handler) serveGitHub(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	path := r.URL.Path
	switch {
	case path == "/v1/github":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, h.githubStatus())
		case http.MethodDelete:
			h.disconnectGitHub(w)
		default:
			methodNotAllowed(w, "DELETE, GET")
		}
	case path == "/v1/github/token":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		h.connectGitHub(w, r)
	case path == "/v1/github/projects":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		h.addGitHubProject(w, r)
	case strings.HasPrefix(path, "/v1/github/projects/"):
		if r.Method != http.MethodDelete {
			methodNotAllowed(w, http.MethodDelete)
			return
		}
		alias := strings.TrimPrefix(path, "/v1/github/projects/")
		if strings.Contains(alias, "/") {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		h.removeGitHubProject(w, r, alias)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	}
}

func (h *Handler) connectGitHub(w http.ResponseWriter, r *http.Request) {
	if h.github == nil {
		writeError(w, http.StatusServiceUnavailable, "github_unavailable", githubUnavailableMessage)
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 4096) {
		return
	}
	token := strings.TrimSpace(input.Token)
	if !validModelKey(token) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Paste the token GitHub gave you. It should have no spaces.")
		return
	}
	login, identity, err := h.github.fetchAccount(r.Context(), token)
	if err != nil {
		writeGitHubFailure(w, err)
		return
	}
	// A token error describes the token that was replaced, so the next intake check decides again.
	if store, ok := h.manager.(intakeStore); ok {
		if err := store.ClearIntakeTokenErrors(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "github_save_failed", "Factory could not save the GitHub connection.")
			return
		}
	}
	h.github.mu.Lock()
	err = h.github.saveTokenLocked(token, login, identity, h.now().UTC())
	h.github.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "github_save_failed", "Factory could not save the GitHub connection.")
		return
	}
	writeJSON(w, http.StatusOK, h.githubStatus())
}

func (h *Handler) disconnectGitHub(w http.ResponseWriter) {
	if h.github == nil {
		writeError(w, http.StatusServiceUnavailable, "github_unavailable", githubUnavailableMessage)
		return
	}
	_, _, _, projects := h.github.snapshot()
	if err := h.github.forgetToken(); err != nil {
		writeError(w, http.StatusInternalServerError, "github_save_failed", "Factory could not forget the GitHub connection.")
		return
	}
	aliases := make([]string, 0, len(projects))
	for _, project := range projects {
		aliases = append(aliases, project.Alias)
	}
	h.cancelQueuedProjectJobs(aliases)
	writeJSON(w, http.StatusOK, h.githubStatus())
}

func (h *Handler) addGitHubProject(w http.ResponseWriter, r *http.Request) {
	if h.github == nil {
		writeError(w, http.StatusServiceUnavailable, "github_unavailable", githubUnavailableMessage)
		return
	}
	var input struct {
		Repository string `json:"repository"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 4096) {
		return
	}
	repository, ok := normalizeGitHubRepository(input.Repository)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "Enter the repository as owner/repo, such as octo-org/widgets.")
		return
	}
	token, connected := h.github.currentToken()
	if !connected {
		writeError(w, http.StatusConflict, "github_not_connected", "Connect GitHub before adding a repository.")
		return
	}
	repo, err := h.github.checkRepository(r.Context(), token, repository)
	if err != nil {
		writeGitHubFailure(w, err)
		return
	}
	h.projectAddMu.Lock()
	_, _, _, projects := h.github.snapshot()
	var project GitHubProject
	taken, err := h.namesForNewProject(r.Context())
	if err == nil {
		project, err = h.github.addProject(token, repo.FullName, repo.DefaultBranch, h.now().UTC(), taken, func(alias string) error {
			if err := h.closeNewProjectName(r.Context())(alias); err != nil {
				return err
			}
			return h.syncGitHubConnections(r.Context(), append(projects, GitHubProject{Alias: alias, Repository: repo.FullName}))
		})
	}
	h.projectAddMu.Unlock()
	if err != nil {
		writeGitHubFailure(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, GitHubProjectView{Alias: project.Alias, Repository: project.Repository, BaseBranch: project.BaseBranch})
}

// While a project is connected its registry entry already protects its name.
// Read the ticket reservations at startup and before removing that entry,
// under projectAddMu so an import cannot slip between the two operations.
func (h *Handler) reserveGitHubNames(ctx context.Context) error {
	store := h.issueStore()
	if store == nil {
		return nil
	}
	projects, err := store.GitHubTicketProjects(ctx)
	if err != nil {
		return err
	}
	h.github.mu.Lock()
	h.github.reserved = projects
	h.github.mu.Unlock()
	return nil
}

func (h *Handler) removeGitHubProject(w http.ResponseWriter, r *http.Request, alias string) {
	if h.github == nil {
		writeError(w, http.StatusServiceUnavailable, "github_unavailable", githubUnavailableMessage)
		return
	}
	h.projectAddMu.Lock()
	defer h.projectAddMu.Unlock()
	if _, _, _, projects := h.github.snapshot(); slices.ContainsFunc(projects, func(project GitHubProject) bool { return project.Alias == alias }) {
		if err := h.reserveGitHubNames(r.Context()); err != nil {
			h.writeManagerError(w, errProjectsUnavailable)
			return
		}
		if err := h.closeProjectName(r.Context(), alias); err != nil {
			h.writeManagerError(w, errProjectsUnavailable)
			return
		}
	}
	removed, err := h.github.removeProject(alias)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "github_save_failed", "Factory could not remove that repository.")
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	h.cancelQueuedProjectJobs([]string{alias})
	_, _, _, projects := h.github.snapshot()
	if err := h.syncGitHubConnections(r.Context(), projects); err != nil {
		h.writeManagerError(w, errProjectsUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, h.githubStatus())
}

func writeGitHubFailure(w http.ResponseWriter, err error) {
	var failure githubFailure
	if errors.As(err, &failure) {
		writeError(w, failure.status, failure.code, failure.message)
		return
	}
	writeError(w, http.StatusInternalServerError, "github_save_failed", "Factory could not save the GitHub connection.")
}

// cancelQueuedProjectJobs cancels queued jobs for projects whose GitHub
// connection is gone, because no Worker can serve them now. Running jobs are
// left alone. The manager records its own fixed "Job canceled before start"
// event. A failure is logged generically and leaves the job queued.
func (h *Handler) cancelQueuedProjectJobs(aliases []string) {
	if h.manager == nil || len(aliases) == 0 {
		return
	}
	names := make(map[string]struct{}, len(aliases))
	for _, alias := range aliases {
		names[alias] = struct{}{}
	}
	jobs, err := h.manager.UnfinishedJobs(context.Background())
	if err != nil {
		log.Print("GitHub project jobs could not be listed for cancellation")
		return
	}
	for _, job := range jobs {
		if _, ok := names[job.Request.Repository]; !ok || job.Status != restjobs.StatusQueued {
			continue
		}
		if _, err := h.manager.Cancel(job.ID); err != nil {
			log.Print("a queued GitHub project job could not be canceled")
		}
	}
}
