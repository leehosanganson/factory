package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// AssignThreadDatesAs sets or clears a Thread's due date, and its start date when it is given, in SQLite. The actor rules match the owner label.
func (s *SQLiteStore) AssignThreadDatesAs(id, actorID string, operator bool, dueDate string, startDate *string) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := normalizeThreadDates(dueDate, startDate); err != nil {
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
		return ThreadSnapshot{}, errors.New("lock SQLite Thread due date")
	} else if count, _ := result.RowsAffected(); count == 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	var submitter, owner, due, start string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),COALESCE(due_date,''),start_date FROM factory_threads WHERE id=?`, id).Scan(&submitter, &owner, &due, &start); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread due date")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	oldStart := start
	if start, err = newStartDate(dueDate, startDate, start); err != nil {
		return ThreadSnapshot{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET due_date=?,start_date=? WHERE id=?`, dueDate, start, id); err != nil {
		return ThreadSnapshot{}, errors.New("persist SQLite Thread due date")
	}
	if due != dueDate || oldStart != start {
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit SQLite Thread due date")
	}
	return snapshot, nil
}

// AssignThreadDatesAs sets or clears a Thread's due date, and its start date when it is given, in PostgreSQL. The actor rules match the owner label.
func (s *PostgresStore) AssignThreadDatesAs(id, actorID string, operator bool, dueDate string, startDate *string) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := normalizeThreadDates(dueDate, startDate); err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	var submitter, owner, due, start string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),COALESCE(due_date,''),start_date FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner, &due, &start); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("lock PostgreSQL Thread due date")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	oldStart := start
	if start, err = newStartDate(dueDate, startDate, start); err != nil {
		return ThreadSnapshot{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET due_date=$1,start_date=$2 WHERE id=$3`, dueDate, start, id); err != nil {
		return ThreadSnapshot{}, errors.New("persist PostgreSQL Thread due date")
	}
	if due != dueDate || oldStart != start {
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit PostgreSQL Thread due date")
	}
	return snapshot, nil
}
