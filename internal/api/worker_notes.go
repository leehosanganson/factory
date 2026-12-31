package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// WorkerNotes carries whole pages. Base64 bounds the expansion even for text full of JSON escapes.
type WorkerNotes struct {
	Settled  bool            `json:"settled,omitempty"`
	Pages    []WorkerPage    `json:"pages,omitempty"`
	Pictures []WorkerPicture `json:"pictures,omitempty"`
	Next     string          `json:"next,omitempty"`
}

type WorkerPage struct {
	ID        string    `json:"id,omitempty"`
	Version   int64     `json:"version,omitempty"`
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

type workingStore interface {
	PreviousNotes(context.Context, restjobs.AttemptHandle, string, string, string, bool) ([]restjobs.ScannedNote, []restjobs.NoteFile, bool, error)
	WorkingCopy(context.Context, restjobs.AttemptHandle, string) ([]restjobs.ScannedNote, []restjobs.NoteFile, bool, error)
	WorkingPicture(context.Context, restjobs.AttemptHandle, string) (restjobs.NoteFile, error)
	CheckWorkingNotes(context.Context, restjobs.AttemptHandle) error
	SubmitNotes(context.Context, restjobs.AttemptHandle, restjobs.NoteResult) error
	ReserveProposalPicture(context.Context, restjobs.AttemptHandle, string, restjobs.NoteFile) (string, bool, error)
	StoreProposalPicture(context.Context, restjobs.AttemptHandle, string) error
}

func workingStoreFor(w http.ResponseWriter, store RemoteWorkerStore) (workingStore, bool) {
	s, ok := store.(workingStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "unsupported", "Working copies require PostgreSQL.")
	}
	return s, ok
}

func (h *Handler) remoteNoteResult(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var req struct {
		remoteAttemptRequest
		restjobs.NoteResult
		Picture *proposalPiece `json:"picture"`
	}
	if !decodeRemoteWorkerJSON(w, r, &req, maxRemoteWorkerRequestBytes) {
		return
	}
	s, ok := workingStoreFor(w, store)
	if !ok {
		return
	}
	a, ok := remoteAttemptHandle(jobID, req.remoteAttemptRequest)
	if !ok {
		denyWorkerNotes(w)
		return
	}
	var err error
	if req.Picture != nil {
		if s.CheckWorkingNotes(r.Context(), a) != nil {
			denyWorkerNotes(w)
			return
		}
		if req.Change != nil || req.Changes != nil || req.Files != nil {
			err = restjobs.ErrNoteResult
		} else {
			if !req.Picture.valid(w, true) {
				return
			}
			if req.Picture.Size > projectsfolder.MaxPictureBytes {
				writeError(w, 413, "picture_too_large", projectsfolder.ErrPictureTooLarge.Error())
				return
			}
			err = h.proposePicture(r.Context(), s, a, *req.Picture)
		}
	} else {
		err = s.SubmitNotes(r.Context(), a, req.NoteResult)
	}
	if errors.Is(err, restjobs.ErrNoteResult) {
		writeError(w, http.StatusConflict, "invalid_result", "Invalid or conflicting note changes.")
		return
	}
	if err != nil {
		denyWorkerNotes(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}

func (h *Handler) remoteNotes(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var req struct {
		remoteAttemptRequest
		Notebook string `json:"notebook"`
		Working  bool   `json:"working"`
		Previous string `json:"previous"`
		Before   bool   `json:"before"`
		Cursor   string `json:"cursor,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &req, maxRemoteWorkerRequestBytes) {
		return
	}
	ctx := r.Context()
	reader, supported := store.(readingStore)
	attempt, ok := remoteAttemptHandle(jobID, req.remoteAttemptRequest)
	if !ok || req.Before && req.Previous == "" || !req.Working && req.Previous != "" || req.Cursor != "" && !projectsfolder.ValidPagePath(req.Cursor) {
		denyWorkerNotes(w)
		return
	}
	var batch WorkerNotes
	var pages []restjobs.ScannedNote
	var files []restjobs.NoteFile
	var more bool
	var err error
	allowed := func() bool { return supported && h.mayReadNotes(ctx, reader, attempt, req.Notebook) }
	if req.Working {
		s, ok := workingStoreFor(w, store)
		if !ok {
			return
		}
		if req.Notebook != "" {
			denyWorkerNotes(w)
			return
		}
		allowed = func() bool { return s.CheckWorkingNotes(ctx, attempt) == nil }
		if req.Previous != "" {
			pages, files, more, err = s.PreviousNotes(ctx, attempt, req.Previous, req.Cursor, "", req.Before)
			if errors.Is(err, projectsfolder.ErrResultMissing) {
				batch.Settled = true
				err = nil
			}
		} else {
			pages, files, more, err = s.WorkingCopy(ctx, attempt, req.Cursor)
		}
		if errors.Is(err, projectsfolder.ErrNotebookFull) && allowed() {
			writeError(w, 413, "notebook_full", "Working copies allow 200 notes and 500 pictures.")
			return
		}
	} else {
		if !allowed() {
			denyWorkerNotes(w)
			return
		}
		if req.Cursor == "" {
			files, err = h.notes.ReadyNoteFiles(ctx, req.Notebook)
		}
		if err == nil {
			pages, more, err = reader.ScanNotesAfter(ctx, []string{req.Notebook}, 512<<10, req.Cursor)
		}
	}
	if err != nil {
		denyWorkerNotes(w)
		return
	}
	for _, file := range files {
		if file.Kind == restjobs.NotePicture {
			if req.Working {
				file.ChangedAt = time.Time{}
			}
			batch.Pictures = append(batch.Pictures, WorkerPicture{projectsfolder.Picture{File: file.Name, Size: file.Size, UpdatedAt: file.ChangedAt}, file.SHA256})
		}
	}
	for _, page := range pages {
		if page.Text == nil {
			break
		}
		p := WorkerPage{Path: page.Path, Text: []byte(*page.Text), UpdatedAt: page.UpdatedAt}
		if req.Working && req.Previous == "" {
			p.ID, p.Version = page.ID, page.Version
		}
		batch.Pages = append(batch.Pages, p)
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
		if err != nil || !allowed() {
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
		Working  bool   `json:"working"`
		File     string `json:"file"`
		Previous string `json:"previous"`
		Offset   int    `json:"offset"`
	}
	if !decodeRemoteWorkerJSON(w, r, &req, maxRemoteWorkerRequestBytes) {
		return
	}
	ctx := r.Context()
	reader, supported := store.(readingStore)
	attempt, ok := remoteAttemptHandle(jobID, req.remoteAttemptRequest)
	if !ok || !req.Working && req.Previous != "" || !projectsfolder.ValidPictureName(req.File) || req.Offset < 0 {
		denyWorkerNotes(w)
		return
	}
	var data []byte
	var err error
	allowed := func() bool { return supported && h.mayReadNotes(ctx, reader, attempt, req.Notebook) }
	if req.Working {
		s, ok := workingStoreFor(w, store)
		if !ok {
			return
		}
		allowed = func() bool { return s.CheckWorkingNotes(ctx, attempt) == nil }
		var file restjobs.NoteFile
		if req.Previous != "" {
			_, files, _, e := s.PreviousNotes(ctx, attempt, req.Previous, "", req.File, false)
			if e != nil || len(files) != 1 {
				denyWorkerNotes(w)
				return
			}
			file = files[0]
		} else {
			file, err = s.WorkingPicture(ctx, attempt, req.File)
		}
		if err != nil || req.Notebook != "" || h.config.FileStore == nil || file.Size > projectsfolder.MaxPictureBytes {
			denyWorkerNotes(w)
			return
		}
		readCtx, cancel := context.WithTimeout(ctx, pictureReadTimeout)
		defer cancel()
		data, err = readStoredFile(readCtx, h.config.FileStore, file.Key, file.Size, file.SHA256)
		if err == nil && !projectsfolder.PictureMatchesName(data, req.File) {
			denyWorkerNotes(w)
			return
		}
	} else {
		if !allowed() {
			denyWorkerNotes(w)
			return
		}
		data, err = h.readNoteFile(ctx, req.Notebook, restjobs.NotePicture, req.File)
	}
	if err != nil || req.Offset >= len(data) || !allowed() {
		denyWorkerNotes(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]byte{"data": data[req.Offset:min(len(data), req.Offset+projectsfolder.MaxPictureReadBytes)]})
}
