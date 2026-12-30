package restapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (h *Handler) webResearchError(ctx context.Context, name string) string {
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

// addSource passes one piece of a file the person adds to the notebook's sources folder to the Worker, or
// stops that file. The piece is checked here so a bad one never reaches the Worker; the Worker checks
// the name, the kind, the size and the folder again as it writes.
func (h *Handler) addSource(w http.ResponseWriter, r *http.Request, name string) {
	var input struct {
		Upload string `json:"upload"`
		File   string `json:"file"`
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
		Done   bool   `json:"done"`
		Abort  bool   `json:"abort"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	if !projectsfolder.ValidSourceUploadID(input.Upload) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if input.Abort {
		if input.File != "" || input.Offset != 0 || input.Data != nil || input.Done {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		h.notebookCall(w, r, http.StatusOK, notebookAbortSourceKind, name, map[string]string{"upload": input.Upload})
		return
	}
	if problem := projectsfolder.SourceNameProblem(input.File); problem != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", problem)
		return
	}
	if input.Offset < 0 || len(input.Data) > projectsfolder.MaxSourceChunkBytes || len(input.Data) == 0 && !input.Done {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if input.Offset > projectsfolder.MaxSourceBytes-int64(len(input.Data)) {
		writeError(w, http.StatusRequestEntityTooLarge, "source_too_large", projectsfolder.ErrSourceUploadTooLarge.Error())
		return
	}
	args := map[string]any{"upload": input.Upload, "file": input.File, "offset": input.Offset, "data": input.Data, "done": input.Done}
	h.notebookCall(w, r, http.StatusOK, notebookAddSourceKind, name, args)
}
