package restapi

import (
	"context"
	"fmt"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const webResearchOff = "Web research is not turned on. Ask an admin."

func (h *Handler) webResearchError(ctx context.Context, name string) string {
	if h.refuseInDatabase(ctx, name) == errNotebookNotAvailable {
		if !h.noteResearchOffered(name) {
			return webResearchOff
		}
		return ""
	}
	if !h.folders.offersWebResearch(name) {
		return webResearchOff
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
// Sources are only for a ready notebook or for notes in the database, at most projectsfolder.MaxHandOffSources distinct flat file names.
// The Worker checks each file again before the agent starts.
func (h *Handler) notebookSourcesError(ctx context.Context, request restjobs.Request) string {
	if len(request.Sources) == 0 {
		return ""
	}
	if h.refuseInDatabase(ctx, request.Repository) == errNotebookNotAvailable {
		if message := sourceNamesError(request.Sources); message != "" {
			return message
		}
		return h.storedSourcesError(ctx, request)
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
	return sourceNamesError(request.Sources)
}

// storedSourcesError checks the documents of notes in the database. A ticket waits for a Worker that can use them.
func (h *Handler) storedSourcesError(ctx context.Context, request restjobs.Request) string {
	files, err := h.notes.ReadyNoteFiles(ctx, request.Repository)
	if err != nil || h.config.FileStore == nil {
		return "The documents cannot be checked right now. Try again in a moment."
	}
	for _, source := range request.Sources {
		if !slices.ContainsFunc(files, func(f restjobs.NoteFile) bool { return f.Kind == restjobs.NoteSource && f.Name == source }) {
			return "A document is no longer there. Open the ticket form again and choose your documents."
		}
	}
	return ""
}

func sourceNamesError(sources []string) string {
	if len(sources) > projectsfolder.MaxHandOffSources {
		return fmt.Sprintf("Choose at most %d sources.", projectsfolder.MaxHandOffSources)
	}
	seen := map[string]bool{}
	for _, source := range sources {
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
