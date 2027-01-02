package restapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type reviewDetails struct {
	Agent         string    `json:"agent,omitempty"`
	Run           *ownerRun `json:"run,omitempty"`
	ChecksSkipped bool      `json:"checks_skipped,omitempty"`
}

func (h *Handler) reviewDetails(job restjobs.Snapshot) reviewDetails {
	review := reviewDetails{Agent: agentLabel(job.ClaimedAgent, h.agentStatuses())}
	if evidence := job.Verification; evidence != nil {
		review.Run = projectRun(evidence.Run)
		review.ChecksSkipped = slices.Contains(evidence.Limitations, restjobs.LimitationNotebookChecksSkipped)
	}
	return review
}

type proposalReader interface {
	ReviewProposal(context.Context, string, string, string) ([]restjobs.ReviewNote, []restjobs.NoteFile, *restjobs.NoteReceipt, error)
	ReviewPicture(context.Context, string, string, string, string, bool) (restjobs.NoteFile, error)
}

type noteReviewPage struct {
	projectsfolder.ReviewPage
	ID       string                `json:"id"`
	Seen     string                `json:"seen"`
	Original *restjobs.NoteContent `json:"original"`
	Occupied *restjobs.NoteContent `json:"occupied,omitempty"`
	Current  *restjobs.NoteContent `json:"current"`
	Proposed *string               `json:"proposed"`
	Combined *string               `json:"combined"`
	Choice   bool                  `json:"choice"`
}

type noteReview struct {
	Result    *restjobs.NoteReceipt `json:"result,omitempty"`
	Kept      bool                  `json:"kept"`
	Truncated bool                  `json:"truncated"`
	reviewDetails
	Pages    []noteReviewPage         `json:"pages"`
	Pictures []projectsfolder.Picture `json:"pictures"`
}

func reviewPage(n restjobs.ReviewNote) noteReviewPage {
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
	p.Occupied = n.Occupied
	p.ID, p.Seen = n.DecisionID(), n.Seen()
	p.Combined, p.Choice = n.Combined()
	return p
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
		file, err := store.ReviewPicture(ctx, job.ID, route.name, person.caller.ID, route.picture, route.before)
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
	notes, files, result, err := store.ReviewProposal(ctx, job.ID, route.name, person.caller.ID)
	if err != nil {
		allowed(err)
		return
	}
	review := noteReview{
		reviewDetails: h.reviewDetails(job),
		Result:        result, Kept: result != nil && result.Kept,
		Pages:    make([]noteReviewPage, len(notes)),
		Pictures: make([]projectsfolder.Picture, len(files)),
	}
	for i, n := range notes {
		if ctx.Err() != nil {
			allowed(ctx.Err())
			return
		}
		review.Pages[i] = reviewPage(n)
	}
	for i, f := range files {
		review.Pictures[i] = projectsfolder.Picture{File: f.Name, Size: f.Size}
	}
	if allowed(nil) {
		writeJSON(w, http.StatusOK, review)
	}
}

func (h *Handler) decisionSessions(name string, picks []restjobs.NoteDecision) map[string]*liveSession {
	sessions := map[string]*liveSession{}
	for _, p := range picks {
		if p.Pick != "keep" && p.Pick != "agent" {
			continue
		}
		if live := h.live.lookup(name, liveNotePrefix+p.ID); live != nil {
			sessions[p.ID] = live
		}
	}
	return sessions
}

func (h *Handler) decideDatabaseResult(w http.ResponseWriter, r *http.Request, job restjobs.Snapshot, person viewer) {
	store, ok := h.notes.(interface {
		proposalReader
		DecideProposal(context.Context, string, string, restjobs.NoteChange, []restjobs.NoteDecision) (restjobs.NoteReceipt, []string, error)
	})
	if !ok {
		writeNotFound(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Decisions []restjobs.NoteDecision `json:"decisions"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	name := job.Request.Repository
	change := restjobs.NoteChange{Actor: projectsfolder.ActorFactory, RunID: job.ID, Credits: h.pageCredits(person.caller.ID, job.ClaimedAgent)}
	ctx, cancel := context.WithTimeout(r.Context(), notebookWaitTimeout)
	defer cancel()
	var receipt restjobs.NoteReceipt
	var stale []string
	var err error
	// Only checkpoint notes from this still-open proposal, never arbitrary IDs supplied by a caller.
	if sessions := h.decisionSessions(name, input.Decisions); len(sessions) > 0 {
		var notes []restjobs.ReviewNote
		notes, _, _, err = store.ReviewProposal(ctx, job.ID, name, person.caller.ID)
		for _, n := range notes {
			if live := sessions[n.ID]; live != nil && err == nil {
				_, err = h.checkpointLive(ctx, live, false)
			}
		}
	}
	if err == nil {
		receipt, stale, err = store.DecideProposal(ctx, name, person.caller.ID, change, input.Decisions)
	}
	fresh := person.fresh()
	if _, e := fresh.Job(job.ID); e != nil || !fresh.CanOpen(name) || errors.Is(err, sql.ErrNoRows) {
		writeNotFound(w)
		return
	}
	switch {
	case errors.Is(err, restjobs.ErrAlreadyDecided):
		writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "result_decided", "message": "These changes were already reviewed."}, "result": receipt})
	case len(stale) > 0:
		writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "notes_changed", "message": "Review these notes again."}, "notes": stale})
	case errors.Is(err, projectsfolder.ErrBadInput):
		writeError(w, 400, "invalid_request", "Choose once for each note.")
	case err != nil:
		writePageAnswer(w, nil, noteFailure(r.Context(), err))
	default:
		if receipt.Kept {
			if !receipt.Replay {
				data, _ := json.Marshal(receipt)
				h.linkKept(ctx, job, data)
			}
			_ = h.finishKept(ctx, person, job)
			refresh, stop := context.WithTimeout(context.WithoutCancel(ctx), finishKeptTimeout)
			defer stop()
			h.live.refreshNotebook(refresh, h.pages, name)
			h.threadEvents.notesChanged(name)
		}
		writeJSON(w, 200, receipt)
	}
}
