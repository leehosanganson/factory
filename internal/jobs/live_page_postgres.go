package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var _ LivePageStore = (*PostgresStore)(nil)

const postgresLivePageTimeout = 10 * time.Second

// checkLiveOpen lets live state be kept while the store is open, including while it drains.
func (s *PostgresStore) checkLiveOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	return nil
}

func (s *PostgresStore) LoadLivePage(notebook, page string) (LivePage, bool, error) {
	if err := s.checkLiveOpen(); err != nil {
		return LivePage{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return LivePage{}, false, errors.New("begin PostgreSQL live page read")
	}
	defer tx.Rollback()
	var out LivePage
	var state string
	err = tx.QueryRowContext(ctx, `SELECT rev,state FROM factory_live_pages WHERE notebook=$1 AND page=$2`, notebook, page).Scan(&out.Rev, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return LivePage{}, false, nil
	}
	if err != nil {
		return LivePage{}, false, errors.New("read PostgreSQL live page")
	}
	out.State = json.RawMessage(state)
	rows, err := tx.QueryContext(ctx, `SELECT step FROM factory_live_page_steps WHERE notebook=$1 AND page=$2 ORDER BY rev`, notebook, page)
	if err != nil {
		return LivePage{}, false, errors.New("read PostgreSQL live page steps")
	}
	defer rows.Close()
	for rows.Next() {
		var step string
		if err := rows.Scan(&step); err != nil {
			return LivePage{}, false, errors.New("read PostgreSQL live page steps")
		}
		out.Steps = append(out.Steps, json.RawMessage(step))
	}
	if err := rows.Err(); err != nil {
		return LivePage{}, false, errors.New("read PostgreSQL live page steps")
	}
	return out, true, nil
}

// writeLivePage runs one write of a page's live state. A page of a folder has none any more once its notebook is in the
// database: a write would be answered with success and never be read again. The table lock makes a switch wait for the
// writes before it, as GuardWorkerWrite does, so what was accepted is there when the page is carried to its note.
func (s *PostgresStore) writeLivePage(notebook, page, failed string, typed bool, write func(context.Context, *sql.Tx) error) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return errors.New(failed)
	}
	defer tx.Rollback()
	if !strings.HasPrefix(page, "notes/") {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_notebook_homes IN SHARE MODE`); err != nil {
			return errors.New(failed)
		}
		var retired bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_notebook_homes WHERE notebook=$1 AND
 (home='database' OR state<>'ready' AND NOT EXISTS(SELECT FROM factory_live_pages WHERE notebook=$1 AND page=$2)))`, notebook, page).Scan(&retired); err != nil {
			return errors.New(failed)
		}
		if retired {
			return ErrNotebookNotOnWorker
		}
	} else {
		// Only a switch can make an import undoable, and only an undo takes the notebook away again. So without the flag
		// neither can come between, and typing needs no lock. With it, the row lock makes an undo wait for this write.
		// A page still open from before an undo names a note that a second move does not have.
		var undoable bool
		const home = `SELECT import_undoable FROM factory_notebook_homes WHERE notebook=$1 AND home='database'
 AND EXISTS (SELECT FROM factory_notes WHERE notebook=$1 AND id=$2)`
		note := strings.TrimPrefix(page, "notes/")
		err := tx.QueryRowContext(ctx, home, notebook, note).Scan(&undoable)
		if err == nil && undoable {
			if typed {
				if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_notebook_homes IN ROW EXCLUSIVE MODE`); err != nil {
					return errors.New(failed)
				}
			}
			err = tx.QueryRowContext(ctx, home+` FOR UPDATE`, notebook, note).Scan(&undoable)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotebookNotInDatabase
		}
		if err != nil {
			return errors.New(failed)
		}
		if undoable && typed {
			if err := preventImportUndo(ctx, tx, notebook); err != nil {
				return errors.New(failed)
			}
		}
	}
	if err := write(ctx, tx); err != nil {
		if errors.Is(err, ErrNotFound) {
			return err
		}
		return errors.New(failed)
	}
	if err := tx.Commit(); err != nil {
		return errors.New(failed)
	}
	return nil
}

// pagesAtMove names each note of a notebook as it was called when the notebook came to the database. A name given or
// taken later says nothing about what a folder's page kept.
const pagesAtMove = ` FROM factory_notebook_homes h JOIN factory_notes n ON n.notebook=h.notebook
 JOIN LATERAL (SELECT path,kind FROM factory_note_versions WHERE note_id=n.id AND (kind='import' OR created_us<=h.changed_us) ORDER BY version DESC LIMIT 1) v ON v.kind<>'remove'
 WHERE h.notebook=$1 AND h.home='database' AND n.deleted_us IS NULL`

// unsavedNotes finds the notes whose journal holds more than the saved note, also when no server has them open.
const unsavedNotes = `SELECT substr(page,7) FROM factory_live_pages l WHERE notebook=$1 AND page LIKE 'notes/%'
 AND (rev>(state::json->>'saved_rev')::int OR EXISTS (SELECT 1 FROM factory_live_page_steps s WHERE s.notebook=l.notebook AND s.page=l.page AND s.rev>l.rev))`

func (s *PostgresStore) UnsavedNotes(ctx context.Context, notebook string) ([]string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	return queryNames(ctx, s.db, unsavedNotes, notebook)
}

func (s *PostgresStore) MovedNote(ctx context.Context, notebook, page string) (string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return "", err
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT n.id`+pagesAtMove+` AND v.path=$2`, notebook, page).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *PostgresStore) CarryLivePage(ctx context.Context, ref NoteRef) (string, bool, error) {
	if err := s.checkLiveOpen(); err != nil {
		return "", false, err
	}
	// Nearly every note that is opened has nothing to carry, so the notebook is locked only for one that has.
	var page string
	var kept bool
	err := s.db.QueryRowContext(ctx, `SELECT v.path,EXISTS (SELECT 1 FROM factory_live_pages WHERE notebook=$1 AND page=v.path) OR EXISTS (SELECT 1 FROM factory_live_page_comments WHERE notebook=$1 AND page=v.path)`+pagesAtMove+` AND n.id=$2`, ref.Notebook, ref.ID).Scan(&page, &kept)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil || !kept {
		return page, false, err
	}
	carried := false
	err = s.changeNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		to := "notes/" + ref.ID
		if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM factory_live_pages WHERE notebook=$1 AND page=$2)`, ref.Notebook, to).Scan(&carried); err != nil || !carried {
			return err
		}
		return moveLivePage(ctx, tx, ref.Notebook, page, to)
	})
	return page, carried && err == nil, err
}

func moveLivePage(ctx context.Context, tx *sql.Tx, notebook, page, to string) error {
	for _, statement := range []string{
		`INSERT INTO factory_live_pages(notebook,page,rev,state,updated_at) SELECT notebook,$3,rev,state,updated_at FROM factory_live_pages WHERE notebook=$1 AND page=$2`,
		`INSERT INTO factory_live_page_steps(notebook,page,rev,step) SELECT notebook,$3,rev,step FROM factory_live_page_steps WHERE notebook=$1 AND page=$2`,
		`UPDATE factory_live_page_comments SET page=$3 WHERE notebook=$1 AND page=$2`,
	} {
		if _, err := tx.ExecContext(ctx, statement, notebook, page, to); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM factory_live_pages WHERE notebook=$1 AND page=$2`, notebook, page)
	return err
}

func (s *PostgresStore) SaveLivePageState(notebook, page string, rev int, state json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 0 || !json.Valid(state) {
		return ErrInvalidInput
	}
	return s.writeLivePage(notebook, page, "save PostgreSQL live page", false, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_live_pages(notebook,page,rev,state) VALUES($1,$2,$3,$4) ON CONFLICT(notebook,page) DO UPDATE SET rev=excluded.rev,state=excluded.state,updated_at=clock_timestamp()`, notebook, page, rev, string(state)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM factory_live_page_steps WHERE notebook=$1 AND page=$2 AND (rev>$3 OR rev<=$4)`, notebook, page, rev, rev-LivePageKeptSteps)
		return err
	})
}

func (s *PostgresStore) AppendLivePageStep(notebook, page string, rev int, step json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 1 || !json.Valid(step) {
		return ErrInvalidInput
	}
	return s.writeLivePage(notebook, page, "save PostgreSQL live page step", true, func(ctx context.Context, tx *sql.Tx) error {
		// Pair with the decision's row lock. A step already in flight when the note is removed must not be accepted afterwards.
		result, err := tx.ExecContext(ctx, `INSERT INTO factory_live_page_steps(notebook,page,rev,step) SELECT notebook,page,$1,$2 FROM factory_live_pages WHERE notebook=$3 AND page=$4
 AND ($4 NOT LIKE 'notes/%' OR EXISTS (SELECT 1 FROM factory_notes WHERE notebook=$3 AND id=substr($4,7) AND deleted_us IS NULL FOR SHARE)) ON CONFLICT(notebook,page,rev) DO UPDATE SET step=excluded.step`, rev, string(step), notebook, page)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *PostgresStore) DeleteLivePage(notebook, page string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM factory_live_pages WHERE notebook=$1 AND page=$2`, notebook, page); err != nil {
		return errors.New("delete PostgreSQL live page")
	}
	return nil
}

func (s *PostgresStore) ListLivePageComments(notebook, page string) ([]json.RawMessage, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT comment FROM factory_live_page_comments WHERE notebook=$1 AND page=$2 ORDER BY id`, notebook, page)
	if err != nil {
		return nil, errors.New("list PostgreSQL live page comments")
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var comment string
		if err := rows.Scan(&comment); err != nil {
			return nil, errors.New("read PostgreSQL live page comments")
		}
		out = append(out, json.RawMessage(comment))
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read PostgreSQL live page comments")
	}
	return out, nil
}

func (s *PostgresStore) SaveLivePageComment(notebook, page, id string, comment json.RawMessage) error {
	if !validLivePageComment(notebook, page, id, comment) {
		return ErrInvalidInput
	}
	return s.writeLivePage(notebook, page, "save PostgreSQL live page comment", false, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO factory_live_page_comments(notebook,page,id,comment) VALUES($1,$2,$3,$4) ON CONFLICT(notebook,page,id) DO UPDATE SET comment=excluded.comment,updated_at=clock_timestamp()`, notebook, page, id, string(comment))
		return err
	})
}

func (s *PostgresStore) DeleteLivePageComment(notebook, page, id string) error {
	return s.writeLivePage(notebook, page, "delete PostgreSQL live page comment", false, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM factory_live_page_comments WHERE notebook=$1 AND page=$2 AND id=$3`, notebook, page, id)
		return err
	})
}

func (s *PostgresStore) SaveLiveDelegation(delegation LiveDelegation) error {
	if !validLiveDelegation(delegation) {
		return ErrInvalidInput
	}
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO factory_live_delegations(id,notebook,page,job_id,status,delegation) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(id) DO UPDATE SET notebook=excluded.notebook,page=excluded.page,job_id=excluded.job_id,status=excluded.status,delegation=excluded.delegation,updated_at=clock_timestamp()`,
		delegation.ID, delegation.Notebook, delegation.Page, delegation.JobID, delegation.Status, string(delegation.Delegation)); err != nil {
		return errors.New("save PostgreSQL live delegation")
	}
	return nil
}

func (s *PostgresStore) DeleteLiveDelegation(id string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM factory_live_delegations WHERE id=$1`, id); err != nil {
		return errors.New("delete PostgreSQL live delegation")
	}
	return nil
}

func (s *PostgresStore) ListLiveDelegations() ([]LiveDelegation, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT id,notebook,page,job_id,status,delegation FROM factory_live_delegations ORDER BY id`)
	if err != nil {
		return nil, errors.New("list PostgreSQL live delegations")
	}
	defer rows.Close()
	out := []LiveDelegation{}
	for rows.Next() {
		var delegation LiveDelegation
		var data string
		if err := rows.Scan(&delegation.ID, &delegation.Notebook, &delegation.Page, &delegation.JobID, &delegation.Status, &data); err != nil {
			return nil, errors.New("read PostgreSQL live delegations")
		}
		delegation.Delegation = json.RawMessage(data)
		out = append(out, delegation)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read PostgreSQL live delegations")
	}
	return out, nil
}
