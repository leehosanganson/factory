package restapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"unicode"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type fileReceiver interface {
	ReturnPiece(context.Context, restjobs.AttemptHandle, restjobs.ReturnedFile, int, string) (restjobs.ReturnedFile, error)
}

func (h *Handler) remoteFile(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, job string) {
	var req struct {
		remoteAttemptRequest
		restjobs.FilePiece
	}
	if !decodeRemoteWorkerJSON(w, r, &req, 2<<20) {
		return
	}
	receiver, supported := store.(fileReceiver)
	a, ok := remoteAttemptHandle(job, req.remoteAttemptRequest)
	if !ok || !supported || h.config.FileStore == nil || !validPiece(req.FilePiece) {
		writeRemoteWorkerStoreError(w, restjobs.ErrInvalidInput)
		return
	}
	if _, err := store.HeartbeatRemoteAttempt(a); err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	run, err := h.handInRun(job)
	if err != nil || run.goal != "" || !run.enabled || !run.person.CanOpen(run.folder) || !h.knowsFolder(run.folder) {
		writeNotFound(w)
		return
	}
	ctx := r.Context()
	f := restjobs.ReturnedFile{Job: job, Project: run.folder, Thread: run.thread, Name: req.Name, Size: req.Size, Sum: req.Sum, Refusal: req.Refusal}
	sum := fmt.Sprintf("%x", sha256.Sum256(req.Data))
	key := filestore.NewKey() + ":" + sum
	saved, err := receiver.ReturnPiece(ctx, a, f, req.Index, key)
	if err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	if saved.Media == "" && saved.Refusal == "" {
		object, digest, _ := strings.Cut(saved.Parts[req.Index], ":")
		if digest != sum {
			writeRemoteWorkerStoreError(w, restjobs.ErrInvalidInput)
			return
		}
		if err := h.config.FileStore.Put(ctx, object, bytes.NewReader(req.Data), int64(len(req.Data)), sum); err != nil {
			writeError(w, 503, "unavailable", "File storage unavailable.")
			return
		}
		if req.Index*restjobs.FilePieceBytes+len(req.Data) == req.Size {
			data, err := h.readReturn(ctx, saved)
			if err != nil {
				writeError(w, 503, "unavailable", "File could not be read.")
				return
			}
			f.Media = returnedType(req.Name, data)
			if f.Media == "" {
				f.Refusal = "Broken, unsupported or mismatched file."
			} else if h.assetIDs(f.Ref())[f.Ref()] == "" {
				writeError(w, 503, "unavailable", "File ID unavailable.")
				return
			}
			if saved, err = receiver.ReturnPiece(ctx, a, f, req.Index, ""); err != nil {
				writeRemoteWorkerStoreError(w, err)
				return
			}
		}
	}
	if saved.Refusal != "" && req.Refusal == "" {
		writeError(w, http.StatusUnprocessableEntity, "file_refused", saved.Refusal)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validPiece(p restjobs.FilePiece) bool {
	if !fs.ValidPath(p.Name) || p.Name == "." || len(p.Name) > 512 || strings.ContainsRune(p.Name, '\\') || strings.ContainsFunc(p.Name, unicode.IsControl) {
		return false
	}
	if p.Refusal != "" {
		return p.Sum == "" && len(p.Refusal) <= 160 && len(p.Data) == 0 && p.Index == 0 && p.Size == 0
	}
	return p.Size > 0 && p.Size <= restjobs.MaxReturnedBytes && p.Index >= 0 && p.Index < restjobs.MaxReturnedBytes/restjobs.FilePieceBytes && len(p.Data) > 0 && len(p.Data) == min(restjobs.FilePieceBytes, p.Size-p.Index*restjobs.FilePieceBytes) && remoteWorkerTokenPattern.MatchString(p.Sum)
}

func (h *Handler) readReturn(ctx context.Context, f restjobs.ReturnedFile) ([]byte, error) {
	data := bytes.NewBuffer(make([]byte, 0, f.Size))
	for _, key := range f.Parts {
		object, _, _ := strings.Cut(key, ":")
		body, err := h.config.FileStore.Get(ctx, object)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(data, io.LimitReader(body, restjobs.FilePieceBytes+1))
		body.Close()
		if err != nil {
			return nil, err
		}
	}
	if data.Len() != f.Size || fmt.Sprintf("%x", sha256.Sum256(data.Bytes())) != f.Sum {
		return nil, errors.New("file changed")
	}
	return data.Bytes(), nil
}

func returnedType(name string, b []byte) string {
	ext := strings.ToLower(path.Ext(name))
	kind := http.DetectContentType(b)
	switch kind {
	case "image/png", "image/jpeg", "image/gif":
		cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32_000_000/cfg.Height || (ext != "."+format && !(ext == ".jpg" && format == "jpeg")) {
			return ""
		}
		if _, _, err = image.Decode(bytes.NewReader(b)); err == nil {
			return kind
		}
	case "image/webp":
		if ext == ".webp" && len(b) > 24 {
			return kind
		}
	case "application/pdf":
		if ext == ".pdf" && bytes.Contains(b, []byte("%%EOF")) {
			return kind
		}
	case "application/zip":
		canvas, refusal := restjobs.CheckReturnedArchive(b, nil)
		if refusal != "" {
			return ""
		}
		if ext == ".zip" {
			return kind
		}
		if ext == ".fig" && canvas {
			return "application/octet-stream"
		}
	case "video/mp4":
		if ext == ".mp4" && bytes.Contains(b, []byte("moov")) {
			return kind
		}
	default:
		if ext == ".webm" && bytes.HasPrefix(b, []byte{0x1a, 0x45, 0xdf, 0xa3}) && bytes.Contains(b[:min(len(b), 512)], []byte("webm")) {
			return "video/webm"
		}
		if ext == ".avif" && len(b) > 24 && (string(b[4:12]) == "ftypavif" || string(b[4:12]) == "ftypavis") {
			return "image/avif"
		}
		if ext == ".fig" && bytes.HasPrefix(b, []byte("fig-kiwi")) {
			return "application/octet-stream"
		}
	}
	return ""
}

func (h *Handler) returnedContent(w http.ResponseWriter, r *http.Request, caller restserver.Principal, id, version string) {
	number, ok := assetNumber(id)
	files, supported := h.manager.(restjobs.ReturnedFileReader)
	if !ok || !supported || h.config.FileStore == nil {
		writeNotFound(w)
		return
	}
	asset, err := h.viewer(r, caller).Asset(r.Context(), number)
	if err != nil || asset.Kind != restjobs.AssetFile || !h.knowsFolder(asset.Project) {
		writeNotFound(w)
		return
	}
	if version == "current" {
		version = ""
	}
	found, err := files.ReturnedFiles(r.Context(), asset.Project, "", asset.Title, version)
	if err != nil || len(found) != 1 {
		writeNotFound(w)
		return
	}
	f := found[0]
	b, err := h.readReturn(r.Context(), f)
	if err != nil {
		writeError(w, 503, "unavailable", "File unavailable.")
		return
	}
	disposition := "attachment"
	if strings.HasPrefix(f.Media, "image/") || strings.HasPrefix(f.Media, "video/") {
		disposition = "inline"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", f.Media)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(f.Name)}))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, f.Name, f.Changed, bytes.NewReader(b))
}
