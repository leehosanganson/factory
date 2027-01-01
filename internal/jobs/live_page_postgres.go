package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

func (s *PostgresStore) CarryLivePage(ctx context.Context, page string, ref NoteRef) (bool, error) {
	if err := s.checkLiveOpen(); err != nil {
		return false, err
	}
	// Nearly every note that is opened has nothing to carry, so the notebook is locked only for one that has.
	var kept bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_live_pages WHERE notebook=$1 AND page=$2) OR EXISTS (SELECT 1 FROM factory_live_page_comments WHERE notebook=$1 AND page=$2)`, ref.Notebook, page).Scan(&kept); err != nil || !kept {
		return false, err
	}
	carried := false
	err := s.changeNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		to := "notes/" + ref.ID
		// The lock keeps back a step that is still being accepted for the old page. Afterwards its page is gone and it is refused.
		if _, err := tx.ExecContext(ctx, `SELECT 1 FROM factory_live_pages WHERE notebook=$1 AND page=$2 FOR UPDATE`, ref.Notebook, page); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM factory_live_pages WHERE notebook=$1 AND page=$2)`, ref.Notebook, to).Scan(&carried); err != nil || !carried {
			return err
		}
		for _, statement := range []string{
			`INSERT INTO factory_live_pages(notebook,page,rev,state) SELECT notebook,$3,rev,state FROM factory_live_pages WHERE notebook=$1 AND page=$2`,
			`INSERT INTO factory_live_page_steps(notebook,page,rev,step) SELECT notebook,$3,rev,step FROM factory_live_page_steps WHERE notebook=$1 AND page=$2`,
			`UPDATE factory_live_page_comments SET page=$3 WHERE notebook=$1 AND page=$2`,
		} {
			if _, err := tx.ExecContext(ctx, statement, ref.Notebook, page, to); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM factory_live_pages WHERE notebook=$1 AND page=$2`, ref.Notebook, page)
		return err
	})
	return carried && err == nil, err
}

func (s *PostgresStore) SaveLivePageState(notebook, page string, rev int, state json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 0 || !json.Valid(state) {
		return ErrInvalidInput
	}
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin PostgreSQL live page save")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_live_pages(notebook,page,rev,state) VALUES($1,$2,$3,$4) ON CONFLICT(notebook,page) DO UPDATE SET rev=excluded.rev,state=excluded.state,updated_at=clock_timestamp()`, notebook, page, rev, string(state)); err != nil {
		return errors.New("save PostgreSQL live page")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_live_page_steps WHERE notebook=$1 AND page=$2 AND (rev>$3 OR rev<=$4)`, notebook, page, rev, rev-LivePageKeptSteps); err != nil {
		return errors.New("trim PostgreSQL live page steps")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit PostgreSQL live page save")
	}
	return nil
}

func (s *PostgresStore) AppendLivePageStep(notebook, page string, rev int, step json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 1 || !json.Valid(step) {
		return ErrInvalidInput
	}
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	// Pair with the decision's row lock. A step already in flight when the note is removed must not be accepted afterwards.
	result, err := s.db.ExecContext(ctx, `INSERT INTO factory_live_page_steps(notebook,page,rev,step) SELECT notebook,page,$1,$2 FROM factory_live_pages WHERE notebook=$3 AND page=$4
 AND ($4 NOT LIKE 'notes/%' OR EXISTS (SELECT 1 FROM factory_notes WHERE notebook=$3 AND id=substr($4,7) AND deleted_us IS NULL FOR SHARE)) ON CONFLICT(notebook,page,rev) DO UPDATE SET step=excluded.step`, rev, string(step), notebook, page)
	if err != nil {
		return errors.New("save PostgreSQL live page step")
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return ErrNotFound
	}
	return nil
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
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO factory_live_page_comments(notebook,page,id,comment) VALUES($1,$2,$3,$4) ON CONFLICT(notebook,page,id) DO UPDATE SET comment=excluded.comment,updated_at=clock_timestamp()`, notebook, page, id, string(comment)); err != nil {
		return errors.New("save PostgreSQL live page comment")
	}
	return nil
}

func (s *PostgresStore) DeleteLivePageComment(notebook, page, id string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresLivePageTimeout)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM factory_live_page_comments WHERE notebook=$1 AND page=$2 AND id=$3`, notebook, page, id); err != nil {
		return errors.New("delete PostgreSQL live page comment")
	}
	return nil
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
