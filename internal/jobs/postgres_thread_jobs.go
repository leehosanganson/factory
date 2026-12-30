package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func (s *PostgresStore) ListThreads(ctx context.Context, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{open: OpenProjects{All: true}}, before, snapshotSequence, limit)
}

func (s *PostgresStore) ListThreadsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadPage{}, err
	}
	return s.listThreads(ctx, threadFilter{holder: principalID, open: open}, before, snapshotSequence, limit)
}

// ListThreadsForRepositories filters Threads to the given project aliases, and to open, before paging.
func (s *PostgresStore) ListThreadsForRepositories(ctx context.Context, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{projects: projectSet(repositories), open: open}, before, snapshotSequence, limit)
}

func (s *PostgresStore) ListDatedThreads(ctx context.Context, dates ThreadDates, principalID string, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, datedThreadFilter(dates, principalID, repositories, open), before, snapshotSequence, limit)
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
	query, args, err := threadListQuery(postgresProjectSQL, filter, before, snapshotSequence, limit)
	if err != nil {
		return ThreadPage{}, err
	}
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
	if err := listCriteriaSummaries(ctx, tx, page.Threads); err != nil {
		return ThreadPage{}, err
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
	return s.addThreadJob(context.Background(), threadID, key, principalID, request)
}

func (s *PostgresStore) threadSnapshotTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	snapshot, err := s.threadMembersTx(ctx, tx, id, principalID)
	if err == nil {
		snapshot.Thread.Status = DeriveThreadStatus(snapshot.Jobs, func(jobID string) bool { return s.recoveryNeededWithQuery(ctx, tx, jobID) })
	}
	return snapshot, err
}

func (s *PostgresStore) threadMembersTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	query := `SELECT id,submitter,created_at,completed_at,completed_by,COALESCE(owner,''),owner_changed_by,owner_changed_at,started_at,COALESCE(due_date,''),start_date,task,repository,agent,priority,labels,position,backlog,kept_job_id,via FROM factory_threads WHERE id=$1`
	args := []any{id}
	if principalID != "" {
		query += ` AND ` + holdsThreadSQL("factory_threads", "$2")
		args = append(args, principalID)
	}
	var thread Thread
	var completedAt, ownerAt sql.NullTime
	var completedBy, ownerBy sql.NullString
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&thread.ID, &thread.Submitter, &thread.CreatedAt, &completedAt, &completedBy, &thread.Owner, &ownerBy, &ownerAt, startedColumn{&thread.StartedAt}, &thread.DueDate, &thread.StartDate, &thread.Task, &thread.Repository, &thread.Agent, &thread.Priority, (*threadLabelsColumn)(&thread.Labels), &thread.Position, &thread.Backlog, &thread.KeptJobID, &thread.Via); errors.Is(err, sql.ErrNoRows) {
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
	rows, err := tx.QueryContext(ctx, pgSnapshotQuery()+`JOIN factory_thread_jobs m ON m.job_id=j.id WHERE m.thread_id=$1 ORDER BY m.position`, id)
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
	return ThreadSnapshot{Thread: thread, Jobs: jobs}, nil
}

// A moved claim is not a checkout. Until a run or publication is recorded,
// keep the previous files but require another review check on the next claim.
const postgresMoveState = `
		LEFT JOIN factory_rest_remote_publication_policy saved ON saved.job_id=run.id AND saved.generation=owner.generation
		LEFT JOIN factory_job_verification_evidence evidence ON evidence.job_id=run.id
		CROSS JOIN LATERAL (SELECT (saved.policy_json::jsonb->>'moved'='true' AND run.status<>'succeeded'
			AND evidence.evidence_json::jsonb->'run' IS NULL
			AND NOT EXISTS (SELECT 1 FROM factory_job_provider_attempts intent WHERE intent.job_id=run.id)) IS TRUE AS pending) move`

// Legacy failures elsewhere also leave the original owner unchanged.
// The run is j, its membership m and its Thread t.
// A notebook run has a workspace of its own and goes on only from an earlier result, so failures leave it free.
// The first run in another project is free too. Outside a notebook it finds no workspace there, so it fails on any Worker.
func postgresFilesSource(notebook string) string {
	return ` LEFT JOIN LATERAL (SELECT first_value(move.pending) OVER (ORDER BY earlier.position DESC) AS retry_move,
		first_value(owner.worker_id) OVER (ORDER BY move.pending, CASE
			WHEN run.status='succeeded' OR run.request_json::jsonb->>'_fresh' IS NOT NULL OR saved.policy_json::jsonb->>'moved'='true'
			THEN -earlier.position ELSE earlier.position END) AS worker_id,
			run.id AS source_id, run.status AS source_status, saved.policy_json
		FROM factory_thread_jobs earlier
		JOIN factory_jobs run ON run.id=earlier.job_id
		JOIN factory_rest_worker_ownership owner ON owner.job_id=run.id
` + postgresMoveState + `
		WHERE t.thread_sessions AND earlier.thread_id=m.thread_id AND earlier.position<m.position
		AND run.request_json::jsonb->>'repository'=j.request_json::jsonb->>'repository'
		AND (run.status='succeeded' OR NOT ` + notebook + `)
		ORDER BY move.pending, earlier.position DESC LIMIT 1) files ON true
		LEFT JOIN factory_job_provider_outcomes outcome ON outcome.job_id=files.source_id `
}

// Only the current GitHub destination can supply the files. An earlier successful
// push is not enough if another run has since taken the workspace.
const postgresPublishedFiles = `files.source_status='succeeded'
 AND outcome.provider_json::jsonb->>'state'='open'
 AND outcome.provider_json::jsonb->>'provider'='github'
 AND outcome.provider_json::jsonb->>'repository'=destination.settings->>'repository'
 AND files.policy_json::jsonb->>'base_branch'=destination.settings->>'base_branch'
 AND destination.settings->>'provider'='github'`

// RunningByWorker counts the runs that go on now, by the Worker that has them.
func (s *PostgresStore) RunningByWorker(ctx context.Context) (map[string]int, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.worker_id,COUNT(*) FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id
		WHERE j.status='running' AND o.lease_until>clock_timestamp() GROUP BY o.worker_id`)
	if err != nil {
		return nil, errors.New("read PostgreSQL runs by Worker")
	}
	defer rows.Close()
	running := map[string]int{}
	for rows.Next() {
		var worker string
		var count int
		if rows.Scan(&worker, &count) != nil {
			return nil, errors.New("read PostgreSQL runs by Worker")
		}
		running[worker] = count
	}
	if rows.Err() != nil {
		return nil, errors.New("read PostgreSQL runs by Worker")
	}
	return running, nil
}

// FilesWorker returns the ID of the only Worker that may claim a queued run, because it has the files the run goes on
// from. That Worker can have another ID by now; see FolderEligibility. It is empty when any Worker may. The other stores
// have no such run: they cannot have remote Workers.
func (s *PostgresStore) FilesWorker(id string, notebook bool) (string, error) {
	return s.LocalFilesWorker(id, notebook, RemotePublicationPolicy{})
}

// LocalFilesWorker excludes work the next Worker can fetch from the same review.
func (s *PostgresStore) LocalFilesWorker(id string, notebook bool, destination RemotePublicationPolicy) (string, error) {
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var worker string
	settings, _ := json.Marshal(destination)
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(files.worker_id,'') FROM factory_jobs j
		JOIN factory_thread_jobs m ON m.job_id=j.id JOIN factory_threads t ON t.id=m.thread_id `+postgresFilesSource("$2::boolean")+`
        CROSS JOIN (SELECT $3::jsonb AS settings) destination WHERE j.id=$1 AND (`+postgresPublishedFiles+`) IS NOT TRUE`, id, notebook, string(settings)).Scan(&worker)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("read PostgreSQL Thread files")
	}
	if worker != "" && destination.Provider != "" {
		if _, err := savedReview(ctx, s.db, id, destination); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	return worker, nil
}
