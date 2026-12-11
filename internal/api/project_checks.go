package restapi

import (
	"net/http"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// projectChecksRequestBytes bounds the body of a preset change.
const projectChecksRequestBytes = 512

// ProjectChecksResponse is one project's saved check preset.
type ProjectChecksResponse struct {
	Project string `json:"project"`
	Preset  string `json:"preset"`
}

func isProjectChecksPath(path string) bool {
	return strings.HasPrefix(path, "/v1/projects/")
}

// projectChecksAlias returns the project alias in /v1/projects/{alias}/checks.
func projectChecksAlias(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/v1/projects/")
	if !ok {
		return "", false
	}
	alias, ok := strings.CutSuffix(rest, "/checks")
	if !ok || alias == "" || strings.Contains(alias, "/") {
		return "", false
	}
	return alias, true
}

// projectChecksRoute reports whether the path and method exist for a project's check preset.
func projectChecksRoute(path, method string) bool {
	_, ok := projectChecksAlias(path)
	return ok && (method == http.MethodGet || method == http.MethodPut)
}

// serveProjectChecks reads or saves a project's check preset. Only the dashboard
// operator reaches it, the same as other project settings.
func (h *Handler) serveProjectChecks(w http.ResponseWriter, r *http.Request, alias string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	store, ok := h.manager.(restjobs.ProjectCheckPresetStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "project_checks_unavailable", "Project check settings are not available on this server.")
		return
	}
	if !h.projectAliasKnown(alias) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	switch r.Method {
	case http.MethodGet:
		preset, err := store.ProjectCheckPreset(alias)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ProjectChecksResponse{Project: alias, Preset: preset})
	case http.MethodPut:
		var input struct {
			Preset string `json:"preset"`
		}
		if !decodeRemoteWorkerJSON(w, r, &input, projectChecksRequestBytes) {
			return
		}
		if !restjobs.ValidProjectChecksPreset(input.Preset) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Choose automatic, website, or none.")
			return
		}
		if err := store.SetProjectCheckPreset(alias, input.Preset); err != nil {
			h.writeManagerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ProjectChecksResponse{Project: alias, Preset: input.Preset})
	default:
		methodNotAllowed(w, "GET, PUT")
	}
}

// projectAliasKnown reports whether alias names a project this server offers:
// a configured repository, a connected GitHub project, a link project, or a folder project.
func (h *Handler) projectAliasKnown(alias string) bool {
	if _, ok := h.takenProjectAliases()[alias]; ok {
		return true
	}
	return h.folders != nil && h.folders.hasProject(alias)
}
