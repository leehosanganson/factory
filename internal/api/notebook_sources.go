package restapi

import (
	"fmt"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// notebookSourcesError checks the sources a new hand-off names, and returns the plain refusal or "".
// Sources are only for a ready notebook, at most projectsfolder.MaxHandOffSources distinct flat file names.
// The Worker checks each file again on disk before the agent starts.
func (h *Handler) notebookSourcesError(request restjobs.Request) string {
	if len(request.Sources) == 0 {
		return ""
	}
	notebooks := h.readyNotebookNames()
	if notebooks == nil {
		return "This notebook can't be reached right now, so its sources can't be checked. Try again in a moment."
	}
	if !slices.Contains(notebooks, request.Repository) {
		return "Sources can only be given to a hand-off on a notebook."
	}
	if !h.folders.takesSources() {
		return "The Worker for this notebook is too old to give the agent sources. Update the Worker, or hand off without sources."
	}
	if len(request.Sources) > projectsfolder.MaxHandOffSources {
		return fmt.Sprintf("Choose at most %d sources.", projectsfolder.MaxHandOffSources)
	}
	seen := map[string]bool{}
	for _, source := range request.Sources {
		if !projectsfolder.ValidSourceName(source) || seen[source] {
			return projectsfolder.ErrBadSourceName.Error()
		}
		seen[source] = true
	}
	return ""
}
