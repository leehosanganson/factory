package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const unresolved = `SELECT b.blocker_thread_id,b.relation_id FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE b.thread_id=$1 AND t.completed_at IS NULL`

func blockedTx(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (`+unresolved+`)`, id).Scan(&blocked)
	return blocked, err
}

func waitingForTx(ctx context.Context, tx *sql.Tx, id string) ([]BlockerLink, error) {
	rows, err := tx.QueryContext(ctx, unresolved, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var waiting []BlockerLink
	for rows.Next() {
		var link BlockerLink
		if err := rows.Scan(&link.ID, &link.RelationID); err != nil {
			return nil, err
		}
		waiting = append(waiting, link)
	}
	return waiting, rows.Err()
}

func clearPending(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_pending_start WHERE thread_id=$1`, id)
	return err
}

// checkStart gives the clear answer. The factory_guard_blocked_start trigger enforces it, and uses up the waiting start
// once the work really starts.
func checkStart(ctx context.Context, tx *sql.Tx, id string) error {
	blocked, err := blockedTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if blocked {
		return ErrThreadBlocked
	}
	return nil
}
func deferAssignment(ctx context.Context, tx *sql.Tx, id, agent, actor string, start bool) (bool, error) {
	if err := clearPending(ctx, tx, id); err != nil {
		return false, err
	}
	if !start || agent == "" {
		return false, nil
	}
	blocked, err := blockedTx(ctx, tx, id)
	if err != nil || !blocked {
		return false, err
	}
	key, err := newJobID()
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_thread_pending_start(thread_id,agent,requested_by,requested_at,assignment_id,state) VALUES($1,$2,$3,$4,$5,'waiting')`, id, agent, actor, time.Now().UnixMicro(), key)
	return true, err
}
func recordBlockerTx(ctx context.Context, tx *sql.Tx, id, kind, blocker string) error {
	event, err := newJobID()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_thread_blocker_events(id,thread_id,kind,blocker_thread_id,created_at) VALUES($1,$2,$3,$4,$5)`, event, id, kind, blocker, time.Now().UnixMicro())
	return err
}

// releaseTx makes a ticket ready once nothing holds it.
func releaseTx(ctx context.Context, tx *sql.Tx, id string) error {
	if blocked, err := blockedTx(ctx, tx, id); err != nil || blocked {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_pending_start SET state='ready' WHERE thread_id=$1 AND state='waiting'`, id); err != nil {
		return err
	}
	return recordBlockerTx(ctx, tx, id, "unblocked", "")
}

// releaseDependents does the same for every ticket that waited only for a completed one. Many can, and completing holds
// the admission lock, so the number of statements does not grow with them. The factory_blocker_completion trigger tells
// the Board.
func releaseDependents(ctx context.Context, tx *sql.Tx, id string, dialect projectSQL) error {
	if err := recordDependents(ctx, tx, id, BlockerFinished, dialect); err != nil {
		return err
	}
	const free = `SELECT d.thread_id FROM factory_thread_blockers d WHERE d.blocker_thread_id=$1 AND NOT EXISTS (SELECT 1 FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE b.thread_id=d.thread_id AND t.completed_at IS NULL)`
	if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_pending_start SET state='ready' WHERE state='waiting' AND thread_id IN (`+free+`)`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_blocker_events(id,thread_id,kind,created_at) SELECT `+dialect.newID+`,free.thread_id,'unblocked',$2 FROM (`+free+`) free`, id, time.Now().UnixMicro())
	return err
}

// recordDependents notes in every ticket that waits for this one that it finished or was opened again.
func recordDependents(ctx context.Context, tx *sql.Tx, id, kind string, dialect projectSQL) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_blocker_events(id,thread_id,kind,blocker_thread_id,created_at) SELECT `+dialect.newID+`,thread_id,$2,blocker_thread_id,$3 FROM factory_thread_blockers WHERE blocker_thread_id=$1`, id, kind, time.Now().UnixMicro())
	return err
}

// Use the same lock order as admission: the PostgreSQL admission lock (or SQLite writer), then the ticket.
func (s *SQLiteStore) SetBlockerAs(id, target, actor string, operator, add bool) error {
	if !add {
		return s.RemoveBlockersAs(id, []string{target}, actor, operator, nil)
	}
	_, err := s.changeThreadAs(id, actor, operator, addBlocker(s, target, actor))
	return err
}
func (s *SQLiteStore) RemoveBlockersAs(id string, targets []string, actor string, operator bool, expected *BlockerLinks) error {
	_, err := s.changeThreadAs(id, actor, operator, removeBlockers(targets, expected, sqliteProjectSQL))
	return err
}
func (s *PostgresStore) SetBlockerAs(id, target, actor string, operator, add bool) error {
	if !add {
		return s.RemoveBlockersAs(id, []string{target}, actor, operator, nil)
	}
	_, err := s.changeThreadAs(id, actor, operator, true, addBlocker(s, target, actor))
	return err
}
func (s *PostgresStore) RemoveBlockersAs(id string, targets []string, actor string, operator bool, expected *BlockerLinks) error {
	_, err := s.changeThreadAs(id, actor, operator, true, removeBlockers(targets, expected, postgresProjectSQL))
	return err
}

type blockerWriter interface {
	threadMembersTx(context.Context, *sql.Tx, string, string) (ThreadSnapshot, error)
	admitMemberTx(context.Context, *sql.Tx, string, string, string, Request, int) (string, error)
}

// removeBlockers removes any number of links with the same few statements, so neither the time nor the Board tells how
// many there were.
func removeBlockers(targets []string, expected *BlockerLinks, dialect projectSQL) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		waiting, err := waitingForTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if expected != nil && !sameBlockers(waiting, expected.WaitingFor) {
			return ErrBlockersChanged
		}
		ids := make([]string, 0, len(targets))
		for _, target := range targets {
			if relation, ok := strings.CutPrefix(target, "relation-"); ok {
				err := tx.QueryRowContext(ctx, `SELECT blocker_thread_id FROM factory_thread_blockers WHERE thread_id=$1 AND relation_id=$2`, id, relation).Scan(&target)
				if err == sql.ErrNoRows {
					continue
				}
				if err != nil {
					return err
				}
			}
			ids = append(ids, target)
		}
		data, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		listed := ` IN ` + fmt.Sprintf(dialect.list, "$2")
		result, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_blocker_events(id,thread_id,kind,blocker_thread_id,created_at) SELECT `+dialect.newID+`,thread_id,'blocker_removed',blocker_thread_id,$3 FROM factory_thread_blockers WHERE thread_id=$1 AND blocker_thread_id`+listed, id, string(data), time.Now().UnixMicro())
		if err != nil {
			return err
		}
		if removed, err := result.RowsAffected(); err != nil || removed == 0 {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET labels=labels WHERE id=$1 OR id`+listed, id, string(data)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_blockers WHERE thread_id=$1 AND blocker_thread_id`+listed, id, string(data)); err != nil || len(waiting) == 0 {
			return err
		}
		return releaseTx(ctx, tx, id)
	}
}

func addBlocker(s blockerWriter, target, actor string) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_thread_blockers WHERE thread_id=$1 AND blocker_thread_id=$2)`, id, target).Scan(&exists); err != nil || exists {
			return err
		}
		b, err := s.threadMembersTx(ctx, tx, target, "")
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET labels=labels WHERE id=$1 OR id=$2`, id, target); err != nil {
			return err
		}
		t, err := s.threadMembersTx(ctx, tx, id, "")
		if err != nil {
			return err
		}
		if t.Thread.StartedAt != nil || t.Thread.CompletedAt != nil || len(t.Jobs) > 0 || b.Thread.CompletedAt != nil || ThreadRepository(t) != ThreadRepository(b) {
			return ErrBlockerState
		}
		// See MaxBlockers for what dropping a finished link means.
		var links int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_thread_blockers WHERE thread_id=$1`, id).Scan(&links); err != nil {
			return err
		}
		if links >= MaxBlockers {
			result, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_blockers WHERE relation_id=(SELECT b.relation_id FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE b.thread_id=$1 AND t.completed_at IS NOT NULL ORDER BY b.added_at,b.relation_id LIMIT 1)`, id)
			if err != nil {
				return err
			}
			if dropped, err := result.RowsAffected(); err != nil {
				return err
			} else if dropped == 0 {
				return ErrBlockerLimit
			}
		}
		var cycle bool
		if err := tx.QueryRowContext(ctx, `WITH RECURSIVE chain(id) AS (SELECT CAST($1 AS TEXT) UNION SELECT b.blocker_thread_id FROM chain c JOIN factory_thread_blockers b ON b.thread_id=c.id JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE t.completed_at IS NULL) SELECT EXISTS (SELECT 1 FROM chain WHERE id=$2)`, target, id).Scan(&cycle); err != nil {
			return err
		}
		if cycle {
			return ErrBlockerCycle
		}
		key, err := newJobID()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_blockers(thread_id,blocker_thread_id,relation_id,added_by,added_at) VALUES($1,$2,$3,$4,$5)`, id, target, key, actor, time.Now().UnixMicro()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_pending_start SET state='waiting' WHERE thread_id=$1 AND state='ready'`, id); err != nil {
			return err
		}
		return recordBlockerTx(ctx, tx, id, "blocker_added", target)
	}
}

func (s sqlAssetIDs) Blockers(ctx context.Context, ids []string) (map[string]BlockerLinks, error) {
	out := map[string]BlockerLinks{}
	if len(ids) == 0 {
		return out, nil
	}
	list := sqliteProjectSQL.list
	if s.postgres {
		list = postgresProjectSQL.list
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `WITH wanted(id) AS `+fmt.Sprintf(list, "$1")+`
 SELECT b.thread_id,b.blocker_thread_id,b.relation_id,'','' FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE t.completed_at IS NULL AND (b.thread_id IN (SELECT id FROM wanted) OR b.blocker_thread_id IN (SELECT id FROM wanted))
 UNION ALL SELECT thread_id,'','',state,COALESCE(reason,'') FROM factory_thread_pending_start WHERE thread_id IN (SELECT id FROM wanted) ORDER BY 3`, string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, b, key, state, reason string
		if err := rows.Scan(&id, &b, &key, &state, &reason); err != nil {
			return nil, err
		}
		links := out[id]
		if state != "" {
			links.Pending = state != "needs_attention"
			links.Reason = reason
		} else {
			links.WaitingFor = append(links.WaitingFor, BlockerLink{b, key})
			reverse := out[b]
			reverse.Blocks = append(reverse.Blocks, BlockerLink{id, key})
			out[b] = reverse
		}
		out[id] = links
	}
	return out, rows.Err()
}
func (s sqlAssetIDs) BlockerEvents(ctx context.Context, id string) ([]BlockerEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,blocker_thread_id,created_at FROM factory_thread_blocker_events WHERE thread_id=$1 ORDER BY created_at,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []BlockerEvent
	for rows.Next() {
		var event BlockerEvent
		var stamp int64
		if err := rows.Scan(&event.ID, &event.Kind, &event.Blocker, &stamp); err != nil {
			return nil, err
		}
		event.At = time.UnixMicro(stamp).UTC()
		events = append(events, event)
	}
	return events, rows.Err()
}
func (s sqlAssetIDs) ReadyStarts(ctx context.Context) ([]PendingStart, error) {
	// The links decide, not the state, which can lag behind a write of an older Controller.
	rows, err := s.db.QueryContext(ctx, `SELECT p.thread_id,p.agent,p.requested_by,p.assignment_id,COALESCE(w.repository,'') FROM factory_thread_pending_start p JOIN factory_threads w ON w.id=p.thread_id WHERE p.state<>'needs_attention' AND NOT EXISTS (SELECT 1 FROM factory_thread_blockers b JOIN factory_threads t ON t.id=b.blocker_thread_id WHERE b.thread_id=p.thread_id AND t.completed_at IS NULL) ORDER BY p.requested_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var starts []PendingStart
	for rows.Next() {
		var p PendingStart
		if err := rows.Scan(&p.ThreadID, &p.Agent, &p.RequestedBy, &p.AssignmentID, &p.Repository); err != nil {
			return nil, err
		}
		starts = append(starts, p)
	}
	return starts, rows.Err()
}
func (s *SQLiteStore) ReleaseStart(p PendingStart, reason string) error {
	_, err := s.changeThreadAs(p.ThreadID, p.RequestedBy, true, releaseStart(s, &s.projectAdmin, p, reason, false))
	return err
}
func (s *PostgresStore) ReleaseStart(p PendingStart, reason string) error {
	_, err := s.changeThreadAs(p.ThreadID, p.RequestedBy, true, true, releaseStart(s, &s.projectAdmin, p, reason, true))
	return err
}

// releaseStart runs under the admission lock. Access and the account can have changed while it waited for that lock, so
// it asks again here. Access then stays as it is until the start is saved, see lockProjectAccess.
func releaseStart(s blockerWriter, admin *projectAdmin, p PendingStart, reason string, postgres bool) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_thread_pending_start WHERE thread_id=$1 AND assignment_id=$2 AND agent=$3 AND requested_by=$4 AND state<>'needs_attention')`, id, p.AssignmentID, p.Agent, p.RequestedBy).Scan(&current); err != nil || !current {
			return err
		}
		if blocked, err := blockedTx(ctx, tx, id); err != nil || blocked {
			return err
		}
		if postgres {
			if _, err := tx.ExecContext(ctx, lockProjectAccess); err != nil {
				return err
			}
		}
		snapshot, err := s.threadMembersTx(ctx, tx, id, "")
		if err != nil {
			return err
		}
		t := snapshot.Thread
		if t.CompletedAt != nil || t.StartedAt != nil || len(snapshot.Jobs) > 0 || t.Agent != p.Agent {
			return clearPending(ctx, tx, id)
		}
		_, canOpen, err := admin.threadReader(ctx, tx, id, postgres)
		if err != nil {
			return err
		}
		if !t.GitHub.accepts(p.IssueVersion) {
			reason = CannotStart
		}
		if !canOpen(p.RequestedBy) || !admin.people.Load().mayStart(p.RequestedBy, t.Submitter, t.Owner) {
			reason = CannotStart
		}
		if reason != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_pending_start SET state='needs_attention',reason=$2 WHERE thread_id=$1`, id, reason); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE factory_threads SET labels=labels WHERE id=$1`, id)
			return err
		}
		_, err = s.admitMemberTx(ctx, tx, id, p.RequestedBy, p.RequestedBy, ticketRequest(t.Repository, t.Task, t.Agent), 1)
		return err
	}
}
