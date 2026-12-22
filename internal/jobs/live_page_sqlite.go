package restjobs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var _ LivePageStore = (*SQLiteStore)(nil)

func (s *SQLiteStore) LoadLivePage(notebook, page string) (LivePage, bool, error) {
	if err := s.checkOpen(); err != nil {
		return LivePage{}, false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return LivePage{}, false, errors.New("begin SQLite live page read")
	}
	defer tx.Rollback()
	var out LivePage
	var state string
	err = tx.QueryRow(`SELECT rev,state FROM factory_live_pages WHERE notebook=? AND page=?`, notebook, page).Scan(&out.Rev, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return LivePage{}, false, nil
	}
	if err != nil {
		return LivePage{}, false, errors.New("read SQLite live page")
	}
	out.State = json.RawMessage(state)
	rows, err := tx.Query(`SELECT step FROM factory_live_page_steps WHERE notebook=? AND page=? ORDER BY rev`, notebook, page)
	if err != nil {
		return LivePage{}, false, errors.New("read SQLite live page steps")
	}
	defer rows.Close()
	for rows.Next() {
		var step string
		if err := rows.Scan(&step); err != nil {
			return LivePage{}, false, errors.New("read SQLite live page steps")
		}
		out.Steps = append(out.Steps, json.RawMessage(step))
	}
	if err := rows.Err(); err != nil {
		return LivePage{}, false, errors.New("read SQLite live page steps")
	}
	return out, true, nil
}

func (s *SQLiteStore) SaveLivePageState(notebook, page string, rev int, state json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 0 || !json.Valid(state) {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return errors.New("begin SQLite live page save")
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.Exec(`INSERT INTO factory_live_pages(notebook,page,rev,state,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(notebook,page) DO UPDATE SET rev=excluded.rev,state=excluded.state,updated_at=excluded.updated_at`, notebook, page, rev, string(state), now); err != nil {
		return errors.New("save SQLite live page")
	}
	if _, err := tx.Exec(`DELETE FROM factory_live_page_steps WHERE notebook=? AND page=? AND (rev>? OR rev<=?)`, notebook, page, rev, rev-LivePageKeptSteps); err != nil {
		return errors.New("trim SQLite live page steps")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite live page save")
	}
	return nil
}

func (s *SQLiteStore) AppendLivePageStep(notebook, page string, rev int, step json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 1 || !json.Valid(step) {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	result, err := s.db.Exec(`INSERT INTO factory_live_page_steps(notebook,page,rev,step) SELECT notebook,page,?,? FROM factory_live_pages WHERE notebook=? AND page=? ON CONFLICT(notebook,page,rev) DO UPDATE SET step=excluded.step`, rev, string(step), notebook, page)
	if err != nil {
		return errors.New("save SQLite live page step")
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLiteStore) DeleteLivePage(notebook, page string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	if _, err := s.db.Exec(`DELETE FROM factory_live_pages WHERE notebook=? AND page=?`, notebook, page); err != nil {
		return errors.New("delete SQLite live page")
	}
	return nil
}

func (s *SQLiteStore) ListLivePageComments(notebook, page string) ([]json.RawMessage, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT comment FROM factory_live_page_comments WHERE notebook=? AND page=? ORDER BY id`, notebook, page)
	if err != nil {
		return nil, errors.New("list SQLite live page comments")
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var comment string
		if err := rows.Scan(&comment); err != nil {
			return nil, errors.New("read SQLite live page comments")
		}
		out = append(out, json.RawMessage(comment))
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read SQLite live page comments")
	}
	return out, nil
}

func (s *SQLiteStore) SaveLivePageComment(notebook, page, id string, comment json.RawMessage) error {
	if !validLivePageComment(notebook, page, id, comment) {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.Exec(`INSERT INTO factory_live_page_comments(notebook,page,id,comment,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(notebook,page,id) DO UPDATE SET comment=excluded.comment,updated_at=excluded.updated_at`, notebook, page, id, string(comment), now); err != nil {
		return errors.New("save SQLite live page comment")
	}
	return nil
}

func (s *SQLiteStore) DeleteLivePageComment(notebook, page, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	if _, err := s.db.Exec(`DELETE FROM factory_live_page_comments WHERE notebook=? AND page=? AND id=?`, notebook, page, id); err != nil {
		return errors.New("delete SQLite live page comment")
	}
	return nil
}

func (s *SQLiteStore) SaveLiveDelegation(delegation LiveDelegation) error {
	if !validLiveDelegation(delegation) {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.Exec(`INSERT INTO factory_live_delegations(id,notebook,page,job_id,status,delegation,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET notebook=excluded.notebook,page=excluded.page,job_id=excluded.job_id,status=excluded.status,delegation=excluded.delegation,updated_at=excluded.updated_at`,
		delegation.ID, delegation.Notebook, delegation.Page, delegation.JobID, delegation.Status, string(delegation.Delegation), now); err != nil {
		return errors.New("save SQLite live delegation")
	}
	return nil
}

func (s *SQLiteStore) DeleteLiveDelegation(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	if _, err := s.db.Exec(`DELETE FROM factory_live_delegations WHERE id=?`, id); err != nil {
		return errors.New("delete SQLite live delegation")
	}
	return nil
}

func (s *SQLiteStore) ListLiveDelegations() ([]LiveDelegation, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id,notebook,page,job_id,status,delegation FROM factory_live_delegations ORDER BY id`)
	if err != nil {
		return nil, errors.New("list SQLite live delegations")
	}
	defer rows.Close()
	out := []LiveDelegation{}
	for rows.Next() {
		var delegation LiveDelegation
		var data string
		if err := rows.Scan(&delegation.ID, &delegation.Notebook, &delegation.Page, &delegation.JobID, &delegation.Status, &data); err != nil {
			return nil, errors.New("read SQLite live delegations")
		}
		delegation.Delegation = json.RawMessage(data)
		out = append(out, delegation)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read SQLite live delegations")
	}
	return out, nil
}
