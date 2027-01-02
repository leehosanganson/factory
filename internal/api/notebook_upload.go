package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type notePieceInput struct {
	Upload string `json:"upload"`
	File   string `json:"file"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data"`
	Done   bool   `json:"done"`
	Abort  bool   `json:"abort"`
}

func (h *Handler) addNotebookFile(w http.ResponseWriter, r *http.Request, route notebookRoute, person viewer) {
	var input notePieceInput
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	if !projectsfolder.ValidSourceUploadID(input.Upload) || input.Abort && (input.File != "" || input.Offset != 0 || input.Data != nil || input.Done) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	name := route.name
	kind, add, abort := restjobs.NoteSource, notebookAddSourceKind, notebookAbortSourceKind
	if route.pictures {
		kind, add, abort = restjobs.NotePicture, notebookAddPictureKind, notebookAbortPictureKind
	}
	if !input.Abort && !input.valid(w, route.pictures) {
		return
	}
	homes, err := notebookHomes(r.Context(), h.notes, name)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	if len(homes) > 0 {
		if homes[0].Copying {
			errNotebookMoving.respond(w)
			return
		}
		h.addStoredFile(w, r, person, noteUploadID{name, kind, person.caller.ID, input.Upload}, input)
		return
	}
	if input.Abort {
		h.notebookCall(w, r, http.StatusOK, abort, name, map[string]string{"upload": input.Upload})
		return
	}
	args := map[string]any{"upload": input.Upload, "file": input.File, "offset": input.Offset, "data": input.Data, "done": input.Done}
	if route.sources {
		h.notebookCall(w, r, http.StatusOK, add, name, args)
		return
	}
	args["credits"] = h.pageCredits(person.caller.ID, "")
	data, ok := h.awaitNotebookCall(w, r, add, name, args)
	if !ok {
		return
	}
	var added projectsfolder.Picture
	if input.Done && json.Unmarshal(data, &added) == nil {
		h.pictures.forget(name, added.File)
	}
	writeNotebookAnswer(w, data)
}

func (input notePieceInput) valid(w http.ResponseWriter, picture bool) bool {
	problem := projectsfolder.SourceNameProblem(input.File)
	limit, chunk, large, code := int64(projectsfolder.MaxSourceBytes), projectsfolder.MaxSourceChunkBytes, projectsfolder.ErrSourceUploadTooLarge, "source_too_large"
	if picture {
		problem = ""
		if !projectsfolder.ValidPictureName(input.File) {
			problem = projectsfolder.ErrBadPictureName.Error()
		}
		limit, chunk, large, code = projectsfolder.MaxPictureBytes, projectsfolder.MaxPictureChunkBytes, projectsfolder.ErrPictureTooLarge, "picture_too_large"
	}
	switch {
	case problem != "":
		writeError(w, http.StatusBadRequest, "invalid_request", problem)
	case input.Offset < 0 || len(input.Data) > chunk || len(input.Data) == 0 && !input.Done:
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
	case input.Offset > limit-int64(len(input.Data)):
		writeError(w, http.StatusRequestEntityTooLarge, code, large.Error())
	default:
		return true
	}
	return false
}

// Only unfinished browser pieces live on this API process. As with a lost Worker
// upload, a restart before the last piece asks the browser to start over.
type noteUploadID struct{ notebook, kind, user, upload string }
type partialNoteFile struct {
	name  string
	data  []byte
	timer *time.Timer
}

// storedNoteFile is an upload whose last piece was stored, so that a browser that missed the answer can send it again.
type storedNoteFile struct {
	file, name string // as sent, and as stored
	offset     int64
	last       [sha256.Size]byte
}
type noteUploads struct {
	mu     sync.Mutex
	active map[noteUploadID]*partialNoteFile
	stored map[noteUploadID]*storedNoteFile
}

const noteUploadKept = 2 * time.Minute

func (u *noteUploads) keepAnswer(id noteUploadID, in notePieceInput, name string) {
	kept := &storedNoteFile{in.File, name, in.Offset, sha256.Sum256(in.Data)}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stored == nil {
		u.stored = make(map[noteUploadID]*storedNoteFile)
	}
	u.stored[id] = kept
	time.AfterFunc(noteUploadKept, func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.stored[id] == kept {
			delete(u.stored, id)
		}
	})
}

func (u *noteUploads) answered(id noteUploadID, in notePieceInput) (string, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	kept := u.stored[id]
	if !in.Done || kept == nil || kept.file != in.File || kept.offset != in.Offset || kept.last != sha256.Sum256(in.Data) {
		return "", false
	}
	return kept.name, true
}

func (u *noteUploads) piece(id noteUploadID, in notePieceInput) ([]byte, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f := u.active[id]
	if f != nil {
		f.timer.Stop()
		delete(u.active, id)
	}
	if in.Abort {
		return nil, nil
	}
	if in.Offset == 0 {
		count := 0
		for key := range u.active {
			if key.notebook == id.notebook && key.kind == id.kind {
				count++
			}
		}
		if id.kind == restjobs.NotePicture && count >= projectsfolder.MaxPictureUploads {
			return nil, notebookFailure("uploads_busy", projectsfolder.ErrPictureUploadsBusy.Error())
		}
		if id.kind == restjobs.NoteSource && count >= projectsfolder.MaxSourceUploads {
			return nil, notebookFailure("uploads_busy", projectsfolder.ErrSourceUploadsBusy.Error())
		}
		f = &partialNoteFile{name: in.File}
	}
	if f == nil || f.name != in.File {
		return nil, projectsfolder.ErrSourceUploadLost
	}
	switch int64(len(f.data)) {
	case in.Offset:
		f.data = append(f.data, in.Data...)
	case in.Offset + int64(len(in.Data)):
		if !bytes.Equal(f.data[in.Offset:], in.Data) {
			return nil, projectsfolder.ErrSourceUploadLost
		}
	default:
		return nil, projectsfolder.ErrSourceUploadLost
	}
	if !in.Done {
		if u.active == nil {
			u.active = make(map[noteUploadID]*partialNoteFile)
		}
		// Bound staging across notebooks as well as within each one.
		total := len(f.data)
		for _, other := range u.active {
			total += len(other.data)
		}
		if total > projectsfolder.MaxPictureUploads*projectsfolder.MaxPictureBytes+projectsfolder.MaxSourceUploads*projectsfolder.MaxSourceBytes {
			return nil, notebookFailure("uploads_busy", projectsfolder.ErrSourceUploadsBusy.Error())
		}
		next := &partialNoteFile{name: f.name, data: f.data}
		next.timer = time.AfterFunc(noteUploadKept, func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.active[id] == next {
				delete(u.active, id)
			}
		})
		u.active[id] = next
	}
	return f.data, nil
}

type proposalPiece struct {
	notePieceInput
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func (h *Handler) proposePicture(ctx context.Context, s workingStore, a restjobs.AttemptHandle, p proposalPiece) error {
	ctx, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	defer cancel()
	in := p.notePieceInput
	end := in.Offset + int64(len(in.Data))
	if in.Abort || !projectsfolder.ValidSourceUploadID(in.Upload) || !sha256HexPattern.MatchString(p.SHA256) || end > p.Size || in.Done && end != p.Size {
		return restjobs.ErrNoteResult
	}
	if h.config.FileStore == nil {
		return missingNoteFile
	}
	id := noteUploadID{a.JobID, restjobs.NotePicture, fmt.Sprintf("%d:%d:%s", a.Generation, p.Size, p.SHA256), in.Upload}
	data, err := h.proposalUploads.piece(id, in)
	if err != nil {
		if _, retry := h.proposalUploads.answered(id, in); !retry {
			return restjobs.ErrNoteResult
		}
	} else if (in.Offset == 0 || in.Done) && !projectsfolder.PictureMatchesName(data, in.File) || in.Done && fmt.Sprintf("%x", sha256.Sum256(data)) != p.SHA256 {
		_, _ = h.proposalUploads.piece(id, notePieceInput{Abort: true})
		return restjobs.ErrNoteResult
	}
	file := restjobs.NoteFile{Name: in.File, Size: p.Size, SHA256: p.SHA256}
	key, stored, err := s.ReserveProposalPicture(ctx, a, in.Upload, file)
	if err != nil && !in.Done {
		_, _ = h.proposalUploads.piece(id, notePieceInput{Abort: true})
	}
	if err != nil || !in.Done || stored {
		return err
	}
	if data == nil {
		return restjobs.ErrNoteResult
	}
	if err = h.config.FileStore.Put(ctx, key, bytes.NewReader(data), p.Size, p.SHA256); err != nil {
		return err
	}
	if err = s.StoreProposalPicture(ctx, a, key); err == nil {
		h.proposalUploads.keepAnswer(id, in, in.File)
	}
	return err
}

func (h *Handler) addStoredFile(w http.ResponseWriter, r *http.Request, person viewer, id noteUploadID, in notePieceInput) {
	ctx, cancel := context.WithTimeout(r.Context(), notebookWaitTimeout)
	defer cancel()
	if in.Abort {
		_, _ = h.noteUploads.piece(id, in)
		writeJSON(w, http.StatusOK, map[string]bool{"aborted": true})
		return
	}
	if h.config.FileStore == nil {
		fileUnavailable("added").respond(w)
		return
	}
	if id.kind == restjobs.NoteSource && in.Offset == 0 && !in.Done {
		files, err := h.notes.ReadyNoteFiles(ctx, id.notebook)
		if err == nil {
			_, _, err = uploadName(restjobs.NoteFile{Kind: id.kind, Name: in.File}, files)
		}
		if err != nil {
			writePageAnswer(w, nil, noteFailure(r.Context(), err))
			return
		}
	}
	data, err := h.noteUploads.piece(id, in)
	if err == nil && (in.Offset == 0 || in.Done) {
		if id.kind == restjobs.NotePicture {
			if !projectsfolder.PictureMatchesName(data, in.File) {
				err = notebookFailure("invalid", projectsfolder.ErrPictureKind.Error())
			}
		} else if problem := projectsfolder.CheckSourceUpload(in.File, data, in.Done); problem != nil {
			if errors.Is(problem, projectsfolder.ErrBadInput) {
				err = problem
			} else {
				err = notebookFailure("unsupported", problem.Error())
			}
		}
		if err != nil {
			_, _ = h.noteUploads.piece(id, notePieceInput{Abort: true})
		}
	}
	size := in.Offset + int64(len(in.Data))
	name := in.File
	if errors.Is(err, projectsfolder.ErrSourceUploadLost) {
		err = notebookFailure("upload_lost", projectsfolder.ErrSourceUploadLost.Error())
		if stored, ok := h.noteUploads.answered(id, in); ok {
			name, err = stored, nil
		}
	} else if err == nil && in.Done {
		publish := func(file restjobs.NoteFile) error {
			if !person.fresh().CanOpen(id.notebook) {
				return missingNoteFile
			}
			return h.notes.PublishNoteFile(ctx, file.Key)
		}
		if name, err = h.storeNoteFile(ctx, publish, id, in.File, data); err == nil {
			h.noteUploads.keepAnswer(id, in, name)
		}
	}
	if err != nil {
		writePageAnswer(w, nil, noteFailure(r.Context(), err))
		return
	}
	if id.kind == restjobs.NotePicture {
		writeJSON(w, http.StatusOK, projectsfolder.Picture{File: name, Size: size})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": name, "size": size, "done": in.Done})
}

// storeNoteFile calls publish once the bytes are stored. That can take a while, so publish checks the access again.
func (h *Handler) storeNoteFile(ctx context.Context, publish func(restjobs.NoteFile) error, id noteUploadID, name string, data []byte) (string, error) {
	f := restjobs.NoteFile{Notebook: id.notebook, Kind: id.kind, Name: name, MediaType: sourceType(name), Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	if id.kind == restjobs.NotePicture {
		f.MediaType = projectsfolder.PictureContentType(name)
	}
	// Another server can win a name between the lookup and either transaction.
	for {
		files, err := h.notes.ReadyNoteFiles(ctx, id.notebook)
		if err != nil {
			return "", err
		}
		final, same, err := uploadName(f, files)
		if err != nil {
			return "", err
		}
		if same {
			return final, h.repairNoteFile(ctx, id, final, files, data)
		}
		pending := f
		pending.Name = final
		pending.Key = filestore.NewKey()
		err = h.notes.BeginNoteFile(ctx, pending)
		if err == nil {
			if err = h.config.FileStore.Put(ctx, pending.Key, bytes.NewReader(data), f.Size, f.SHA256); err != nil {
				return "", fileUnavailable("added")
			}
			if err = publish(pending); err == nil {
				h.threadEvents.notesChanged(id.notebook)
			}
		}
		if !errors.Is(err, restjobs.ErrNoteFileExists) {
			return final, err
		}
	}
}

// repairNoteFile writes the bytes again when the file store lost those of a file that is added a second time.
func (h *Handler) repairNoteFile(ctx context.Context, id noteUploadID, name string, files []restjobs.NoteFile, data []byte) error {
	for _, file := range files {
		if file.Kind != id.kind || file.Name != name {
			continue
		}
		if _, err := readStoredFile(ctx, h.config.FileStore, file.Key, file.Size, file.SHA256); err == nil {
			return nil
		}
		if h.config.FileStore.Put(ctx, file.Key, bytes.NewReader(data), file.Size, file.SHA256) != nil {
			return fileUnavailable("added")
		}
	}
	return nil
}

func uploadName(f restjobs.NoteFile, files []restjobs.NoteFile) (string, bool, error) {
	if f.Kind == restjobs.NoteSource {
		for _, other := range files {
			if other.Kind == f.Kind && projectsfolder.SamePageFile(other.Name, f.Name) {
				if f.SHA256 != "" && other.Name == f.Name && other.SHA256 == f.SHA256 {
					return f.Name, true, nil
				}
				return "", false, notebookFailure("source_exists", (&projectsfolder.SourceExistsError{File: f.Name}).Error())
			}
		}
		return f.Name, false, nil
	}
	names := []string{}
	sums := map[string]string{}
	for _, file := range files {
		if file.Kind == f.Kind {
			names = append(names, file.Name)
			sums[file.Name] = file.SHA256
		}
	}
	name, same := projectsfolder.ChoosePictureName(f.Name, names, func(name string) bool { return sums[name] == f.SHA256 })
	return name, same, nil
}
