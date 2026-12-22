package restjobs

import (
	"database/sql"
	"errors"
	"time"
)

var _ GoalStore = (*SQLiteStore)(nil)

const sqliteGoalColumns = `id,project,name,description,created_by,created_at,updated_at,closed_at`

type sqliteGoalRow interface {
	Scan(dest ...any) error
}

func scanSQLiteGoal(row sqliteGoalRow) (Goal, error) {
	var goal Goal
	var created, updated string
	var closed sql.NullString
	if err := row.Scan(&goal.ID, &goal.Repository, &goal.Name, &goal.Description, &goal.CreatedBy, &created, &updated, &closed); err != nil {
		return Goal{}, err
	}
	var err error
	if goal.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return Goal{}, err
	}
	if goal.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return Goal{}, err
	}
	if closed.Valid {
		at, parseErr := time.Parse(time.RFC3339Nano, closed.String)
		if parseErr != nil {
			return Goal{}, parseErr
		}
		goal.ClosedAt = &at
	}
	return goal, nil
}

// readSQLiteGoal reads one Goal without taking s.mu, so callers that already hold
// the store lock can use it.
func (s *SQLiteStore) readSQLiteGoal(id string) (Goal, error) {
	goal, err := scanSQLiteGoal(s.db.QueryRow(`SELECT `+sqliteGoalColumns+` FROM factory_goals WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Goal{}, ErrNotFound
	}
	if err != nil {
		return Goal{}, errors.New("read SQLite goal")
	}
	return goal, nil
}

func (s *SQLiteStore) CreateGoal(actor string, input GoalInput) (Goal, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return Goal{}, ErrInvalidInput
	}
	input, err = normalizeGoalInput(input)
	if err != nil {
		return Goal{}, err
	}
	id, err := newGoalID()
	if err != nil {
		return Goal{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return Goal{}, ErrManagerClosed
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM factory_goals`).Scan(&count); err != nil {
		return Goal{}, errors.New("count SQLite goals")
	}
	if count >= MaxGoals {
		return Goal{}, ErrGoalLimit
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.Exec(`INSERT INTO factory_goals(id,project,name,description,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, id, input.Repository, input.Name, input.Description, actor, now, now); err != nil {
		return Goal{}, errors.New("save SQLite goal")
	}
	return s.readSQLiteGoal(id)
}

func (s *SQLiteStore) GetGoal(id string) (Goal, error) {
	if err := s.checkOpen(); err != nil {
		return Goal{}, err
	}
	return s.readSQLiteGoal(id)
}

func (s *SQLiteStore) ListGoals(repository string) ([]Goal, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	query := `SELECT ` + sqliteGoalColumns + ` FROM factory_goals ORDER BY created_at,id`
	args := []any{}
	if repository != "" {
		query = `SELECT ` + sqliteGoalColumns + ` FROM factory_goals WHERE project=? ORDER BY created_at,id`
		args = append(args, repository)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, errors.New("list SQLite goals")
	}
	defer rows.Close()
	goals := []Goal{}
	for rows.Next() {
		goal, scanErr := scanSQLiteGoal(rows)
		if scanErr != nil {
			return nil, errors.New("read SQLite goals")
		}
		goals = append(goals, goal)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read SQLite goals")
	}
	return goals, nil
}

func (s *SQLiteStore) UpdateGoal(id, actor string, operator bool, update GoalUpdate) (Goal, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return Goal{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return Goal{}, ErrManagerClosed
	}
	current, err := s.readSQLiteGoal(id)
	if err != nil {
		return Goal{}, err
	}
	if err := authorizeGoalChange(current.CreatedBy, actor, operator); err != nil {
		return Goal{}, err
	}
	input, err := normalizeGoalInput(GoalInput{Repository: current.Repository, Name: update.Name, Description: update.Description})
	if err != nil {
		return Goal{}, err
	}
	now := time.Now().UTC()
	closedAt := sql.NullString{}
	switch {
	case update.Closed && current.ClosedAt == nil:
		closedAt = sql.NullString{String: now.Format(time.RFC3339Nano), Valid: true}
	case update.Closed && current.ClosedAt != nil:
		closedAt = sql.NullString{String: current.ClosedAt.UTC().Format(time.RFC3339Nano), Valid: true}
	}
	if _, err := s.db.Exec(`UPDATE factory_goals SET name=?,description=?,closed_at=?,updated_at=? WHERE id=?`, input.Name, input.Description, closedAt, now.Format(time.RFC3339Nano), id); err != nil {
		return Goal{}, errors.New("update SQLite goal")
	}
	return s.readSQLiteGoal(id)
}

func (s *SQLiteStore) DeleteGoal(id, actor string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	current, err := s.readSQLiteGoal(id)
	if err != nil {
		return err
	}
	if err := authorizeGoalChange(current.CreatedBy, actor, operator); err != nil {
		return err
	}
	// Foreign keys cascade to the membership rows, so the requests are detached.
	if _, err := s.db.Exec(`DELETE FROM factory_goals WHERE id=?`, id); err != nil {
		return errors.New("delete SQLite goal")
	}
	return nil
}

func (s *SQLiteStore) ListGoalThreadIDs(goalID string) ([]string, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	if _, err := s.GetGoal(goalID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT thread_id FROM factory_goal_threads WHERE goal_id=? ORDER BY thread_id`, goalID)
	if err != nil {
		return nil, errors.New("list SQLite goal requests")
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, errors.New("read SQLite goal requests")
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read SQLite goal requests")
	}
	return ids, nil
}

func (s *SQLiteStore) ThreadGoalID(threadID string) (string, error) {
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	var goalID string
	err := s.db.QueryRow(`SELECT goal_id FROM factory_goal_threads WHERE thread_id=?`, threadID).Scan(&goalID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("read SQLite request goal")
	}
	return goalID, nil
}

// SetThreadGoal runs the Goal checks and the membership write in one transaction,
// under the store lock, so a Goal cannot close or fill between check and write.
func (s *SQLiteStore) SetThreadGoal(actor, threadID, goalID, repository string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	tx, err := s.db.Begin()
	if err != nil {
		return errors.New("begin SQLite request goal change")
	}
	defer tx.Rollback()
	var submitter, owner string
	if err := tx.QueryRow(`SELECT submitter, COALESCE(owner,'') FROM factory_threads WHERE id=?`, threadID).Scan(&submitter, &owner); errors.Is(err, sql.ErrNoRows) || err == nil && !threadOwnerMayChange(actor, operator, submitter, owner) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite request")
	}
	if goalID == "" {
		if _, err := tx.Exec(`DELETE FROM factory_goal_threads WHERE thread_id=?`, threadID); err != nil {
			return errors.New("detach SQLite request goal")
		}
		return commitSQLiteTx(tx, "detach SQLite request goal")
	}
	var project string
	var closed sql.NullString
	if err := tx.QueryRow(`SELECT project,closed_at FROM factory_goals WHERE id=?`, goalID).Scan(&project, &closed); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite goal")
	}
	if project != repository {
		return ErrGoalProjectMismatch
	}
	if closed.Valid {
		return ErrGoalClosed
	}
	var members int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM factory_goal_threads WHERE goal_id=? AND thread_id<>?`, goalID, threadID).Scan(&members); err != nil {
		return errors.New("count SQLite goal requests")
	}
	if members >= MaxGoalRequests {
		return ErrGoalLimit
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.Exec(`INSERT INTO factory_goal_threads(thread_id,goal_id,attached_by,attached_at) VALUES(?,?,?,?) ON CONFLICT(thread_id) DO UPDATE SET goal_id=excluded.goal_id,attached_by=excluded.attached_by,attached_at=excluded.attached_at`, threadID, goalID, actor, now); err != nil {
		return errors.New("attach SQLite request goal")
	}
	return commitSQLiteTx(tx, "attach SQLite request goal")
}

func commitSQLiteTx(tx *sql.Tx, action string) error {
	if err := tx.Commit(); err != nil {
		return errors.New("commit " + action)
	}
	return nil
}
