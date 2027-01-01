package restapi

import (
	"context"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (p databasePages) withPictures(ctx context.Context, name string, pages []notePage, truncated bool) (any, error) {
	files, err := p.notes.ReadyNoteFiles(ctx, name)
	pictures := []projectsfolder.Picture{}
	for _, file := range files {
		if file.Kind == restjobs.NotePicture {
			pictures = append(pictures, projectsfolder.Picture{File: file.Name, Size: file.Size, UpdatedAt: file.ChangedAt})
		}
	}
	return map[string]any{"pages": pages, "pictures": pictures, "truncated": truncated, "skipped": []projectsfolder.SkippedPage{}}, err
}

func (p databasePages) listSources(ctx context.Context, name string) (any, error) {
	files, err := p.notes.ReadyNoteFiles(ctx, name)
	sources := []projectsfolder.Source{}
	truncated := false
	for _, file := range files {
		if file.Kind != restjobs.NoteSource {
			continue
		}
		if len(sources) == projectsfolder.MaxListedSources {
			truncated = true
			break
		}
		sources = append(sources, projectsfolder.Source{File: file.Name, Size: file.Size})
	}
	return map[string]any{"sources": sources, "truncated": truncated, "skipped": []projectsfolder.SkippedPage{}, "uploads": true, "folder": "", "web_research": false}, err
}

func fileUnavailable(action string) *notebookCallError {
	return &notebookCallError{code: "file_unavailable", respond: func(w http.ResponseWriter) {
		writeError(w, http.StatusServiceUnavailable, "file_unavailable", "This file cannot be "+action+" right now. Try again later.")
	}}
}

var missingNoteFile = &notebookCallError{code: "not_found", respond: writeNotFound}

func sourceType(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".pdf":
		return "application/pdf"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".csv":
		return "text/csv"
	case ".md":
		return "text/markdown"
	default:
		return "text/plain"
	}
}

func (h *Handler) readNoteFile(ctx context.Context, notebook, kind, name string) ([]byte, error) {
	return h.noteFileFrom(ctx, notebook, kind, name, h.readStored)
}

func (h *Handler) readStored(ctx context.Context, file restjobs.NoteFile) ([]byte, error) {
	return readStoredFile(ctx, h.config.FileStore, file.Key, file.Size, file.SHA256)
}

// noteFileFrom looks the name up in the notebook as it is now, and then reads the file's bytes with read.
func (h *Handler) noteFileFrom(ctx context.Context, notebook, kind, name string, read func(context.Context, restjobs.NoteFile) ([]byte, error)) ([]byte, error) {
	request := ctx
	ctx, cancel := context.WithTimeout(ctx, pictureReadTimeout)
	defer cancel()
	files, err := h.notes.ReadyNoteFiles(ctx, notebook)
	if err != nil {
		return nil, noteFailure(request, err)
	}
	for _, file := range files {
		if file.Kind != kind || file.Name != name {
			continue
		}
		limit := int64(projectsfolder.MaxSourceBytes)
		if kind == restjobs.NotePicture {
			limit = projectsfolder.MaxPictureBytes
		}
		if h.config.FileStore == nil || file.Size < 0 || file.Size > limit {
			return nil, fileUnavailable("loaded")
		}
		data, err := read(ctx, file)
		if err != nil || kind == restjobs.NotePicture && !projectsfolder.PictureMatchesName(data, name) {
			return nil, fileUnavailable("loaded")
		}
		return data, nil
	}
	return nil, missingNoteFile
}

// A cached Worker picture may belong to an earlier home of this notebook.
func (h *Handler) pictureData(ctx context.Context, key pictureKey, archive bool, person viewer) ([]byte, error) {
	homes, err := notebookHomes(ctx, h.notes, key.notebook)
	if err != nil {
		return nil, err
	}
	if len(homes) > 0 && !homes[0].Copying {
		if key.result != "" {
			return nil, errNotebookNotAvailable
		}
		data, err := h.readNoteFile(ctx, key.notebook, restjobs.NotePicture, key.file)
		if !person.fresh().CanOpen(key.notebook) {
			return nil, missingNoteFile
		}
		return data, err
	}
	if archive {
		data, _, err := h.pictures.read(ctx, key)
		return data, err
	}
	return h.pictures.get(ctx, key)
}

func (h *Handler) serveSource(w http.ResponseWriter, r *http.Request, notebook string, person viewer) {
	file := r.URL.Query().Get("file")
	homes, err := notebookHomes(r.Context(), h.notes, notebook)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	if len(homes) == 0 || homes[0].Copying || !projectsfolder.ValidSourceName(file) {
		writeNotFound(w)
		return
	}
	data, err := h.readNoteFile(r.Context(), notebook, restjobs.NoteSource, file)
	if !person.fresh().CanOpen(notebook) {
		writeNotFound(w)
		return
	}
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	disposition := "inline"
	if r.URL.Query().Get("download") == "true" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": file}))
	w.Header().Set("Content-Type", sourceType(file))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	allowSlowReader(w)
	_, _ = w.Write(data)
}
