package restapi

import (
	"context"
	"fmt"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const unsupportedNoteWork = "Tickets for these notes cannot use documents or web research yet."

func (h *Handler) webResearchError(ctx context.Context, name string) string {
	if h.refuseInDatabase(ctx, name) == errNotebookNotAvailable {
		return unsupportedNoteWork
	}
	if !h.folders.offersWebResearch(name) {
		return "Web research is not turned on. Ask an admin."
	}
	ready, err := h.claimableFolderNames(ctx)
	if err != nil {
		return "This notebook cannot be reached right now. Try again in a moment."
	}
	if !slices.Contains(ready, name) {
		return "Request is invalid."
	}
	return ""
}

// notebookSourcesError checks the sources a new hand-off names, and returns the plain refusal or "".
// Sources are only for a ready notebook, at most projectsfolder.MaxHandOffSources distinct flat file names.
// The Worker checks each file again on disk before the agent starts.
func (h *Handler) notebookSourcesError(ctx context.Context, request restjobs.Request) string {
	if len(request.Sources) == 0 {
		return ""
	}
	if h.refuseInDatabase(ctx, request.Repository) == errNotebookNotAvailable {
		return unsupportedNoteWork
	}
	notebooks := h.readyNotebookNames(ctx)
	if notebooks == nil {
		return "This notebook can't be reached right now, so its sources can't be checked. Try again in a moment."
	}
	if !slices.Contains(notebooks, request.Repository) {
		return "Sources can only be given to a hand-off on a notebook."
	}
	if !h.folders.takesSources() {
		return "Factory's helper for this notebook is too old to give the agent sources. Update it, or hand off without sources."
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

// The Worker calls that add a file to a notebook's sources folder, one piece at a time, and stop one.
const (
	notebookAddSourceKind   = "add_source"
	notebookAbortSourceKind = "abort_source"
)

// sourceUploadOutdatedMessage is the refusal when the Worker that holds the notebook can't take added files.
const sourceUploadOutdatedMessage = "Factory's helper for this notebook is an older version, so files can't be added from here. Update it, or put the files in the notebook's sources folder."
