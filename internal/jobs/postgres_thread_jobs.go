package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *PostgresStore) ListThreads(ctx context.Context, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{}, before, snapshotSequence, limit)
}

func (s *PostgresStore) ListThreadsForPrincipal(ctx context.Context, principalID string, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadPage{}, err
	}
	return s.listThreads(ctx, threadFilter{holder: principalID}, before, snapshotSequence, limit)
}

// ListThreadsForRepositories filters Threads to the given project aliases before paging.
func (s *PostgresStore) ListThreadsForRepositories(ctx context.Context, repositories []string, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{projects: projectSet(repositories)}, before, snapshotSequence, limit)
}

// GetThreadForRepositories returns a Thread only when its first Job names one of
// the project aliases; anything else is the same not-found result.
func (s *PostgresStore) GetThreadForRepositories(id string, repositories []string) (ThreadSnapshot, error) {
	if err := s.checkOpen(); err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadSnapshot{}, errors.New("read PostgreSQL Thread")
	}
	defer tx.Rollback()
	var alias sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT COALESCE((j.request_json::jsonb)->>'repository',NULLIF(t.repository,'')) FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE t.id=$1`, id).Scan(&alias)
	if errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read PostgreSQL Thread project")
	}
	if !alias.Valid || !(threadFilter{projects: projectSet(repositories)}).matchesProject(alias.String) {
		return ThreadSnapshot{}, ErrNotFound
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("finish PostgreSQL Thread read")
	}
	return snapshot, nil
}

func (s *PostgresStore) listThreads(ctx context.Context, filter threadFilter, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	if err := validateThreadPageRequest(ctx, before, snapshotSequence, limit); err != nil {
		return ThreadPage{}, err
	}
	if err := s.checkOpen(); err != nil {
		return ThreadPage{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return ThreadPage{}, errors.New("begin PostgreSQL Thread listing")
	}
	defer tx.Rollback()
	if snapshotSequence == 0 {
		if err := tx.QueryRowContext(ctx, `SELECT GREATEST(COALESCE((SELECT MAX(queue_sequence) FROM factory_jobs),0),COALESCE((SELECT MAX(list_sequence) FROM factory_threads),0))`).Scan(&snapshotSequence); err != nil {
			return ThreadPage{}, errors.New("read PostgreSQL Thread listing snapshot")
		}
	}
	// Rows are ordered by board position. The admission position, which a Thread created without a run keeps
	// itself and any other Thread takes from its first Job, only decides what the snapshot includes.
	query := `SELECT t.id,t.position FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE COALESCE(t.list_sequence,j.queue_sequence)<=$1`
	args := []any{snapshotSequence}
	if before != 0 {
		args = append(args, before)
		query += ` AND t.position<$` + fmt.Sprint(len(args))
	}
	if filter.holder != "" {
		args = append(args, filter.holder)
		query += ` AND ` + holdsThreadSQL("t", "$"+fmt.Sprint(len(args)))
	}
	if filter.projects != nil {
		if len(filter.projects) == 0 {
			query += ` AND FALSE`
		} else {
			marks := make([]string, 0, len(filter.projects))
			for alias := range filter.projects {
				args = append(args, alias)
				marks = append(marks, "$"+fmt.Sprint(len(args)))
			}
			query += ` AND COALESCE((j.request_json::jsonb)->>'repository',NULLIF(t.repository,'')) IN (` + strings.Join(marks, ",") + `)`
		}
	}
	args = append(args, limit+1)
	query += ` ORDER BY t.position DESC LIMIT $` + fmt.Sprint(len(args))
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return ThreadPage{}, errors.New("read PostgreSQL Thread listing")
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
			return ThreadPage{}, errors.New("decode PostgreSQL Thread listing")
		}
		items = append(items, value)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ThreadPage{}, errors.New("read PostgreSQL Thread listing")
	}
	if err := rows.Close(); err != nil {
		return ThreadPage{}, errors.New("close PostgreSQL Thread listing")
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
		return ThreadPage{}, errors.New("finish PostgreSQL Thread listing")
	}
	return page, nil
}

func (s *PostgresStore) AdmitThreadJobAs(threadID, key, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	return addThreadJobPostgres(context.Background(), s.db, s.config, threadID, key, principalID, request)
}

func (s *PostgresStore) threadSnapshotTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	query := `SELECT id,submitter,created_at,completed_at,completed_by,COALESCE(owner,''),owner_changed_by,owner_changed_at,COALESCE(due_date,''),task,repository,agent,priority,labels,position FROM factory_threads WHERE id=$1`
	args := []any{id}
	if principalID != "" {
		query += ` AND ` + holdsThreadSQL("factory_threads", "$2")
		args = append(args, principalID)
	}
	var thread Thread
	var completedAt, ownerAt sql.NullTime
	var completedBy, ownerBy sql.NullString
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&thread.ID, &thread.Submitter, &thread.CreatedAt, &completedAt, &completedBy, &thread.Owner, &ownerBy, &ownerAt, &thread.DueDate, &thread.Task, &thread.Repository, &thread.Agent, &thread.Priority, (*threadLabelsColumn)(&thread.Labels), &thread.Position); errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read PostgreSQL Thread record")
	}
	if completedAt.Valid {
		thread.CompletedAt = &completedAt.Time
	}
	if completedBy.Valid {
		thread.CompletedBy = completedBy.String
	}
	thread.OwnerChangedBy = ownerBy.String
	if ownerAt.Valid {
		thread.OwnerChangedAt = &ownerAt.Time
	}
	rows, err := tx.QueryContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,
		(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),
		(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id),
		(SELECT json_build_object('worker_id', worker_id, 'boot_id', boot_id)::text FROM factory_rest_worker_ownership WHERE job_id=j.id),
		(SELECT json_build_object('stage',stage,'state',state)::text FROM factory_job_progress WHERE job_id=j.id),
		(SELECT c.harness_json::jsonb->>'agent' FROM factory_rest_remote_claims c WHERE c.job_id=j.id ORDER BY c.generation DESC LIMIT 1)
		FROM factory_jobs j JOIN factory_thread_jobs m ON m.job_id=j.id WHERE m.thread_id=$1 ORDER BY m.position`, id)
	if err != nil {
		return ThreadSnapshot{}, errors.New("read PostgreSQL Thread members")
	}
	var jobs []Snapshot
	for rows.Next() {
		job, err := scanPostgresSnapshot(rows)
		if err != nil {
			rows.Close()
			return ThreadSnapshot{}, errors.New("scan PostgreSQL Thread member Job")
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return ThreadSnapshot{}, errors.New("read PostgreSQL Thread members")
	}
	if err := rows.Close(); err != nil {
		return ThreadSnapshot{}, errors.New("close PostgreSQL Thread members")
	}
	thread.JobIDs = make([]string, len(jobs))
	thread.UpdatedAt = thread.CreatedAt
	for i, job := range jobs {
		thread.JobIDs[i] = job.ID
		if job.UpdatedAt.After(thread.UpdatedAt) {
			thread.UpdatedAt = job.UpdatedAt
		}
	}
	thread.Status = DeriveThreadStatus(jobs, func(jobID string) bool { return s.recoveryNeededWithQuery(ctx, tx, jobID) })
	return ThreadSnapshot{Thread: thread, Jobs: jobs}, nil
}
