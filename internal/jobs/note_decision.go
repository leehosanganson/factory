package restjobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

type NoteDecision struct {
	ID   string `json:"id"`
	Seen string `json:"seen"`
	Pick string `json:"pick"`
}

type NoteReceipt struct {
	Replay    bool           `json:"-"`
	Done      bool           `json:"done"`
	Kept      bool           `json:"kept"`
	Decisions []NoteDecision `json:"decisions"`
	Changed   []string       `json:"changed"`
}

// Keep the ticket version private. Reopening a ticket changes its row even when the latest run is the same.
const decisionTicket = `SELECT t.xmin::text || ':' || j.id || ':' || j.xmin::text FROM factory_threads t
 JOIN factory_thread_jobs m ON m.thread_id=t.id JOIN factory_jobs j ON j.id=m.job_id
 WHERE t.id=$1 ORDER BY m.position DESC LIMIT 1`

var ErrAlreadyDecided = errors.New("proposal already decided")

// The target path alone is ambiguous: a rename can replace a removed note.
func (r ReviewNote) DecisionID() string {
	if r.ID == "" {
		return r.Path
	}
	return r.ID
}

func (r ReviewNote) Seen() string {
	data, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Combined returns the proposed merge and whether a person must choose a side.
func (r ReviewNote) Combined() (*string, bool) {
	switch {
	case r.Occupied != nil:
		return nil, true
	case r.Original == nil:
		if r.Current != nil {
			return nil, true
		}
		return r.Proposed, false
	case r.Current == nil || r.Current.Path != r.Original.Path:
		return nil, true
	case r.Proposed == nil:
		return nil, r.Current.Version != r.Original.Version
	default:
		if text, ok := projectsfolder.MergeNoteText(r.Original.Text, r.Current.Text, *r.Proposed); ok {
			return &text, false
		}
		return nil, true
	}
}

// The home lock serializes the re-read, name checks and final receipt with ordinary edits and competing decisions.
func (s *PostgresStore) DecideProposal(ctx context.Context, notebook, person string, change NoteChange, picks []NoteDecision) (answer NoteReceipt, stale []string, err error) {
	job := change.RunID
	err = s.changeNotebook(ctx, notebook, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('factory_project_access',0))`); err != nil {
			return err
		}
		var gen int64
		var saved *string
		var thread sql.NullString
		var submitter string
		if err := tx.QueryRowContext(ctx, `SELECT s.generation,s.decision,s.thread_id,j.submitter`+reviewSnapshot+` FOR UPDATE OF s`, job, notebook).Scan(&gen, &saved, &thread, &submitter); err != nil {
			return err
		}
		_, read, err := s.workReader(ctx, tx, thread, submitter, notebook)
		if err != nil || !read(person) {
			return sql.ErrNoRows
		}
		if picks == nil {
			return projectsfolder.ErrBadInput
		}
		slices.SortFunc(picks, func(a, b NoteDecision) int { return strings.Compare(a.ID, b.ID) })
		if saved != nil {
			if err := json.Unmarshal([]byte(*saved), &answer); err != nil {
				return err
			}
			answer.Replay = true
			if !slices.Equal(answer.Decisions, picks) {
				return ErrAlreadyDecided
			}
			return nil
		}
		var ticket string
		if thread.Valid {
			if err := tx.QueryRowContext(ctx, decisionTicket, thread.String).Scan(&ticket); err != nil {
				return err
			}
		}
		notes, files, err := loadProposal(ctx, tx, job, gen, notebook)
		if err != nil {
			return err
		}
		var keep []ReviewNote
		keep, stale, err = selectNotes(notes, picks)
		if err == nil && len(stale) == 0 {
			stale, err = applyNotes(ctx, tx, notebook, keep, files, change)
		}
		if err != nil {
			return err
		}
		if len(stale) > 0 {
			return projectsfolder.ErrPageChanged
		}
		answer = NoteReceipt{Done: true, Kept: len(keep) > 0, Decisions: picks, Changed: []string{}}
		for _, n := range keep {
			if n.Proposed != nil {
				answer.Changed = append(answer.Changed, strings.TrimPrefix(n.Path, "pages/"))
			}
		}
		data, err := json.Marshal(struct {
			NoteReceipt
			Ticket string `json:"ticket"`
		}{answer, ticket})
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_note_proposal_pictures SET job_id=NULL,generation=NULL WHERE job_id=$1 AND generation=$2`, job, gen); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE factory_note_snapshots SET decision=$3 WHERE job_id=$1 AND generation=$2`, job, gen, string(data))
		return err
	})
	return
}

func selectNotes(notes []ReviewNote, picks []NoteDecision) (keep []ReviewNote, stale []string, err error) {
	if len(notes) != len(picks) {
		return nil, nil, projectsfolder.ErrBadInput
	}
	byID := map[string]NoteDecision{}
	for _, p := range picks {
		byID[p.ID] = p
	}
	for _, n := range notes {
		p, ok := byID[n.DecisionID()]
		if !ok || p.Seen == "" {
			return nil, nil, projectsfolder.ErrBadInput
		}
		if p.Seen != n.Seen() {
			stale = append(stale, p.ID)
			continue
		}
		text, choice := n.Combined()
		switch {
		case choice && p.Pick == "mine", !choice && p.Pick == "drop":
			continue
		case choice && p.Pick == "agent":
		case !choice && p.Pick == "keep":
			n.Proposed = text
		default:
			return nil, nil, projectsfolder.ErrBadInput
		}
		keep = append(keep, n)
	}
	return
}

func applyNotes(ctx context.Context, tx *sql.Tx, notebook string, keep []ReviewNote, files []NoteFile, change NoteChange) ([]string, error) {
	if len(keep) == 0 {
		return nil, nil
	}
	var touched, ids, moves []string
	for _, r := range keep {
		if r.ID != "" {
			touched = append(touched, r.ID)
		}
		if r.ID != "" && (r.Current == nil || r.Proposed == nil || r.Current.Path != r.Path) {
			moves = append(moves, r.ID)
		}
	}
	// Lock before reading the journal: a step may have landed after the API checkpoint or on another server.
	if _, err := tx.ExecContext(ctx, `SELECT id FROM factory_notes WHERE notebook=$1 AND id=ANY($2) FOR UPDATE`, notebook, touched); err != nil {
		return nil, err
	}
	pending, err := queryNames(ctx, tx, `SELECT substr(page,7) FROM factory_live_pages l WHERE notebook=$1 AND page LIKE 'notes/%' AND substr(page,7)=ANY($2)
 AND (rev>(state::json->>'saved_rev')::int OR EXISTS (SELECT 1 FROM factory_live_page_steps s WHERE s.notebook=l.notebook AND s.page=l.page AND s.rev>l.rev))`, notebook, touched)
	if err != nil || len(pending) > 0 {
		return pending, err
	}
	if err := parkNoteAssets(ctx, tx, notebook, moves); err != nil {
		return nil, err
	}
	for _, r := range keep {
		if r.Current == nil || r.ID == "" {
			continue
		}
		if r.Proposed != nil {
			if r.Current.Path != r.Path {
				ids = append(ids, r.ID)
			}
			continue
		}
		// A rename may take the name of a removed note. Record the removal first.
		n := Note{NoteRef: NoteRef{notebook, r.ID}, Version: r.Current.Version}
		n.Path = r.Current.Path
		if err := removeNote(ctx, tx, n, r.Current.Text, change); err != nil {
			return nil, err
		}
	}
	// Free all outgoing names before testing the final set, including cycles. IDs cannot be page paths.
	if _, err := tx.ExecContext(ctx, `UPDATE factory_notes SET path=id WHERE notebook=$1 AND id=ANY($2)`, notebook, ids); err != nil {
		return nil, err
	}
	names, err := queryNames(ctx, tx, `SELECT path FROM factory_notes WHERE notebook=$1 AND deleted_us IS NULL AND path<>id`, notebook)
	if err != nil {
		return nil, err
	}
	ready, err := readyFileNames(ctx, tx, notebook, NotePicture)
	if err != nil {
		return nil, err
	}
	var stale []string
	shown := map[string]bool{}
	for _, r := range keep {
		if r.Proposed == nil {
			continue
		}
		conflict := false
		if r.Current == nil || r.ID == "" || r.Current.Path != r.Path {
			conflict = checkNoteName(r.Path, names) != nil
			names = append(names, r.Path)
		}
		pictures := projectsfolder.PagePictures(*r.Proposed)
		for _, file := range files {
			if !slices.Contains(pictures, file.Name) {
				continue
			}
			available, checked := shown[file.Name]
			if !checked {
				available = file.checkRoom(ready) == nil
				shown[file.Name] = available
				if available {
					ready = append(ready, file.Name)
				}
			}
			conflict = conflict || !available
		}
		if conflict {
			stale = append(stale, r.DecisionID())
		}
	}
	if len(stale) > 0 {
		return stale, nil
	}
	for _, r := range keep {
		if r.Proposed == nil {
			continue
		}
		n := Note{NoteRef: NoteRef{notebook, r.ID}}
		if r.Current != nil {
			n.Version = r.Current.Version
		}
		if r.ID == "" {
			n.ID = newNoteID()
		} else if r.Current == nil {
			// An explicit agent choice can bring back a removed note without losing its history.
			if err := tx.QueryRowContext(ctx, `UPDATE factory_notes SET path=id,deleted_us=NULL WHERE notebook=$1 AND id=$2 RETURNING version`, notebook, r.ID).Scan(&n.Version); err != nil {
				return nil, err
			}
		}
		if _, err := putNote(ctx, tx, n, r.Path, *r.Proposed, "keep", 0, change); err != nil {
			return nil, err
		}
	}
	if err := restoreNoteAssets(ctx, tx, notebook, moves); err != nil {
		return nil, err
	}
	var publish []NoteFile
	for _, file := range files {
		if !shown[file.Name] {
			continue
		}
		if err := beginNoteFile(ctx, tx, file); err != nil {
			return nil, err
		}
		publish = append(publish, file)
		if err := changedOneFile(tx.ExecContext(ctx, `DELETE FROM factory_note_proposal_pictures WHERE object_key=$1`, file.Key)); err != nil {
			return nil, err
		}
	}
	return nil, makeFilesReady(ctx, tx, publish, "pending")
}
