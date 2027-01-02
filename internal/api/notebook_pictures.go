package restapi

import (
	"archive/zip"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	// maxPictureReads bounds how many pictures are loaded at once for a Word download.
	maxPictureReads = 4
	// pictureSendTime is how long a browser may take to receive one picture.
	pictureSendTime = 2 * time.Minute
	// zipPicturesAhead is how many pictures of a download are read while an earlier one is sent, so at most this many
	// more are in memory.
	zipPicturesAhead = 3
	// zipLeftOutFile is in a download that misses pictures.
	zipLeftOutFile = "Pictures left out.txt"
)

// pictureReadTimeout bounds one picture read. It is a variable so tests can shorten it.
var pictureReadTimeout = 25 * time.Second

// errPictureAnswer is an invalid picture file name or unreadable picture.
var errPictureAnswer = &notebookCallError{code: "picture_answer", respond: func(w http.ResponseWriter) {
	writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
}}

// servePicture sends one picture. The caller was already found to have access to the notebook.
func (h *Handler) servePicture(w http.ResponseWriter, r *http.Request, person viewer, notebook, file string) {
	if !projectsfolder.ValidPictureName(file) {
		writeNotFound(w)
		return
	}
	data, err := h.pictureData(r.Context(), notebook, file, person)
	var refusal *notebookCallError
	switch {
	case refusedAs(err, "not_found"):
		// The same words as for a notebook the caller may not open.
		writeNotFound(w)
		return
	case errors.As(err, &refusal):
		refusal.respond(w)
		return
	case err != nil:
		return // The request ended first.
	}
	writePicture(w, file, data)
}

func writePicture(w http.ResponseWriter, file string, data []byte) {
	w.Header().Set("Content-Type", projectsfolder.PictureContentType(file))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	allowSlowReader(w)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// allowSlowReader gives the browser more than the server's usual time to receive what is written next.
func allowSlowReader(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pictureSendTime))
}

// zipPictures adds the pictures to a notebook's zip, a few at a time. A picture that can't be read is named in a text
// file in the zip. It returns an error when the browser left or the person may no longer open the notebook.
func (h *Handler) zipPictures(ctx context.Context, w http.ResponseWriter, archive *zip.Writer, notebook string, pictures []projectsfolder.Picture, person viewer) error {
	ctx, stop := context.WithCancel(ctx)
	var reading sync.WaitGroup
	defer reading.Wait()
	defer stop()
	type read struct {
		file string
		data []byte
		err  error
	}
	reads := make(chan chan read, zipPicturesAhead-1)
	reading.Go(func() {
		defer close(reads)
		for _, picture := range pictures {
			one := make(chan read, 1)
			select {
			case reads <- one:
			case <-ctx.Done():
				return
			}
			reading.Go(func() {
				if !projectsfolder.ValidPictureName(picture.File) {
					one <- read{file: picture.File, err: errPictureAnswer}
					return
				}
				ctx, cancel := context.WithTimeout(ctx, pictureReadTimeout)
				defer cancel()
				data, err := h.pictureData(ctx, notebook, picture.File, person)
				one <- read{picture.File, data, err}
			})
		}
	})
	var leftOut []string
	sent := 0
	for one := range reads {
		picture := <-one
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !person.fresh().CanOpen(notebook) {
			return missingNoteFile // Not even the names of the rest.
		}
		sent++
		if picture.err != nil {
			leftOut = append(leftOut, picture.file)
			if !onePictureFailed(picture.err) {
				break
			}
			continue
		}
		allowSlowReader(w)
		// A picture is already as small as it gets.
		if err := writeZipEntry(archive, picture.file, zip.Store, time.Time{}, picture.data); err != nil {
			return err
		}
	}
	for _, picture := range pictures[sent:] {
		leftOut = append(leftOut, picture.File)
	}
	if len(leftOut) == 0 {
		return nil
	}
	allowSlowReader(w)
	return writeZipEntry(archive, zipLeftOutFile, zip.Deflate, time.Time{}, []byte("Factory could not read these pictures, so they are not in this download:\n\n"+strings.Join(leftOut, "\n")+"\n"))
}

// onePictureFailed reports whether only this picture can't be read, so the next one may still be.
func onePictureFailed(err error) bool {
	for _, code := range []string{"not_found", "invalid", "unsupported", "picture_too_large", "file_unavailable", errPictureAnswer.code} {
		if refusedAs(err, code) {
			return true
		}
	}
	return false
}
