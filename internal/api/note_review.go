package restapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type proposalReader interface {
	ReviewProposal(context.Context, string, string) ([]restjobs.ReviewNote, []restjobs.NoteFile, error)
	ReviewPicture(context.Context, string, string, string, bool) (restjobs.NoteFile, error)
}

type noteReviewPage struct {
	projectsfolder.ReviewPage
	Original *restjobs.NoteContent `json:"original"`
	Occupied *restjobs.NoteContent `json:"occupied,omitempty"`
	Current  *restjobs.NoteContent `json:"current"`
	Proposed *string               `json:"proposed"`
	Combined *string               `json:"combined"`
	Choice   bool                  `json:"choice"`
}

type noteReview struct {
	Kept      bool `json:"kept"`
	Truncated bool `json:"truncated"`
	reviewDetails
	Pages    []noteReviewPage         `json:"pages"`
	Pictures []projectsfolder.Picture `json:"pictures"`
}

func reviewPage(ctx context.Context, n restjobs.ReviewNote) (noteReviewPage, error) {
	p := noteReviewPage{Original: n.Original, Current: n.Current, Proposed: n.Proposed}
	p.Path = n.Path
	p.Title = strings.TrimSuffix(path.Base(n.Path), ".md")
	p.Regions = []projectsfolder.ReviewRegion{}
	switch n.Operation {
	case "create":
		p.Status = "added"
	case "remove":
		p.Status = "removed"
	case "rename":
		p.Status = "renamed"
	case "edit":
		p.Status = "changed"
	}
	switch {
	case n.Occupied != nil:
		p.Occupied = n.Occupied
		p.Choice = true
	case n.Original == nil:
		p.Choice = n.Current != nil
		if !p.Choice {
			p.Combined = n.Proposed
		}
	case n.Current == nil || n.Current.Path != n.Original.Path:
		p.Choice = true
	case n.Proposed == nil:
		p.Choice = n.Current.Version != n.Original.Version
	default:
		text, err := projectsfolder.MergeNoteText(ctx, n.Original.Text, n.Current.Text, *n.Proposed)
		if err != nil {
			return noteReviewPage{}, err
		}
		p.Combined, p.Choice = text, text == nil
	}
	return p, nil
}

func (h *Handler) reviewDatabaseResult(w http.ResponseWriter, r *http.Request, route notebookRoute, job restjobs.Snapshot, person viewer) {
	store, ok := h.notes.(proposalReader)
	if !ok {
		writeNotFound(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pictureReadTimeout)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	allowed := func(err error) bool {
		fresh := person.fresh()
		if _, e := fresh.Job(job.ID); e != nil || !fresh.CanOpen(route.name) || errors.Is(err, sql.ErrNoRows) {
			writeNotFound(w)
			return false
		}
		if err != nil {
			writePageAnswer(w, nil, noteFailure(r.Context(), err))
			return false
		}
		return true
	}
	if route.picture != "" {
		if !projectsfolder.ValidPictureName(route.picture) {
			writeNotFound(w)
			return
		}
		file, err := store.ReviewPicture(ctx, job.ID, route.name, route.picture, route.before)
		if err != nil {
			allowed(err)
			return
		}
		if h.config.FileStore == nil || file.Size < 0 || file.Size > projectsfolder.MaxPictureBytes {
			allowed(fileUnavailable("loaded"))
			return
		}
		data, err := readStoredFile(ctx, h.config.FileStore, file.Key, file.Size, file.SHA256)
		if err != nil || !projectsfolder.PictureMatchesName(data, file.Name) {
			err = fileUnavailable("loaded")
		}
		if allowed(err) {
			writePicture(w, file.Name, data)
		}
		return
	}
	notes, files, err := store.ReviewProposal(ctx, job.ID, route.name)
	if err != nil {
		allowed(err)
		return
	}
	review := noteReview{
		reviewDetails: h.reviewDetails(job),
		Pages:         make([]noteReviewPage, len(notes)),
		Pictures:      make([]projectsfolder.Picture, len(files)),
	}
	for i, n := range notes {
		review.Pages[i], err = reviewPage(ctx, n)
		if err != nil {
			allowed(err)
			return
		}
	}
	for i, f := range files {
		review.Pictures[i] = projectsfolder.Picture{File: f.Name, Size: f.Size}
	}
	if allowed(nil) {
		writeJSON(w, http.StatusOK, review)
	}
}
