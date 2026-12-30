package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var (
	ErrNotPlain     = errors.New("ticket is complete or has a run")
	ErrOwnedByOther = errors.New("ticket belongs to someone else")
)

func checkWorking(owner, actor string, plain, working bool) error {
	if !plain {
		return ErrNotPlain
	}
	if working && owner != "" && owner != actor {
		return ErrOwnedByOther
	}
	return nil
}

func (m *LocalManager) SetThreadWorkingAs(id, actorID string, operator, working bool, issueVersion ...string) (ThreadSnapshot, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.changeThreadLocked(id, actorID, operator)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := checkWorking(t.owner, actorID, t.completedAt == nil && len(t.jobIDs) == 0, working); err != nil {
		return ThreadSnapshot{}, err
	}
	if working && m.blocked(t) {
		return ThreadSnapshot{}, ErrThreadBlocked
	}
	if working {
		if err := t.reviewIssue(issueVersion); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	if working != (t.startedAt != nil) {
		t.backlog = false
		t.startedAt = nil
		if working {
			m.startedLocked(t)
			now := nextOwnerChange(t.ownerAt)
			t.startedAt = &now
			t.owner, t.ownerBy, t.ownerAt = actorID, actorID, &now
		}
		t.mark(Changer{ChangerPerson, actorID})
		m.touchThreadLocked(id)
	}
	return m.threadSnapshotLocked(t), nil
}

type startedColumn struct{ dest **time.Time }

func (c startedColumn) Scan(value any) error {
	var stamp sql.NullInt64
	if err := stamp.Scan(value); err != nil {
		return err
	}
	if stamp.Valid {
		started := time.UnixMicro(stamp.Int64).UTC()
		*c.dest = &started
	}
	return nil
}

func (s *SQLiteStore) SetThreadWorkingAs(id, actorID string, operator, working bool, issueVersion ...string) (ThreadSnapshot, error) {
	return s.changeThreadAs(id, actorID, operator, setWorking(actorID, working, false, issueVersion))
}

func (s *PostgresStore) SetThreadWorkingAs(id, actorID string, operator, working bool, issueVersion ...string) (ThreadSnapshot, error) {
	return s.changeThreadAs(id, actorID, operator, working, setWorking(actorID, working, true, issueVersion))
}

// changeThreadAs holds the ticket lock through the ownership check and the write. A start is recorded as the owner's
// own choice, also when they were the owner already, so an earlier owner change can no longer be undone after a stop.
func setWorking(actor string, working, postgres bool, issueVersion []string) func(context.Context, *sql.Tx, string) error {
	actor = strings.TrimSpace(actor)
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		var owner string
		var plain, started bool
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(owner,''),completed_at IS NULL AND initial_job_id IS NULL,started_at IS NOT NULL FROM factory_threads WHERE id=$1`, id).Scan(&owner, &plain, &started); err != nil {
			return errors.New("read ticket start")
		}
		if err := checkWorking(owner, actor, plain, working); err != nil {
			return err
		}
		if working {
			if err := reviewIssueTx(ctx, tx, id, issueVersion); err != nil {
				return err
			}
			if err := checkStart(ctx, tx, id); err != nil {
				return err
			}
		}
		if working == started {
			return nil
		}
		var err error
		if working {
			now := time.Now().UTC()
			var changed any = now
			if !postgres {
				changed = now.Format(time.RFC3339Nano)
			}
			_, err = tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=$1,owner=$2,owner_changed_by=$2,owner_changed_at=$3 WHERE id=$4`, now.UnixMicro(), actor, changed, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL WHERE id=$1`, id)
		}
		if err != nil {
			return errors.New("persist ticket start")
		}
		return markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actor})
	}
}
