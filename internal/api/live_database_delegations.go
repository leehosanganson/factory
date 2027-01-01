package restapi

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// databaseResults reads what an agent proposed for a note in the database, as the person who asked for it.
type databaseResults struct {
	h      *Handler
	person string
}

func (r databaseResults) ResultPage(ctx context.Context, notebook, jobID, page string) (projectsfolder.ResultPageText, error) {
	store, ok := r.h.notes.(proposalReader)
	if !ok || !r.h.live.canEdit(r.person) {
		return projectsfolder.ResultPageText{}, projectsfolder.ErrResultMissing
	}
	notes, files, _, err := store.ReviewProposal(ctx, jobID, notebook, r.person)
	if errors.Is(err, sql.ErrNoRows) {
		return projectsfolder.ResultPageText{}, projectsfolder.ErrResultMissing
	}
	if err != nil {
		// The result stays in the database, so it is read again when the database answers.
		return projectsfolder.ResultPageText{}, errLocationUnknown
	}
	id := strings.TrimPrefix(page, liveNotePrefix)
	if slices.ContainsFunc(notes, func(note restjobs.ReviewNote) bool { return note.ID == id && note.Current == nil }) {
		// Someone removed the note while the agent worked.
		return projectsfolder.ResultPageText{}, projectsfolder.ErrResultMissing
	}
	return resultNote(notes, len(files) > 0, id), nil
}

// resultNote is one note on both sides of a proposal. A new name is not a change to the text, so it is left out like a
// change to another note. Many programs save by putting a new file in place of the old one. That arrives as this note
// removed and another one created at its path, and is an edit here, not a removal of every word.
func resultNote(notes []restjobs.ReviewNote, files bool, id string) projectsfolder.ResultPageText {
	page := projectsfolder.ResultPageText{OtherPages: files}
	target := slices.IndexFunc(notes, func(note restjobs.ReviewNote) bool { return note.ID == id && note.Original != nil })
	if target < 0 {
		page.OtherPages = files || len(notes) > 0
		return page
	}
	note := notes[target]
	proposed := note.Proposed
	for i, other := range notes {
		switch {
		case i == target:
		case note.Operation == "remove" && other.Operation == "create" && other.Path == note.Original.Path:
			proposed = other.Proposed
		default:
			page.OtherPages = true
		}
	}
	page.Base = note.Original.Text
	if proposed != nil {
		page.After = *proposed
	}
	page.Changed = page.After != page.Base
	page.OtherPages = page.OtherPages || note.Operation == "rename"
	return page
}

func (r databaseResults) Discard(ctx context.Context, notebook, jobID string) error {
	store, ok := r.h.notes.(interface {
		DropNotes(ctx context.Context, job, notebook string) error
	})
	if !ok {
		return nil
	}
	return store.DropNotes(ctx, jobID, notebook)
}
