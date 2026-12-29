package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *SQLiteStore) AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if newOwner != "" {
		newOwner, err = normalizePrincipalID(newOwner)
		if err != nil {
			return ThreadSnapshot{}, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET owner=owner WHERE id=?`, id); err != nil {
		return ThreadSnapshot{}, errors.New("lock SQLite Thread owner")
	} else if count, _ := result.RowsAffected(); count == 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	var submitter, owner string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=?`, id).Scan(&submitter, &owner); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread owner")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	if owner != newOwner {
		stamp := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET started_at=NULL,owner=?,owner_changed_by=?,owner_changed_at=? WHERE id=?`, newOwner, actorID, stamp, id); err != nil {
			return ThreadSnapshot{}, errors.New("persist SQLite Thread owner")
		}
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return ThreadSnapshot{}, err
		}
		if err := s.notifyAssignedTx(ctx, tx, id, actorID, newOwner, false); err != nil {
			return ThreadSnapshot{}, errors.New("persist SQLite Thread assignment notice")
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit SQLite Thread owner")
	}
	return snapshot, nil
}

func (s *PostgresStore) AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if newOwner != "" {
		newOwner, err = normalizePrincipalID(newOwner)
		if err != nil {
			return ThreadSnapshot{}, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	var submitter, owner string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("lock PostgreSQL Thread owner")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	if owner != newOwner {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET started_at=NULL,owner=$1,owner_changed_by=$2,owner_changed_at=clock_timestamp() WHERE id=$3`, newOwner, actorID, id); err != nil {
			return ThreadSnapshot{}, errors.New("persist PostgreSQL Thread owner")
		}
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return ThreadSnapshot{}, err
		}
		if err := s.notifyAssignedTx(ctx, tx, id, actorID, newOwner, true); err != nil {
			return ThreadSnapshot{}, errors.New("persist PostgreSQL Thread assignment notice")
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit PostgreSQL Thread owner")
	}
	return snapshot, nil
}
