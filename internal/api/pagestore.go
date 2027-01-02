package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// notebookPages reads and writes one notebook page. It is the API's only way to the page text.
// A page that changed since baseHash is refused with an error that matches projectsfolder.ErrPageChanged.
type notebookPages interface {
	Read(ctx context.Context, notebook, pagePath string) (json.RawMessage, error)
	Save(ctx context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error)
	Restore(ctx context.Context, notebook, pagePath, version, baseHash, credits string) (json.RawMessage, error)
}

// notebookBackend is the place that keeps notebooks, and the API's only way to what is in them.
// callNotebook refuses with a *notebookCallError only: callers take any other error for ctx's,
// and then send no response.
type notebookBackend interface {
	notebookPages
	callNotebook(ctx context.Context, kind, notebook string, args any) (json.RawMessage, error)
}

// noNoteStore answers notebook calls on a server without PostgreSQL.
type noNoteStore struct{}

var errNotesNeedPostgres = &notebookCallError{code: "notebook_unavailable", respond: func(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "notebook_unavailable", notebookUnavailable)
}}

func (noNoteStore) Read(context.Context, string, string) (json.RawMessage, error) {
	return nil, errNotesNeedPostgres
}

func (noNoteStore) Save(context.Context, string, string, string, string, string) (json.RawMessage, error) {
	return nil, errNotesNeedPostgres
}

func (noNoteStore) Restore(context.Context, string, string, string, string, string) (json.RawMessage, error) {
	return nil, errNotesNeedPostgres
}

func (noNoteStore) callNotebook(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errNotesNeedPostgres
}

// notebookCallError is a notebook call that got no data. respond writes the response the refusal gets.
type notebookCallError struct {
	code    string
	respond func(http.ResponseWriter)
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
