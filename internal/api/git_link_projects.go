package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
)

const (
	maxGitLinkProjects    = 20
	maxGitLinkFileBytes   = 64 << 10
	gitLinkUnavailableMsg = "Projects from a link need Factory's Docker Compose setup."
	gitLinkRequestBytes   = 4096
)

// GitLinkProject is a public repository the operator added from an https link.
// Work on it comes back as a download, because there is no GitHub publication.
type GitLinkProject struct {
	Alias   string    `json:"alias"`
	URL     string    `json:"url"`
	AddedAt time.Time `json:"added_at"`
}

type gitLinkProjectsFile struct {
	Version  int              `json:"version"`
	Projects []GitLinkProject `json:"projects"`
}

// gitLinks is the registry of public-link projects, kept beside the GitHub
// projects file. It holds no credential.
type gitLinks struct {
	mu       sync.RWMutex
	path     string
	projects []GitLinkProject
}

func newGitLinks(path string) (*gitLinks, error) {
	g := &gitLinks{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return nil, errors.New("Git link projects unavailable")
	}
	var file gitLinkProjectsFile
	if len(data) > maxGitLinkFileBytes || json.Unmarshal(data, &file) != nil || file.Version != 1 || len(file.Projects) > maxGitLinkProjects {
		return nil, errors.New("invalid Git link projects file")
	}
	aliases := map[string]struct{}{"local": {}}
	urls := map[string]struct{}{}
	for _, project := range file.Projects {
		normalized, ok := restprovider.NormalizeGitLinkURL(project.URL)
		if !ok || normalized != project.URL || !githubAliasPattern.MatchString(project.Alias) {
			return nil, errors.New("invalid Git link projects file: project " + project.Alias + " is not usable")
		}
		if _, seen := aliases[project.Alias]; seen {
			return nil, errors.New("invalid Git link projects file: alias " + project.Alias + " is not usable")
		}
		if _, seen := urls[gitLinkKey(normalized)]; seen {
			return nil, errors.New("invalid Git link projects file: a link is listed twice")
		}
		aliases[project.Alias] = struct{}{}
		urls[gitLinkKey(normalized)] = struct{}{}
	}
	g.projects = file.Projects
	return g, nil
}

// gitLinkKey identifies a repository whether its link ends in .git or not.
func gitLinkKey(normalized string) string {
	return strings.TrimSuffix(normalized, ".git")
}

// aliases lists the aliases this registry holds.
func (g *gitLinks) aliases() []string {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	names := make([]string, 0, len(g.projects))
	for _, project := range g.projects {
		names = append(names, project.Alias)
	}
	return names
}

// project returns the project with alias. A nil registry has none.
func (g *gitLinks) project(alias string) (GitLinkProject, bool) {
	if g == nil {
		return GitLinkProject{}, false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, project := range g.projects {
		if project.Alias == alias {
			return project, true
		}
	}
	return GitLinkProject{}, false
}

func (g *gitLinks) list() []GitLinkProject {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return append([]GitLinkProject{}, g.projects...)
}

// add records a normalized link. taken holds aliases that another project or
// the local project already uses, and the new alias avoids all of them. closeName runs
// before the project is there, and an error from it adds nothing.
func (g *gitLinks) add(link string, taken map[string]struct{}, now time.Time, closeName func(alias string) error) (GitLinkProject, error) {
	normalized, ok := restprovider.NormalizeGitLinkURL(link)
	if !ok {
		return GitLinkProject{}, githubFailure{status: http.StatusBadRequest, code: "invalid_request", message: "Paste a public https link to a repository, such as https://gitlab.com/group/project."}
	}
	name := restprovider.GitLinkName(normalized)
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, project := range g.projects {
		if gitLinkKey(project.URL) == gitLinkKey(normalized) {
			return GitLinkProject{}, githubFailure{status: http.StatusConflict, code: "project_exists", message: "That link is already added as " + project.Alias + "."}
		}
	}
	if len(g.projects) >= maxGitLinkProjects {
		return GitLinkProject{}, githubFailure{status: http.StatusConflict, code: "project_limit", message: fmt.Sprintf("Factory can add up to %d links.", maxGitLinkProjects)}
	}
	project := GitLinkProject{Alias: g.uniqueAliasLocked(name, taken), URL: normalized, AddedAt: now}
	if err := closeName(project.Alias); err != nil {
		return GitLinkProject{}, err
	}
	g.projects = append(g.projects, project)
	if err := g.saveLocked(); err != nil {
		g.projects = g.projects[:len(g.projects)-1]
		return GitLinkProject{}, err
	}
	return project, nil
}

// uniqueAliasLocked derives an alias from the repository name and adds -2, -3,
// and so on until it avoids every taken name and every project.
func (g *gitLinks) uniqueAliasLocked(name string, taken map[string]struct{}) string {
	base := deriveGitHubAlias(name)
	inUse := func(alias string) bool {
		if _, ok := taken[alias]; ok {
			return true
		}
		for _, project := range g.projects {
			if project.Alias == alias {
				return true
			}
		}
		return false
	}
	candidate := base
	for n := 2; inUse(candidate); n++ {
		suffix := fmt.Sprintf("-%d", n)
		trimmed := base
		if limit := 39 - len(suffix); len(trimmed) > limit {
			trimmed = strings.TrimRight(trimmed[:limit], "-")
		}
		candidate = trimmed + suffix
	}
	return candidate
}

func (g *gitLinks) remove(alias string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, project := range g.projects {
		if project.Alias != alias {
			continue
		}
		previous := g.projects
		g.projects = append(append([]GitLinkProject{}, g.projects[:i]...), g.projects[i+1:]...)
		if err := g.saveLocked(); err != nil {
			g.projects = previous
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (g *gitLinks) saveLocked() error {
	projects := g.projects
	if projects == nil {
		projects = []GitLinkProject{}
	}
	data, err := json.Marshal(gitLinkProjectsFile{Version: 1, Projects: projects})
	if err != nil {
		return err
	}
	return writePrivateFile(g.path, data)
}

// GitLinkStatus is what the browser learns about link projects.
type GitLinkStatus struct {
	Available bool             `json:"available"`
	Projects  []GitLinkProject `json:"projects"`
}

// gitLinkOffered reports whether link projects can run: the registry exists and
// a remote Worker serves them.
func (h *Handler) gitLinkOffered() bool {
	return h.gitLinks != nil && h.config.GitHubProjectsRemote
}

// activeProjectAliases lists names held by configured and connected projects.
func (h *Handler) activeProjectAliases() map[string]struct{} {
	taken := map[string]struct{}{"local": {}}
	for _, alias := range h.connectedAliases() {
		taken[alias] = struct{}{}
	}
	return taken
}

// namesForNewProject also holds the notebooks of the database. Runs are routed by project name, so a repository with the
// name of a notebook would send its tickets there.
func (h *Handler) namesForNewProject(ctx context.Context) (map[string]struct{}, error) {
	taken := h.takenProjectAliases()
	if h.notes == nil {
		return taken, nil
	}
	homes, err := notebookHomes(ctx, h.notes)
	if err != nil {
		return nil, errNewProjectNames
	}
	for _, home := range homes {
		taken[home.Notebook] = struct{}{}
	}
	return taken, nil
}

func (h *Handler) takenProjectAliases() map[string]struct{} {
	taken := h.activeProjectAliases()
	if h.github != nil {
		h.github.mu.RLock()
		for alias := range h.github.reserved {
			taken[alias] = struct{}{}
		}
		h.github.mu.RUnlock()
	}
	return taken
}

// connectedAliases lists the configured repositories and every GitHub and link project, also while GitHub is disconnected.
func (h *Handler) connectedAliases() []string {
	var aliases []string
	for alias := range h.config.RepositoryAliases {
		aliases = append(aliases, alias)
	}
	if h.github != nil {
		_, _, _, projects := h.github.snapshot()
		for _, project := range projects {
			aliases = append(aliases, project.Alias)
		}
	}
	return append(aliases, h.gitLinks.aliases()...)
}

func (h *Handler) serveGitLinks(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	path := r.URL.Path
	switch {
	case path == "/v1/git/projects" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, h.gitLinkStatus())
	case path == "/v1/git/projects" && r.Method == http.MethodPost:
		h.addGitLinkProject(w, r)
	case path == "/v1/git/projects":
		methodNotAllowed(w, "GET, POST")
	case strings.HasPrefix(path, "/v1/git/projects/") && r.Method == http.MethodDelete:
		alias := strings.TrimPrefix(path, "/v1/git/projects/")
		if strings.Contains(alias, "/") {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		h.removeGitLinkProject(w, r, alias)
	case strings.HasPrefix(path, "/v1/git/projects/"):
		methodNotAllowed(w, http.MethodDelete)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	}
}

func writeGitLinkFailure(w http.ResponseWriter, err error) {
	var failure githubFailure
	if errors.As(err, &failure) {
		writeError(w, failure.status, failure.code, failure.message)
		return
	}
	writeError(w, http.StatusInternalServerError, "git_links_save_failed", "Factory could not save that link.")
}

func (h *Handler) gitLinkStatus() GitLinkStatus {
	status := GitLinkStatus{Projects: []GitLinkProject{}}
	if !h.gitLinkOffered() {
		return status
	}
	status.Available = true
	status.Projects = h.gitLinks.list()
	return status
}

func (h *Handler) addGitLinkProject(w http.ResponseWriter, r *http.Request) {
	if !h.gitLinkOffered() {
		writeError(w, http.StatusServiceUnavailable, "git_links_unavailable", gitLinkUnavailableMsg)
		return
	}
	var input struct {
		URL string `json:"url"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, gitLinkRequestBytes) {
		return
	}
	h.projectAddMu.Lock()
	var project GitLinkProject
	taken, err := h.namesForNewProject(r.Context())
	if err == nil {
		project, err = h.gitLinks.add(input.URL, taken, h.now().UTC(), h.closeNewProjectName(r.Context()))
	}
	h.projectAddMu.Unlock()
	if err != nil {
		writeGitLinkFailure(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

func (h *Handler) removeGitLinkProject(w http.ResponseWriter, r *http.Request, alias string) {
	if !h.gitLinkOffered() {
		writeError(w, http.StatusServiceUnavailable, "git_links_unavailable", gitLinkUnavailableMsg)
		return
	}
	h.projectAddMu.Lock()
	defer h.projectAddMu.Unlock()
	if _, ok := h.gitLinks.project(alias); ok {
		if err := h.closeProjectName(r.Context(), alias); err != nil {
			h.writeManagerError(w, errProjectsUnavailable)
			return
		}
	}
	removed, err := h.gitLinks.remove(alias)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "git_links_save_failed", "Factory could not remove that link.")
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	h.cancelQueuedProjectJobs([]string{alias})
	writeJSON(w, http.StatusOK, h.gitLinkStatus())
}
