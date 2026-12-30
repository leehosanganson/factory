package restapi

import (
	"net/http"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// projectChecksRequestBytes bounds the body of a preset change.
const projectChecksRequestBytes = 512

// ProjectChecksResponse is one project's saved check preset.
type ProjectChecksResponse struct {
	Project string `json:"project"`
	Preset  string `json:"preset"`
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
	}
}

// projectAliasKnown reports whether alias names a project this server offers:
// a configured repository, a connected GitHub project, a link project, or a folder project.
func (h *Handler) projectAliasKnown(alias string) bool {
	if _, ok := h.activeProjectAliases()[alias]; ok {
		return true
	}
	return h.folders != nil && h.folders.hasProject(alias)
}
