package restapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const maxJobDownloadBytes = 8 << 20

var errDownloadUnavailable = errors.New("download storage unavailable")

type jobDownloads struct {
	dir     string // Legacy downloads are read-only.
	objects filestore.Store
	files   restjobs.FileRegistry
}

func (d *jobDownloads) legacy(id string) string {
	if d == nil || d.dir == "" || !remoteJobIDPattern.MatchString(id) {
		return ""
	}
	name := filepath.Join(d.dir, id+".zip")
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return name
}

func (d *jobDownloads) available(ctx context.Context, ids []string) map[string]bool {
	if d == nil || len(ids) == 0 {
		return nil
	}
	files, _ := d.files.ReadyFiles(ctx, ids)
	result := make(map[string]bool, len(ids))
	for _, id := range ids {
		_, ready := files[id]
		result[id] = ready || d.legacy(id) != ""
	}
	return result
}

func (d *jobDownloads) read(ctx context.Context, id string) ([]byte, error) {
	if d == nil || !remoteJobIDPattern.MatchString(id) {
		return nil, os.ErrNotExist
	}
	files, err := d.files.ReadyFiles(ctx, []string{id})
	if err != nil {
		return nil, errDownloadUnavailable
	}
	f, ready := files[id]
	if !ready {
		name := d.legacy(id)
		if name == "" {
			return nil, os.ErrNotExist
		}
		return os.ReadFile(name)
	}
	if d.objects == nil || f.Size < 0 || f.Size > maxJobDownloadBytes {
		return nil, errDownloadUnavailable
	}
	return readStoredFile(ctx, d.objects, f.Key, f.Size, f.SHA256)
}

func readStoredFile(ctx context.Context, objects filestore.Store, key string, size int64, sum string) ([]byte, error) {
	body, err := objects.Get(ctx, key)
	if err != nil {
		return nil, errDownloadUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(body, size+1))
	if body.Close() != nil || err != nil || int64(len(data)) != size || fmt.Sprintf("%x", sha256.Sum256(data)) != sum {
		return nil, errDownloadUnavailable
	}
	return data, nil
}

func (d *jobDownloads) save(ctx context.Context, id string, content []byte) error {
	if !remoteJobIDPattern.MatchString(id) || d.objects == nil {
		return errDownloadUnavailable
	}
	f := restjobs.JobFile{Key: filestore.NewKey(), JobID: id, Name: "factory-change-" + shortDownloadID(id) + ".zip", MediaType: "application/zip", Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256(content))}
	if err := d.files.BeginFile(ctx, f); err != nil {
		return err
	}
	if err := d.objects.Put(ctx, f.Key, bytes.NewReader(content), f.Size, f.SHA256); err != nil {
		return err
	}
	return d.files.PublishFile(ctx, f.Key)
}

func downloadUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "service_unavailable", "The file store is unavailable. Please try again later.")
}

// validDownloadZip accepts only a well-formed zip within the size limit.
func validDownloadZip(content []byte) bool {
	if len(content) == 0 || len(content) > maxJobDownloadBytes || !bytes.HasPrefix(content, []byte("PK\x03\x04")) {
		return false
	}
	reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	return err == nil && len(reader.File) > 0
}

// remoteDownload records the zip of an attempt's change. Only the Worker that
// holds the attempt can send it.
func (h *Handler) remoteDownload(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var request struct {
		remoteAttemptRequest
		Zip  []byte             `json:"zip"`
		Copy *restjobs.WorkCopy `json:"copy,omitempty"`
	}
	// Base64 makes the zip a third larger.
	if !decodeRemoteWorkerJSON(w, r, &request, maxJobDownloadBytes/3*4+64<<10) {
		return
	}
	attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
	noFile := request.Copy != nil && len(request.Zip) == 0 && (request.Copy.TooLarge || request.Copy.LeftOut > 0)
	if !ok || (!noFile && !validDownloadZip(request.Zip)) || request.Copy != nil && request.Copy.TooLarge && !noFile {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if h.downloads == nil {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
		return
	}
	if _, err := store.HeartbeatRemoteAttempt(attempt); err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	if request.Copy != nil {
		if s, ok := store.(*restjobs.PostgresStore); ok {
			if err := s.RecordCopy(r.Context(), jobID, *request.Copy); err != nil {
				writeRemoteWorkerStoreError(w, err)
				return
			}
		}
	}
	if noFile {
		writeJSON(w, 200, map[string]string{"status": "recorded"})
		return
	}
	if err := h.downloads.save(r.Context(), jobID, request.Zip); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "The change could not be saved.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

// serveJobDownload sends the zip of a finished Job's change to the person who
// asked for it.
func (h *Handler) serveJobDownload(w http.ResponseWriter, r *http.Request, jobID string, caller restserver.Principal) {
	job, err := h.viewer(r, caller).DownloadJob(jobID)
	if err != nil || !job.Status.Terminal() {
		writeError(w, http.StatusNotFound, "not_found", "There is no download for this request.")
		return
	}
	content, err := h.downloads.read(r.Context(), jobID)
	if errors.Is(err, errDownloadUnavailable) {
		downloadUnavailable(w)
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "There is no download for this request.")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="factory-change-%s.zip"`, shortDownloadID(jobID)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func shortDownloadID(jobID string) string {
	if len(jobID) > 8 {
		return jobID[:8]
	}
	return jobID
}

// jobHasDownload reports whether a finished Job has a change to download.
func (h *Handler) jobHasDownload(ctx context.Context, job restjobs.Snapshot) bool {
	return job.Status.Terminal() && h.downloads.available(ctx, []string{job.ID})[job.ID]
}
