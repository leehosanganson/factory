package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Clearing an owner leaves a change record. Only a ticket with no choice yet
// takes the person behind a new run. This self-assignment needs no notice.
func (t *threadRecord) recordStarter(person string, at time.Time) {
	if person != "" && t.owner == "" && t.ownerAt == nil {
		t.owner, t.ownerBy, t.ownerAt = person, person, &at
	}
}

func recordStarterTx(ctx context.Context, tx *sql.Tx, id, person string, postgres bool) error {
	if person == "" {
		return nil
	}
	var stamp any = time.Now().UTC()
	if !postgres {
		stamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET owner=$1,owner_changed_by=$1,owner_changed_at=$2 WHERE id=$3 AND COALESCE(owner,'')='' AND owner_changed_at IS NULL`, person, stamp, id); err != nil {
		return errors.New("record ticket starter")
	}
	return nil
}

func (s *SQLiteStore) AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	return s.AssignThreadOwnerWithBacklogAs(id, actorID, operator, newOwner, nil, shown...)
}

func (s *SQLiteStore) AssignThreadOwnerWithBacklogAs(id, actorID string, operator bool, newOwner string, backlog *bool, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	change, err := newOwnerChange(newOwner, shown)
	change.backlog = backlog
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadOwner(id, actorID, operator, change)
}

func (s *SQLiteStore) RestoreThreadOwnerAs(id, actorID string, operator bool, earlier OwnerChoice, revision int64, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	change, err := ownerRestore(earlier, revision, shown)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadOwner(id, actorID, operator, change)
}

func (s *SQLiteStore) applyOwnerTx(ctx context.Context, tx *sql.Tx, current Thread, actorID string, change ownerChange) error {
	id, owner := current.ID, current.Owner
	if change.changes(current) {
		if owner != change.Owner {
			if err := clearPending(ctx, tx, id); err != nil {
				return err
			}
		}
		stamp := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET started_at=NULL,owner=$1,owner_changed_by=CASE WHEN $2 THEN $3 END,owner_changed_at=CASE WHEN $2 THEN $4 END WHERE id=$5`, change.Owner, change.Chosen, actorID, stamp, id); err != nil {
			return errors.New("persist SQLite Thread owner")
		}
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return err
		}
		if err := s.notifyAssignedTx(ctx, tx, id, actorID, change.Owner, false); err != nil {
			return errors.New("persist SQLite Thread assignment notice")
		}
	}
	return nil
}

func (s *SQLiteStore) changeThreadOwner(id, actorID string, operator bool, change ownerChange) (ThreadSnapshot, error) {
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
	current, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := change.check(current, actorID); err != nil {
		return ThreadSnapshot{}, err
	}
	if change.backlog != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=$1 WHERE id=$2`, *change.backlog, id); err != nil {
			return ThreadSnapshot{}, errors.New("persist ticket placement")
		}
	}
	if err := s.applyOwnerTx(ctx, tx, current.Thread, actorID, change); err != nil {
		return ThreadSnapshot{}, err
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	snapshot.EarlierOwner = current.Thread.ownerChoice()
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit SQLite Thread owner")
	}
	return snapshot, nil
}

func (s *PostgresStore) AssignThreadOwnerAs(id, actorID string, operator bool, newOwner string, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	return s.AssignThreadOwnerWithBacklogAs(id, actorID, operator, newOwner, nil, shown...)
}

func (s *PostgresStore) AssignThreadOwnerWithBacklogAs(id, actorID string, operator bool, newOwner string, backlog *bool, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	change, err := newOwnerChange(newOwner, shown)
	change.backlog = backlog
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadOwner(id, actorID, operator, change)
}

func (s *PostgresStore) RestoreThreadOwnerAs(id, actorID string, operator bool, earlier OwnerChoice, revision int64, shown ...*ShownAssignment) (ThreadSnapshot, error) {
	change, err := ownerRestore(earlier, revision, shown)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.changeThreadOwner(id, actorID, operator, change)
}

func (s *PostgresStore) applyOwnerTx(ctx context.Context, tx *sql.Tx, current Thread, actorID string, change ownerChange) error {
	id, owner := current.ID, current.Owner
	if change.changes(current) {
		if owner != change.Owner {
			if err := clearPending(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET started_at=NULL,owner=$1,owner_changed_by=CASE WHEN $3 THEN $2::text END,owner_changed_at=CASE WHEN $3 THEN clock_timestamp() END WHERE id=$4`, change.Owner, actorID, change.Chosen, id); err != nil {
			return errors.New("persist PostgreSQL Thread owner")
		}
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return err
		}
		if err := s.notifyAssignedTx(ctx, tx, id, actorID, change.Owner, true); err != nil {
			return errors.New("persist PostgreSQL Thread assignment notice")
		}
	}
	return nil
}

func (s *PostgresStore) changeThreadOwner(id, actorID string, operator bool, change ownerChange) (ThreadSnapshot, error) {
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
	var submitter, owner string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("lock PostgreSQL Thread owner")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	}
	current, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := change.check(current, actorID); err != nil {
		return ThreadSnapshot{}, err
	}
	if change.backlog != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=$1 WHERE id=$2`, *change.backlog, id); err != nil {
			return ThreadSnapshot{}, errors.New("persist ticket placement")
		}
	}
	if err := s.applyOwnerTx(ctx, tx, current.Thread, actorID, change); err != nil {
		return ThreadSnapshot{}, err
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	snapshot.EarlierOwner = current.Thread.ownerChoice()
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit PostgreSQL Thread owner")
	}
	return snapshot, nil
}
