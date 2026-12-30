package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// One row per ticket. Limit each join to the newest matching change, including on a single ticket read.
func threadRows(postgres bool) string {
	replyTime := "y.updated_at"
	if !postgres {
		// SQLite stores UTC RFC3339Nano text. Without the final Z, a shorter
		// fraction sorts before its extensions. Only old replies need this.
		replyTime = `CASE WHEN y.status_changed_at IS NULL THEN rtrim(y.updated_at,'Z') ELSE y.updated_at END`
	}
	return `SELECT t.id,t.submitter,t.created_at,t.completed_at,t.completed_by,COALESCE(t.owner,''),t.owner_changed_by,t.owner_changed_at,t.started_at,COALESCE(t.due_date,''),t.start_date,t.task,t.repository,t.agent,t.priority,t.labels,t.position,t.backlog,t.kept_job_id,t.via,
 t.changed_at,t.changed_by,t.changed_by_kind,
 e.created_at,COALESCE(e.author,''),COALESCE(e.author_kind,''),COALESCE(e.via,''),COALESCE(e.job_id,''),
 COALESCE(c.checked,false),COALESCE(c.checked_by,''),COALESCE(c.checked_by_kind,''),c.checked_at,COALESCE(c.created_by,''),COALESCE(c.created_by_kind,''),c.created_at,c.updated_at,
 COALESCE(r.agent,''),a.status_changed_at,a.updated_at
 FROM factory_threads t
 LEFT JOIN factory_thread_entries e ON e.seq=(SELECT seq FROM factory_thread_entries WHERE thread_id=t.id ORDER BY seq DESC LIMIT 1)
 LEFT JOIN factory_thread_criteria c ON c.id=(SELECT id FROM factory_thread_criteria WHERE thread_id=t.id ORDER BY updated_at DESC,position,id LIMIT 1)
 LEFT JOIN factory_agent_replies r ON r.job_id=(SELECT x.job_id FROM factory_agent_replies x JOIN factory_jobs y ON y.id=x.job_id WHERE x.thread_id=t.id AND y.status='succeeded' ORDER BY y.status_changed_at DESC NULLS LAST,` + replyTime + ` DESC,y.queue_sequence DESC LIMIT 1)
 LEFT JOIN factory_jobs a ON a.id=r.job_id `
}

type threadRow struct {
	ThreadSnapshot
	change     threadChange
	commentJob string
}

func (row *threadRow) scan(rows *sql.Rows) error {
	t := &row.Thread
	var created string
	var completed, completedBy, ownerBy, ownerAt, written, answered sql.NullString
	var field, comment, reply threadChange
	var via string
	var line Criterion
	if err := rows.Scan(&t.ID, &t.Submitter, &created, &completed, &completedBy, &t.Owner, &ownerBy, &ownerAt, startedColumn{&t.StartedAt}, &t.DueDate, &t.StartDate, &t.Task, &t.Repository, &t.Agent, &t.Priority, (*threadLabelsColumn)(&t.Labels), &t.Position, &t.Backlog, &t.KeptJobID, &t.Via,
		microsColumn{&field.at}, &field.by.ID, &field.by.Kind,
		&written, &comment.by.ID, &comment.by.Kind, &via, &row.commentJob,
		&line.Checked, &line.CheckedBy, &line.CheckedByKind, microsColumn{&line.CheckedAt}, &line.createdBy, &line.createdByKind, microsColumn{&line.createdAt}, microsColumn{&line.updatedAt},
		&reply.by.ID, microsColumn{&reply.at}, &answered); err != nil {
		return err
	}
	var err error
	t.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return err
	}
	t.CompletedBy, t.OwnerChangedBy = completedBy.String, ownerBy.String
	if completed.Valid {
		at, err := time.Parse(time.RFC3339Nano, completed.String)
		if err != nil {
			return err
		}
		t.CompletedAt = &at
	}
	if ownerAt.Valid {
		at, err := time.Parse(time.RFC3339Nano, ownerAt.String)
		if err != nil {
			return err
		}
		t.OwnerChangedAt = &at
	}
	row.change.noteCriterion(line)
	row.change.note(field.at, field.by)
	if written.Valid {
		at, err := time.Parse(time.RFC3339Nano, written.String)
		if err != nil {
			return err
		}
		if comment.by.Kind == ChangerPerson {
			comment.by = personOrVia(comment.by.ID, via)
		}
		row.change.note(at, comment.by)
	}
	// A reply from before its status time was stored has the time of its last write, as in statusAt.
	if reply.at.IsZero() && answered.Valid {
		if reply.at, err = time.Parse(time.RFC3339Nano, answered.String); err != nil {
			return err
		}
	}
	row.change.note(reply.at, Changer{ChangerAgent, reply.by.ID})
	return nil
}

// A page and an individual ticket use the same two reads: tickets, then all their runs in membership order.
func readThreadRows(ctx context.Context, tx *sql.Tx, query string, args []any, limit int, postgres bool, pg *PostgresStore) ([]threadRow, bool, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, errors.New("read Thread records")
	}
	defer rows.Close()
	var tickets []threadRow
	index := make(map[string]int)
	var ids []any
	var slots []string
	more := false
	for rows.Next() {
		if len(tickets) == limit {
			more = true
			break
		}
		var item threadRow
		if err := item.scan(rows); err != nil {
			return nil, false, errors.New("decode Thread record")
		}
		item.Thread.JobIDs = []string{}
		index[item.Thread.ID] = len(tickets)
		tickets = append(tickets, item)
		ids = append(ids, item.Thread.ID)
		slots = append(slots, "$"+strconv.Itoa(len(ids)))
	}
	if rows.Close() != nil || rows.Err() != nil {
		return nil, false, errors.New("read Thread records")
	}
	if len(ids) == 0 {
		return nil, false, nil
	}
	query = `SELECT m.thread_id,w.worker_id,w.boot_id,p.stage,p.state,` + strings.TrimPrefix(sqliteSnapshotQuery, "SELECT ") + `LEFT JOIN factory_worker_ownership w ON w.job_id=j.id LEFT JOIN factory_job_progress p ON p.job_id=j.id `
	if postgres {
		query = `SELECT m.thread_id,COALESCE(s.kind,''),COALESCE(s.round,0),j.status='running' AND NOT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=j.id AND lease_until>clock_timestamp()),` + strings.TrimPrefix(pgSnapshotQuery(), "SELECT ") + `LEFT JOIN factory_ticket_steps s ON s.job_id=j.id `
	}
	rows, err = tx.QueryContext(ctx, query+`JOIN factory_thread_jobs m ON m.job_id=j.id WHERE m.thread_id IN (`+strings.Join(slots, ",")+`) ORDER BY m.thread_id,m.position`, ids...)
	if err != nil {
		return nil, false, errors.New("read Thread members")
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var job Snapshot
		if postgres {
			var expired bool
			var step TicketStep
			job, err = scanPostgresSnapshot(memberRow{rows, []any{&id, &step.Kind, &step.Round, &expired}})
			if err == nil && pg != nil && step.Kind != "" {
				// The Board only needs the turn. Detail reads load the full reports below.
				step.JobID, step.State = job.ID, job.Status
				item := &tickets[index[id]]
				item.Steps = append(item.Steps, step)
			}
			if err == nil && pg != nil && (expired || job.Status != StatusRunning) {
				pg.recoveryMu.Lock()
				if expired {
					pg.recoveryNeeded[job.ID] = struct{}{}
				} else {
					delete(pg.recoveryNeeded, job.ID)
				}
				pg.recoveryMu.Unlock()
			}
		} else {
			var worker, boot, stage, state sql.NullString
			job, err = scanSnapshot(memberRow{rows, []any{&id, &worker, &boot, &stage, &state}})
			if worker.Valid && boot.Valid {
				job.Worker = &WorkerSummary{WorkerID: worker.String, BootID: boot.String}
			}
			if stage.Valid && state.Valid {
				job.Progress = &ProgressSummary{Stage: stage.String, State: state.String}
			}
		}
		if err != nil {
			return nil, false, errors.New("decode Thread member")
		}
		item := &tickets[index[id]]
		item.Jobs = append(item.Jobs, job)
		item.Thread.JobIDs = append(item.Thread.JobIDs, job.ID)
	}
	if rows.Err() != nil {
		return nil, false, errors.New("read Thread members")
	}
	for i := range tickets {
		r := &tickets[i]
		r.change.noteThread(r.Thread, r.Jobs, r.commentJob)
		r.change.apply(&r.Thread)
	}
	return tickets, more, nil
}

type memberRow struct {
	rows   *sql.Rows
	prefix []any
}

func (r memberRow) Scan(dest ...any) error { return r.rows.Scan(append(r.prefix, dest...)...) }

func threadMembers(ctx context.Context, tx *sql.Tx, id, principal string, postgres bool) (ThreadSnapshot, error) {
	query := threadRows(postgres) + `WHERE t.id=$1`
	args := []any{id}
	if principal != "" {
		query += ` AND ` + holdsThreadSQL("t", "$2")
		args = append(args, principal)
	}
	items, _, err := readThreadRows(ctx, tx, query, args, 1, postgres, nil)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if len(items) == 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	snapshot := items[0].ThreadSnapshot
	if postgres {
		snapshot.Steps, err = readTicketSteps(ctx, tx, id)
	}
	return snapshot, err
}

func readThreadPage(ctx context.Context, tx *sql.Tx, query string, args []any, sequence uint64, limit int, pg *PostgresStore, recovery func(string) bool) (ThreadPage, error) {
	items, more, err := readThreadRows(ctx, tx, query, args, limit, pg != nil, pg)
	if err != nil {
		return ThreadPage{}, err
	}
	page := ThreadPage{Threads: make([]ThreadSummary, 0, len(items)), SnapshotSequence: sequence, HasMore: more}
	for _, item := range items {
		item.Thread.Status = DeriveThreadStatus(item.Jobs, recovery)
		page.Threads = append(page.Threads, threadSummary(item.ThreadSnapshot))
	}
	if more {
		page.NextSequence = uint64(items[len(items)-1].Thread.Position)
	}
	if err := listCriteriaSummaries(ctx, tx, page.Threads); err != nil {
		return ThreadPage{}, err
	}
	return page, nil
}
