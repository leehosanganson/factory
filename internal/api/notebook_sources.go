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
	inDB, err := h.isDatabaseNotebook(ctx, name)
	if err != nil {
		return "This notebook cannot be reached right now. Try again in a moment."
	}
	if !inDB {
		return "Request is invalid."
	}
	if !h.noteResearchOffered(name) {
		return webResearchOff
	}
	return ""
}

// notebookSourcesError checks the sources a new hand-off names, and returns the plain refusal or "".
// Sources are only for notes in the database, at most projectsfolder.MaxHandOffSources distinct flat file names.
func (h *Handler) notebookSourcesError(ctx context.Context, request restjobs.Request) string {
	if len(request.Sources) == 0 {
		return ""
	}
	inDB, err := h.isDatabaseNotebook(ctx, request.Repository)
	if err != nil {
		return "This notebook can't be reached right now, so its sources can't be checked. Try again in a moment."
	}
	if !inDB {
		return "Sources can only be given to a hand-off on a notebook."
	}
	if message := sourceNamesError(request.Sources); message != "" {
		return message
	}
	return h.storedSourcesError(ctx, request)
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
