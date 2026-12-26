package restapi

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// maxJobPreviewBytes caps the text of one changed file that a preview returns.
const maxJobPreviewBytes = 1 << 20

// jobPagePolicy is the whole policy of a changed page shown in the dashboard's
// preview frame. The page has its own address because a frame filled from
// srcdoc inherits the dashboard's policy, which blocks inline styles. The
// sandbox gives the page no scripts, no forms and no origin, so it cannot act
// as the dashboard, and it can load nothing but what it carries itself.
const jobPagePolicy = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// previewsAsPage reports whether a frame asked for the file as a page. A
// browser that says where the answer goes must say a frame: opened in a tab of
// its own, the page would look like part of Factory. Browsers say so only over
// HTTPS and on localhost.
func previewsAsPage(r *http.Request) bool {
	destination := r.Header.Get("Sec-Fetch-Dest")
	return r.URL.Query().Get("view") == "page" && (destination == "" || destination == "iframe")
}

// serveJobFile sends the full content of one file that a finished Job changed,
// so its owner can preview the page before keeping it. The content comes from
// the change zip the Worker sent, never from the filesystem, so a path can only
// name an entry inside that zip, and only when the Job's change list names it.
func (h *Handler) serveJobFile(w http.ResponseWriter, r *http.Request, jobID string, caller restserver.Principal) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	job, err := h.viewer(r, caller).DownloadJob(jobID)
	if err != nil || !job.Status.Terminal() || !h.downloads.available(r.Context(), []string{jobID})[jobID] {
		writeError(w, http.StatusNotFound, "not_found", "There is no file to preview for this request.")
		return
	}
	relative := r.URL.Query().Get("path")
	if !validJobFilePath(relative) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if !changedFileListed(job.Verification, relative) {
		writeError(w, http.StatusNotFound, "not_found", "This file is not part of the change.")
		return
	}
	archive, err := h.downloads.read(r.Context(), jobID)
	if errors.Is(err, errDownloadUnavailable) {
		downloadUnavailable(w)
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "There is no file to preview for this request.")
		return
	}
	content, err := readJobChangeFile(archive, relative)
	switch {
	case errors.Is(err, errJobFileTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "This file is too large to preview.")
		return
	case errors.Is(err, errJobFileNotText):
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "This file is not text, so it cannot be previewed.")
		return
	case err != nil:
		writeError(w, http.StatusNotFound, "not_found", "There is no file to preview for this request.")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if previewsAsPage(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", jobPagePolicy)
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

var (
	errJobFileTooLarge = errors.New("job file too large")
	errJobFileNotText  = errors.New("job file is not text")
	errJobFileMissing  = errors.New("job file missing")
)

// validJobFilePath accepts only a clean, relative, slash-separated path with no
// dot segments, backslashes or control characters.
func validJobFilePath(relative string) bool {
	if relative == "" || len(relative) > restjobs.MaxChangedFilePathBytes || strings.HasPrefix(relative, "/") || strings.ContainsAny(relative, "\\\x00") {
		return false
	}
	for _, r := range relative {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, segment := range strings.Split(relative, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return path.Clean(relative) == relative
}

// changedFileListed reports whether the Job's change list names the path as a
// text change. Binary and truncated-away files are not listed as previewable.
func changedFileListed(evidence *restjobs.VerificationEvidence, relative string) bool {
	if evidence == nil {
		return false
	}
	for _, file := range evidence.Changes {
		if file.Path == relative {
			return !file.Binary
		}
	}
	return false
}

// readJobChangeFile returns the new content of files/<relative> from the change
// zip. Only regular entries are read, and the size is capped before and while
// reading.
func readJobChangeFile(archive []byte, relative string) ([]byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, errJobFileMissing
	}
	for _, entry := range reader.File {
		if entry.Name != "files/"+relative {
			continue
		}
		if !entry.Mode().IsRegular() {
			return nil, errJobFileMissing
		}
		if entry.UncompressedSize64 > maxJobPreviewBytes {
			return nil, errJobFileTooLarge
		}
		opened, err := entry.Open()
		if err != nil {
			return nil, errJobFileMissing
		}
		content, err := io.ReadAll(io.LimitReader(opened, maxJobPreviewBytes+1))
		closeErr := opened.Close()
		if err != nil || closeErr != nil {
			return nil, errJobFileMissing
		}
		if len(content) > maxJobPreviewBytes {
			return nil, errJobFileTooLarge
		}
		if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
			return nil, errJobFileNotText
		}
		return content, nil
	}
	return nil, errJobFileMissing
}
