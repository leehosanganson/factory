package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// WorkerNotes carries whole pages. Base64 bounds the expansion even for text full of JSON escapes.
type WorkerNotes struct {
	Pages    []WorkerPage    `json:"pages,omitempty"`
	Pictures []WorkerPicture `json:"pictures,omitempty"`
	Next     string          `json:"next,omitempty"`
}

type WorkerPage struct {
	Path      string    `json:"path"`
	Text      []byte    `json:"text"`
	UpdatedAt time.Time `json:"updated_at"`
}

type WorkerPicture struct {
	projectsfolder.Picture
	SHA256 string `json:"sha256"`
}

func (h *Handler) readingNotebooks(ctx context.Context, folder string) ([]remoteProjectNotesDTO, error) {
	shared, err := h.sharedFolders(ctx, folder)
	if err != nil || len(shared) <= 1 {
		return nil, err
	}
	homes, err := notebookHomes(ctx, h.notes, shared[1:]...)
	var result []remoteProjectNotesDTO
	for _, home := range homes {
		if !home.Copying && slices.Contains(shared[1:], home.Notebook) {
			result = append(result, remoteProjectNotesDTO{Alias: home.Notebook, Title: home.Title})
		}
	}
	return result, err
}

type readingStore interface {
	ReadingFolder(context.Context, restjobs.AttemptHandle) (string, error)
	ScanNotesAfter(context.Context, []string, int64, string) ([]restjobs.ScannedNote, bool, error)
}

// The claim is not a grant. Repeat the check after potentially slow file or database reads, too.
func (h *Handler) mayReadNotes(ctx context.Context, store readingStore, attempt restjobs.AttemptHandle, notebook string) bool {
	folder, err := store.ReadingFolder(ctx, attempt)
	if err != nil {
		return false
	}
	allowed, err := h.readingNotebooks(ctx, folder)
	return err == nil && slices.ContainsFunc(allowed, func(n remoteProjectNotesDTO) bool { return n.Alias == notebook })
}

func denyWorkerNotes(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "Notes unavailable.")
}

func (h *Handler) remoteNotes(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var req struct {
		remoteAttemptRequest
		Notebook string `json:"notebook"`
		Cursor   string `json:"cursor,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &req, maxRemoteWorkerRequestBytes) {
		return
	}
	ctx := r.Context()
	reader, supported := store.(readingStore)
	attempt, ok := remoteAttemptHandle(jobID, req.remoteAttemptRequest)
	if !supported || !ok || req.Cursor != "" && !projectsfolder.ValidPagePath(req.Cursor) || !h.mayReadNotes(ctx, reader, attempt, req.Notebook) {
		denyWorkerNotes(w)
		return
	}
	var batch WorkerNotes
	if req.Cursor == "" {
		files, err := h.notes.ReadyNoteFiles(ctx, req.Notebook)
		if err != nil {
			denyWorkerNotes(w)
			return
		}
		for _, file := range files {
			if file.Kind == restjobs.NotePicture {
				batch.Pictures = append(batch.Pictures, WorkerPicture{projectsfolder.Picture{File: file.Name, Size: file.Size, UpdatedAt: file.ChangedAt}, file.SHA256})
			}
		}
	}
	pages, more, err := reader.ScanNotesAfter(ctx, []string{req.Notebook}, 512<<10, req.Cursor)
	if err != nil {
		denyWorkerNotes(w)
		return
	}
	for _, page := range pages {
		if page.Text == nil {
			break
		}
		batch.Pages = append(batch.Pages, WorkerPage{page.Path, []byte(*page.Text), page.UpdatedAt})
	}
	// Leave room for the picture directory even when its names need escaping.
	for {
		if more {
			if len(batch.Pages) == 0 {
				denyWorkerNotes(w)
				return
			}
			batch.Next = batch.Pages[len(batch.Pages)-1].Path
		}
		data, err := json.Marshal(batch)
		if err != nil || !h.mayReadNotes(ctx, reader, attempt, req.Notebook) {
			denyWorkerNotes(w)
			return
		}
		if len(data) <= 1<<20 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			return
		}
		if len(batch.Pages) == 0 {
			denyWorkerNotes(w)
			return
		}
		batch.Pages = batch.Pages[:len(batch.Pages)/2]
		more = true
	}
}

func (h *Handler) remoteNoteFile(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var req struct {
		remoteAttemptRequest
		Notebook string `json:"notebook"`
		File     string `json:"file"`
		Offset   int    `json:"offset"`
	}
	if !decodeRemoteWorkerJSON(w, r, &req, maxRemoteWorkerRequestBytes) {
		return
	}
	ctx := r.Context()
	reader, supported := store.(readingStore)
	attempt, ok := remoteAttemptHandle(jobID, req.remoteAttemptRequest)
	if !supported || !ok || !projectsfolder.ValidPictureName(req.File) || req.Offset < 0 || !h.mayReadNotes(ctx, reader, attempt, req.Notebook) {
		denyWorkerNotes(w)
		return
	}
	data, err := h.readNoteFile(ctx, req.Notebook, restjobs.NotePicture, req.File)
	if err != nil || req.Offset >= len(data) || !h.mayReadNotes(ctx, reader, attempt, req.Notebook) {
		denyWorkerNotes(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]byte{"data": data[req.Offset:min(len(data), req.Offset+projectsfolder.MaxPictureReadBytes)]})
}
