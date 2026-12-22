package restapi

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// maxJobDownloadBytes matches the Worker's limit for one change's zip.
	maxJobDownloadBytes = 8 << 20
	// maxKeptDownloads bounds the disk the Controller uses for downloads; the
	// oldest are removed first.
	maxKeptDownloads = 200
)

// jobDownloads keeps the zip of a Job's change that the Worker sends when the
// project has no GitHub, so the person who asked can take the change away.
type jobDownloads struct {
	mu  sync.Mutex
	dir string
}

func newJobDownloads(dir string) (*jobDownloads, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create downloads directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("protect downloads directory: %w", err)
	}
	// A crash between writing and renaming leaves a temporary file behind.
	if leftovers, err := filepath.Glob(filepath.Join(dir, ".download-*")); err == nil {
		for _, leftover := range leftovers {
			_ = os.Remove(leftover)
		}
	}
	return &jobDownloads{dir: dir}, nil
}

func (d *jobDownloads) path(jobID string) string {
	return filepath.Join(d.dir, jobID+".zip")
}

func (d *jobDownloads) has(jobID string) bool {
	if d == nil || !remoteJobIDPattern.MatchString(jobID) {
		return false
	}
	info, err := os.Stat(d.path(jobID))
	return err == nil && info.Mode().IsRegular()
}

func (d *jobDownloads) read(jobID string) ([]byte, error) {
	if !remoteJobIDPattern.MatchString(jobID) {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(d.path(jobID))
}

// save writes the zip atomically, then removes the oldest downloads beyond
// maxKeptDownloads.
func (d *jobDownloads) save(jobID string, content []byte) error {
	if !remoteJobIDPattern.MatchString(jobID) {
		return errors.New("invalid job id")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	temp, err := os.CreateTemp(d.dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), d.path(jobID)); err != nil {
		return err
	}
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		return nil
	}
	type kept struct {
		name string
		at   int64
	}
	var files []kept
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || filepath.Ext(entry.Name()) != ".zip" {
			continue
		}
		files = append(files, kept{entry.Name(), info.ModTime().UnixNano()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at > files[j].at })
	for _, old := range files[min(len(files), maxKeptDownloads):] {
		os.Remove(filepath.Join(d.dir, old.name))
	}
	return nil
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
		Zip []byte `json:"zip"`
	}
	// Base64 makes the zip a third larger.
	if !decodeRemoteWorkerJSON(w, r, &request, maxJobDownloadBytes/3*4+64<<10) {
		return
	}
	attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
	if !ok || !validDownloadZip(request.Zip) {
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
	if err := h.downloads.save(jobID, request.Zip); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "The change could not be saved.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

// An operator can still download a run they started by assigning an agent,
// even when they do not hold the ticket. Other operators get no such access.
func (h *Handler) jobForDownload(id string, caller restserver.Principal) (restjobs.Snapshot, error) {
	if caller.Role == "submitter" {
		return h.jobForSubmitter(id, caller.ID)
	}
	job, err := h.manager.GetForPrincipal(id, caller.ID)
	if caller.Role != "operator" || !errors.Is(err, restjobs.ErrNotFound) {
		return job, err
	}
	store, ok := h.manager.(restjobs.ThreadStore)
	if !ok || !store.IsInitialThreadJob(id) {
		return restjobs.Snapshot{}, err
	}
	first, err := store.Get(id)
	if err != nil || first.Submitter != caller.ID {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	return first, nil
}

// serveJobDownload sends the zip of a finished Job's change to the person who
// asked for it.
func (h *Handler) serveJobDownload(w http.ResponseWriter, r *http.Request, jobID string, caller restserver.Principal) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	job, err := h.jobForDownload(jobID, caller)
	if err != nil || !job.Status.Terminal() || !h.downloads.has(jobID) {
		writeError(w, http.StatusNotFound, "not_found", "There is no download for this request.")
		return
	}
	content, err := h.downloads.read(jobID)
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
func (h *Handler) jobHasDownload(job restjobs.Snapshot) bool {
	return job.Status.Terminal() && h.downloads.has(job.ID)
}
