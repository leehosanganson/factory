package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *SQLiteStore) ListThreads(ctx context.Context, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{}, before, snapshotSequence, limit)
}

func (s *SQLiteStore) ListThreadsForPrincipal(ctx context.Context, principalID string, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadPage{}, err
	}
	return s.listThreads(ctx, threadFilter{holder: principalID}, before, snapshotSequence, limit)
}

// ListThreadsForRepositories filters Threads to the given project aliases before paging.
func (s *SQLiteStore) ListThreadsForRepositories(ctx context.Context, repositories []string, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{projects: projectSet(repositories)}, before, snapshotSequence, limit)
}

// GetThreadForRepositories returns a Thread only when its first Job names one of
// the project aliases; anything else is the same not-found result.
func (s *SQLiteStore) GetThreadForRepositories(id string, repositories []string) (ThreadSnapshot, error) {
	if err := s.checkOpen(); err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread")
	}
	defer tx.Rollback()
	var alias sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(j.request_json,'$.repository'),NULLIF(t.repository,'')) FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE t.id=?`, id).Scan(&alias)
	if errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread project")
	}
	if !alias.Valid || !(threadFilter{projects: projectSet(repositories)}).matchesProject(alias.String) {
		return ThreadSnapshot{}, ErrNotFound
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("finish SQLite Thread read")
	}
	return snapshot, nil
}

func (s *SQLiteStore) listThreads(ctx context.Context, filter threadFilter, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	if err := validateThreadPageRequest(ctx, before, snapshotSequence, limit); err != nil {
		return ThreadPage{}, err
	}
	if err := s.checkOpen(); err != nil {
		return ThreadPage{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadPage{}, errors.New("begin SQLite Thread listing")
	}
	defer tx.Rollback()
	if snapshotSequence == 0 {
		if err := tx.QueryRowContext(ctx, `SELECT MAX(COALESCE((SELECT MAX(queue_sequence) FROM factory_jobs),0),COALESCE((SELECT MAX(list_sequence) FROM factory_threads),0))`).Scan(&snapshotSequence); err != nil {
			return ThreadPage{}, errors.New("read SQLite Thread listing snapshot")
		}
	}
	// Rows are ordered by board position. The admission position, which a Thread created without a run keeps
	// itself and any other Thread takes from its first Job, only decides what the snapshot includes.
	query := `SELECT t.id,t.position FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE COALESCE(t.list_sequence,j.queue_sequence)<=?`
	args := []any{snapshotSequence}
	if before != 0 {
		query += ` AND t.position<?`
		args = append(args, before)
	}
	if filter.holder != "" {
		query += ` AND ` + holdsThreadSQL("t", "?")
		args = append(args, filter.holder)
	}
	if filter.projects != nil {
		if len(filter.projects) == 0 {
			query += ` AND 0`
		} else {
			marks := make([]string, 0, len(filter.projects))
			for alias := range filter.projects {
				marks = append(marks, "?")
				args = append(args, alias)
			}
			query += ` AND COALESCE(json_extract(j.request_json,'$.repository'),NULLIF(t.repository,'')) IN (` + strings.Join(marks, ",") + `)`
		}
	}
	query += ` ORDER BY t.position DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return ThreadPage{}, errors.New("read SQLite Thread listing")
	}
	type item struct {
		id       string
		position uint64
	}
	items := make([]item, 0, limit+1)
	for rows.Next() {
		var value item
		if err := rows.Scan(&value.id, &value.position); err != nil {
			rows.Close()
			return ThreadPage{}, errors.New("decode SQLite Thread listing")
		}
		items = append(items, value)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ThreadPage{}, errors.New("read SQLite Thread listing")
	}
	if err := rows.Close(); err != nil {
		return ThreadPage{}, errors.New("close SQLite Thread listing")
	}
	page := ThreadPage{Threads: make([]ThreadSummary, 0, limit), SnapshotSequence: snapshotSequence, HasMore: len(items) > limit}
	if page.HasMore {
		items = items[:limit]
	}
	for _, item := range items {
		snapshot, err := s.threadSnapshotTx(ctx, tx, item.id, "")
		if err != nil {
			return ThreadPage{}, err
		}
		page.Threads = append(page.Threads, threadSummary(snapshot))
		page.NextSequence = item.position
	}
	if !page.HasMore {
		page.NextSequence = 0
	}
	if err := tx.Commit(); err != nil {
		return ThreadPage{}, errors.New("finish SQLite Thread listing")
	}
	return page, nil
}

func (s *SQLiteStore) AdmitThreadJobAs(threadID, key, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	return addThreadJobSQLite(context.Background(), s.db, s.config, threadID, key, principalID, request)
}

func (s *SQLiteStore) threadSnapshotTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	query := `SELECT id,submitter,created_at,completed_at,completed_by,COALESCE(owner,''),owner_changed_by,owner_changed_at,COALESCE(due_date,''),task,repository,agent,priority,labels,position FROM factory_threads WHERE id=?`
	args := []any{id}
	if principalID != "" {
		query += ` AND ` + holdsThreadSQL("factory_threads", "?")
		args = append(args, principalID)
	}
	var thread Thread
	var createdAt string
	var completedAt, completedBy, ownerBy, ownerAt sql.NullString
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&thread.ID, &thread.Submitter, &createdAt, &completedAt, &completedBy, &thread.Owner, &ownerBy, &ownerAt, &thread.DueDate, &thread.Task, &thread.Repository, &thread.Agent, &thread.Priority, (*threadLabelsColumn)(&thread.Labels), &thread.Position); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread record")
	}
	var err error
	thread.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return ThreadSnapshot{}, errors.New("decode SQLite Thread timestamp")
	}
	if completedBy.Valid {
		thread.CompletedBy = completedBy.String
	}
	if completedAt.Valid {
		completed, parseErr := time.Parse(time.RFC3339Nano, completedAt.String)
		if parseErr != nil {
			return ThreadSnapshot{}, errors.New("decode SQLite Thread completion timestamp")
		}
		thread.CompletedAt = &completed
	}
	thread.OwnerChangedBy = ownerBy.String
	if ownerAt.Valid {
		changed, parseErr := time.Parse(time.RFC3339Nano, ownerAt.String)
		if parseErr != nil {
			return ThreadSnapshot{}, errors.New("decode SQLite Thread owner timestamp")
		}
		thread.OwnerChangedAt = &changed
	}
	rows, err := tx.QueryContext(ctx, `SELECT job_id FROM factory_thread_jobs WHERE thread_id=? ORDER BY position`, id)
	if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread membership")
	}
	var jobIDs []string
	for rows.Next() {
		var jobID string
		if err := rows.Scan(&jobID); err != nil {
			rows.Close()
			return ThreadSnapshot{}, errors.New("scan SQLite Thread membership")
		}
		jobIDs = append(jobIDs, jobID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ThreadSnapshot{}, errors.New("read SQLite Thread membership")
	}
	if err := rows.Close(); err != nil {
		return ThreadSnapshot{}, errors.New("close SQLite Thread membership")
	}
	jobs := make([]Snapshot, 0, len(jobIDs))
	for _, jobID := range jobIDs {
		job, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, jobID))
		if err != nil {
			return ThreadSnapshot{}, fmt.Errorf("read SQLite Thread Job %s: %w", jobID, err)
		}
		var workerID, bootID sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT worker_id,boot_id FROM factory_worker_ownership WHERE job_id=?`, jobID).Scan(&workerID, &bootID); err == nil && workerID.Valid && bootID.Valid {
			job.Worker = &WorkerSummary{WorkerID: workerID.String, BootID: bootID.String}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ThreadSnapshot{}, errors.New("read SQLite Thread worker identity")
		}
		var stage, state sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT stage,state FROM factory_job_progress WHERE job_id=?`, jobID).Scan(&stage, &state); err == nil && stage.Valid && state.Valid {
			job.Progress = &ProgressSummary{Stage: stage.String, State: state.String}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ThreadSnapshot{}, errors.New("read SQLite Thread progress")
		}
		jobs = append(jobs, job)
	}
	thread.JobIDs = make([]string, len(jobs))
	thread.UpdatedAt = thread.CreatedAt
	for i, job := range jobs {
		thread.JobIDs[i] = job.ID
		if job.UpdatedAt.After(thread.UpdatedAt) {
			thread.UpdatedAt = job.UpdatedAt
		}
	}
	thread.Status = DeriveThreadStatus(jobs, s.RecoveryNeeded)
	return ThreadSnapshot{Thread: thread, Jobs: jobs}, nil
}
