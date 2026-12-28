package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// notebookPages reads and writes one notebook page. It is the API's only way to the page text: the
// page routes go through it, and the Worker's folder.SavePage stays the only writer of the file.
// Answers are the Worker's JSON data, which the routes send as they are. A page that changed since
// baseHash is refused with an error that matches projectsfolder.ErrPageChanged.
type notebookPages interface {
	Read(ctx context.Context, notebook, pagePath string) (json.RawMessage, error)
	Save(ctx context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error)
	Restore(ctx context.Context, notebook, pagePath, version, baseHash, credits string) (json.RawMessage, error)
}

// notebookBackend is the place that keeps notebooks, and the API's only way to what is in them. The calls that do not
// read or save one page share callNotebook: kind and args are those of the Worker's runNotebookCall, and the answer has
// its JSON. callNotebook refuses with a *notebookCallError only: callers take any other error for ctx's, and then send no
// response.
//
// A call of kind create or search_pages names no notebook. It makes one, or asks many.
type notebookBackend interface {
	notebookPages
	callNotebook(ctx context.Context, kind, notebook string, args any) (json.RawMessage, error)
}

// workerPages is the notebookBackend of notebooks in a Worker's folder. Each call goes through the queue in h.notebooks.
type workerPages struct{ h *Handler }

func (p workerPages) Read(ctx context.Context, notebook, pagePath string) (json.RawMessage, error) {
	return p.callNotebook(ctx, "read_page", notebook, map[string]string{"path": pagePath})
}

func (p workerPages) Save(ctx context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error) {
	return p.callNotebook(ctx, "save_page", notebook, map[string]string{"path": pagePath, "content": content, "base_hash": baseHash, "credits": credits})
}

func (p workerPages) Restore(ctx context.Context, notebook, pagePath, version, baseHash, credits string) (json.RawMessage, error) {
	return p.callNotebook(ctx, "restore_page", notebook, map[string]string{"path": pagePath, "version": version, "base_hash": baseHash, "credits": credits})
}

// notebookCallError is a notebook call that got no data. code is the Worker's failure code, empty
// when no Worker answered. respond writes the response the refusal gets.
type notebookCallError struct {
	code    string
	respond func(http.ResponseWriter)
	// data is what the Worker says besides the code.
	data json.RawMessage
}

func (e *notebookCallError) Error() string {
	if e.code == "" {
		return "notebook call refused"
	}
	return "notebook call refused: " + e.code
}

func (e *notebookCallError) Is(target error) bool {
	return target == projectsfolder.ErrPageChanged && e.code == "page_changed"
}

// writePageAnswer sends a page call's answer: the data as it is, or the refusal. When the request
// ended first, nothing is written.
func writePageAnswer(w http.ResponseWriter, data json.RawMessage, err error) {
	var refusal *notebookCallError
	switch {
	case errors.As(err, &refusal):
		refusal.respond(w)
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
	case errors.Is(err, projectsfolder.ErrPageChanged):
		writeError(w, http.StatusConflict, "page_changed", projectsfolder.ErrPageChanged.Error())
	case errors.Is(err, projectsfolder.ErrPageNotFound):
		writeError(w, http.StatusNotFound, "not_found", projectsfolder.ErrPageNotFound.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
	default:
		writeNotebookAnswer(w, data)
	}
}
