package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var _ GoalStore = (*PostgresStore)(nil)

const postgresGoalColumns = `id,project,name,description,created_by,created_at,updated_at,closed_at,owner,due_date`

const postgresGoalTimeout = 10 * time.Second

type postgresGoalRow interface {
	Scan(dest ...any) error
}

func scanPostgresGoal(row postgresGoalRow) (Goal, error) {
	var goal Goal
	var closed sql.NullTime
	if err := row.Scan(&goal.ID, &goal.Repository, &goal.Name, &goal.Description, &goal.CreatedBy, &goal.CreatedAt, &goal.UpdatedAt, &closed, &goal.Owner, &goal.DueDate); err != nil {
		return Goal{}, err
	}
	if closed.Valid {
		at := closed.Time
		goal.ClosedAt = &at
	}
	return goal, nil
}

// lockGoalRow reads one Goal inside tx and holds its row lock until the
// transaction ends, so the permission check and the write are atomic.
func lockGoalRow(ctx context.Context, tx *sql.Tx, id string) (Goal, error) {
	goal, err := scanPostgresGoal(tx.QueryRowContext(ctx, `SELECT `+postgresGoalColumns+` FROM factory_goals WHERE id=$1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Goal{}, ErrNotFound
	}
	if err != nil {
		return Goal{}, errors.New("read PostgreSQL goal")
	}
	return goal, nil
}

func (s *PostgresStore) CreateGoal(actor string, input GoalInput) (Goal, error) {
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
	if err := s.checkAccepting(); err != nil {
		return Goal{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresGoalTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Goal{}, errors.New("begin PostgreSQL goal change")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('factory_goals', 0))`); err != nil {
		return Goal{}, errors.New("lock PostgreSQL goals")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_goals`).Scan(&count); err != nil {
		return Goal{}, errors.New("count PostgreSQL goals")
	}
	if count >= MaxGoals {
		return Goal{}, ErrGoalLimit
	}
	goal, err := scanPostgresGoal(tx.QueryRowContext(ctx, `INSERT INTO factory_goals(id,project,name,description,created_by,owner,due_date) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING `+postgresGoalColumns,
		id, input.Repository, input.Name, input.Description, actor, input.Owner, input.DueDate))
	if err != nil {
		return Goal{}, errors.New("save PostgreSQL goal")
	}
	if err := tx.Commit(); err != nil {
		return Goal{}, errors.New("commit PostgreSQL goal")
	}
	return goal, nil
}

func (s *PostgresStore) GetGoal(id string) (Goal, error) {
	if err := s.checkOpen(); err != nil {
		return Goal{}, err
	}
	goal, err := scanPostgresGoal(s.db.QueryRow(`SELECT `+postgresGoalColumns+` FROM factory_goals WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Goal{}, ErrNotFound
	}
	if err != nil {
		return Goal{}, errors.New("read PostgreSQL goal")
	}
	return goal, nil
}

func (s *PostgresStore) ListGoals(repository string) ([]Goal, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	query := `SELECT ` + postgresGoalColumns + ` FROM factory_goals ORDER BY created_at,id`
	args := []any{}
	if repository != "" {
		query = `SELECT ` + postgresGoalColumns + ` FROM factory_goals WHERE project=$1 ORDER BY created_at,id`
		args = append(args, repository)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, errors.New("list PostgreSQL goals")
	}
	defer rows.Close()
	goals := []Goal{}
	for rows.Next() {
		goal, scanErr := scanPostgresGoal(rows)
		if scanErr != nil {
			return nil, errors.New("read PostgreSQL goals")
		}
		goals = append(goals, goal)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read PostgreSQL goals")
	}
	return goals, nil
}

func (s *PostgresStore) UpdateGoal(id, actor string, operator bool, update GoalUpdate) (Goal, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return Goal{}, ErrNotFound
	}
	if err := s.checkAccepting(); err != nil {
		return Goal{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresGoalTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Goal{}, errors.New("begin PostgreSQL goal change")
	}
	defer tx.Rollback()
	current, err := lockGoalRow(ctx, tx, id)
	if err != nil {
		return Goal{}, err
	}
	input, err := current.applyUpdate(actor, operator, update)
	if err != nil {
		return Goal{}, err
	}
	closedAt := sql.NullTime{}
	if at := current.closedAfter(update, time.Now().UTC()); at != nil {
		closedAt = sql.NullTime{Time: *at, Valid: true}
	}
	goal, err := scanPostgresGoal(tx.QueryRowContext(ctx, `UPDATE factory_goals SET name=$2,description=$3,closed_at=$4,owner=$5,due_date=$6,updated_at=clock_timestamp() WHERE id=$1 RETURNING `+postgresGoalColumns,
		id, input.Name, input.Description, closedAt, input.Owner, input.DueDate))
	if err != nil {
		return Goal{}, errors.New("update PostgreSQL goal")
	}
	if err := tx.Commit(); err != nil {
		return Goal{}, errors.New("commit PostgreSQL goal")
	}
	return goal, nil
}

func (s *PostgresStore) DeleteGoal(id, actor string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return ErrNotFound
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresGoalTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin PostgreSQL goal change")
	}
	defer tx.Rollback()
	current, err := lockGoalRow(ctx, tx, id)
	if err != nil {
		return err
	}
	if !current.CanDelete(actor, operator) {
		return ErrGoalForbidden
	}
	// Foreign keys cascade to the membership rows, so the requests are detached.
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_goals WHERE id=$1`, id); err != nil {
		return errors.New("delete PostgreSQL goal")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit PostgreSQL goal")
	}
	return nil
}

func (s *PostgresStore) ListGoalThreadIDs(goalID string) ([]string, error) {
	if _, err := s.GetGoal(goalID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT thread_id FROM factory_goal_threads JOIN factory_threads t ON t.id=thread_id WHERE t.plan_goal IS NULL AND goal_id=$1 ORDER BY thread_id`, goalID)
	if err != nil {
		return nil, errors.New("list PostgreSQL goal requests")
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, errors.New("read PostgreSQL goal requests")
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read PostgreSQL goal requests")
	}
	return ids, nil
}

func (s *PostgresStore) ThreadGoalID(threadID string) (string, error) {
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	var goalID string
	err := s.db.QueryRow(`SELECT goal_id FROM factory_goal_threads WHERE thread_id=$1`, threadID).Scan(&goalID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("read PostgreSQL request goal")
	}
	return goalID, nil
}

// SetThreadGoal locks the Goal row for the whole change, so closing, deleting
// or filling the Goal waits for this attach to finish.
func (s *PostgresStore) SetThreadGoal(actor, threadID, goalID, repository string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresGoalTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin PostgreSQL request goal change")
	}
	defer tx.Rollback()
	var submitter, owner, planGoal string
	if err := tx.QueryRowContext(ctx, `SELECT submitter, COALESCE(owner,''), COALESCE(plan_goal,'') FROM factory_threads WHERE id=$1 FOR UPDATE`, threadID).Scan(&submitter, &owner, &planGoal); errors.Is(err, sql.ErrNoRows) || err == nil && !threadOwnerMayChange(actor, operator, submitter, owner) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read PostgreSQL request")
	}
	if planGoal != "" && planGoal != goalID {
		return ErrPlanGoal
	}
	if err := markGoalChanged(ctx, tx, threadID, goalID, actor); err != nil {
		return err
	}
	if goalID == "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_goal_threads WHERE thread_id=$1`, threadID); err != nil {
			return errors.New("detach PostgreSQL request goal")
		}
		return commitPostgresGoalTx(tx, "detach PostgreSQL request goal")
	}
	goal, err := lockGoalRow(ctx, tx, goalID)
	if err != nil {
		return err
	}
	if goal.Repository != repository {
		return ErrGoalProjectMismatch
	}
	if goal.ClosedAt != nil {
		return ErrGoalClosed
	}
	var members int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_goal_threads JOIN factory_threads t ON t.id=thread_id WHERE t.plan_goal IS NULL AND goal_id=$1 AND thread_id<>$2`, goalID, threadID).Scan(&members); err != nil {
		return errors.New("count PostgreSQL goal requests")
	}
	if members >= MaxGoalRequests {
		return ErrGoalLimit
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_goal_threads(thread_id,goal_id,attached_by) VALUES($1,$2,$3) ON CONFLICT(thread_id) DO UPDATE SET goal_id=EXCLUDED.goal_id,attached_by=EXCLUDED.attached_by,attached_at=clock_timestamp()`, threadID, goalID, actor); err != nil {
		return errors.New("attach PostgreSQL request goal")
	}
	return commitPostgresGoalTx(tx, "attach PostgreSQL request goal")
}

func commitPostgresGoalTx(tx *sql.Tx, action string) error {
	if err := tx.Commit(); err != nil {
		return errors.New("commit " + action)
	}
	return nil
}
