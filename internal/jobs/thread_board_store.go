package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// sqlBoard is boardOrder over factory_threads. Both stores accept its numbered parameters.
type sqlBoard struct {
	ctx    context.Context
	tx     *sql.Tx
	moving string
}

func (b sqlBoard) next(position int64, above bool) (int64, bool, error) {
	query := `SELECT position FROM factory_threads WHERE position<$1 AND id<>$2 ORDER BY position DESC LIMIT 1`
	if above {
		query = `SELECT position FROM factory_threads WHERE position>$1 AND id<>$2 ORDER BY position LIMIT 1`
	}
	var next int64
	if err := b.tx.QueryRowContext(b.ctx, query, position, b.moving).Scan(&next); errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	} else if err != nil {
		return 0, false, errors.New("read Thread board order")
	}
	return next, true, nil
}

func (b sqlBoard) packedEnd(position int64) (int64, error) {
	query := `SELECT position FROM (SELECT position,LEAD(position) OVER (ORDER BY position DESC) AS following FROM factory_threads WHERE position<=$1 AND id<>$2) ordered
		WHERE following IS NULL OR position-following>$3 ORDER BY position DESC LIMIT 1`
	var end int64
	if err := b.tx.QueryRowContext(b.ctx, query, position, b.moving, threadPositionStep).Scan(&end); err != nil {
		return 0, errors.New("read Thread board room")
	}
	return end, nil
}

func (b sqlBoard) lower(low, high int64) error {
	if _, err := b.tx.ExecContext(b.ctx, `UPDATE factory_threads SET position=position-$1 WHERE position>=$2 AND position<=$3 AND id<>$4`, threadPositionStep, low, high, b.moving); err != nil {
		return errors.New("respace Thread board")
	}
	return nil
}

// moveThreadTx writes the new position of a Thread whose row or table the caller has locked.
func moveThreadTx(ctx context.Context, tx *sql.Tx, id, actor, above, below string, backlog *bool, postgres bool) error {
	if backlog != nil {
		var owner string
		var todo bool
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(owner,''),completed_at IS NULL AND (initial_job_id IS NULL OR `+personalStepSQL(postgres)+`) AND started_at IS NULL FROM factory_threads t WHERE id=$1`, id).Scan(&owner, &todo); err != nil {
			return errors.New("read ticket placement")
		}
		if err := checkWorking(owner, actor, todo, true); err != nil {
			return err
		}
	}
	read := func(threadID string) (int64, error) {
		var position int64
		if err := tx.QueryRowContext(ctx, `SELECT position FROM factory_threads WHERE id=$1`, threadID).Scan(&position); errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		} else if err != nil {
			return 0, errors.New("read Thread position")
		}
		return position, nil
	}
	current, err := read(id)
	if err != nil {
		return err
	}
	var neighbours [2]*int64
	for i, neighbour := range []string{above, below} {
		if neighbour == "" {
			continue
		}
		position, err := read(neighbour)
		if err != nil {
			return err
		}
		neighbours[i] = &position
	}
	position, err := placeOnBoard(sqlBoard{ctx: ctx, tx: tx, moving: id}, current, neighbours[0], neighbours[1])
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET position=$1,backlog=COALESCE($3,backlog) WHERE id=$2`, position, id, backlog); err != nil {
		return errors.New("persist Thread position")
	}
	return nil
}

func setThreadColumn(actor, column, value string) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET `+column+`=$1 WHERE id=$2 AND `+column+`<>$1`, value, id)
		if err != nil {
			return errors.New("persist Thread " + column)
		}
		if changed, _ := result.RowsAffected(); changed == 0 {
			return nil
		}
		return markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actor})
	}
}

func (s *SQLiteStore) SetThreadPriorityAs(id, actorID string, operator bool, priority string) (ThreadSnapshot, error) {
	priority, err := normalizeThreadPriority(priority)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadAs(id, actorID, operator, setThreadColumn(actorID, "priority", priority))
}

func (s *SQLiteStore) SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (ThreadSnapshot, error) {
	labels, err := ParseThreadLabels(labels)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	encoded, err := encodeThreadLabels(labels)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadAs(id, actorID, operator, setThreadColumn(actorID, "labels", encoded))
}

func (s *SQLiteStore) MoveThreadAs(id, actorID string, operator bool, above, below string, backlog *bool) (ThreadSnapshot, error) {
	if err := validateThreadMove(id, above, below, backlog); err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadAs(id, actorID, operator, func(ctx context.Context, tx *sql.Tx, id string) error {
		return moveThreadTx(ctx, tx, id, actorID, above, below, backlog, false)
	})
}

// changeThreadAs runs change on a Thread the actor may change, holding SQLite's one writer lock, so two
// moves never read the same order.
func (s *SQLiteStore) changeThreadAs(id, actorID string, operator bool, change func(context.Context, *sql.Tx, string) error) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET owner=owner WHERE id=?`, id); err != nil {
		return ThreadSnapshot{}, errors.New("lock SQLite Thread")
	} else if count, _ := result.RowsAffected(); count == 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	var submitter, owner string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=?`, id).Scan(&submitter, &owner); err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	if err := change(ctx, tx, id); err != nil {
		return ThreadSnapshot{}, err
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit SQLite Thread")
	}
	return snapshot, nil
}

func (s *PostgresStore) SetThreadPriorityAs(id, actorID string, operator bool, priority string) (ThreadSnapshot, error) {
	priority, err := normalizeThreadPriority(priority)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadAs(id, actorID, operator, false, setThreadColumn(actorID, "priority", priority))
}

func (s *PostgresStore) SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (ThreadSnapshot, error) {
	labels, err := ParseThreadLabels(labels)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	encoded, err := encodeThreadLabels(labels)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadAs(id, actorID, operator, false, setThreadColumn(actorID, "labels", encoded))
}

func (s *PostgresStore) MoveThreadAs(id, actorID string, operator bool, above, below string, backlog *bool) (ThreadSnapshot, error) {
	if err := validateThreadMove(id, above, below, backlog); err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadAs(id, actorID, operator, true, func(ctx context.Context, tx *sql.Tx, id string) error {
		return moveThreadTx(ctx, tx, id, actorID, above, below, backlog, true)
	})
}

// changeThreadAs runs change on a Thread the actor may change, holding its row lock. order also takes the
// admission lock, which every new Thread holds, so moves in any process run one at a time and never race
// a new Thread for a position. The admission lock comes before the row, as in Thread admission.
func (s *PostgresStore) changeThreadAs(id, actorID string, operator, order bool, change func(context.Context, *sql.Tx, string) error) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	if order {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
			return ThreadSnapshot{}, errors.New("lock PostgreSQL admission")
		}
	}
	var submitter, owner string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("lock PostgreSQL Thread")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	if err := change(ctx, tx, id); err != nil {
		return ThreadSnapshot{}, err
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit PostgreSQL Thread")
	}
	return snapshot, nil
}
