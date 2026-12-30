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
	page, err := readThreadPage(ctx, tx, query, args, snapshotSequence, limit, s, s.knownRecovery)
	if err != nil {
		return ThreadPage{}, err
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
		snapshot.Thread.Status = snapshot.threadStatus(func(jobID string) bool { return s.recoveryNeededWithQuery(ctx, tx, jobID) })
	}
	return snapshot, err
}

func (s *PostgresStore) threadMembersTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	return threadMembers(ctx, tx, id, principalID, true)
}

// These failures pause automatic moves, not retries on the owner. Only
// ticket_identity rules out reusing the folder; legacy no_files permits recovery.
const postgresMoveBlockers = `('ticket_identity','workspace','save','fresh_space','review_history','review_changed',
				'review_closed','review_merged','review_permission','review_local')`

// A stopped move may have left edits behind. Only the Worker's own pre-agent
// failure report rules that out, not an operator resolving an interruption.
// A permanent preparation failure blocks automatic recovery without counting
// as work. Older reports can omit the run even for a failed check.
const postgresMoveState = `
		LEFT JOIN factory_rest_remote_publication_policy saved ON saved.job_id=run.id AND saved.generation=owner.generation
		LEFT JOIN factory_rest_remote_results report ON report.job_id=run.id AND report.generation=owner.generation
		LEFT JOIN factory_job_provider_attempts intent ON intent.job_id=run.id
		CROSS JOIN LATERAL (SELECT CASE WHEN report.status='failed' AND report.evidence_json::jsonb->'run' IS NULL AND intent.job_id IS NULL
			THEN report.evidence_json::jsonb->>'failure' END AS failure) prep
		CROSS JOIN LATERAL (SELECT (saved.policy_json::jsonb->>'moved'='true' OR run.request_json::jsonb->>'_fresh' IS NOT NULL
			OR (claimed.harness_json::jsonb->>'ticket_start')::int=earlier.position) IS TRUE AS started,
			(run.status='running' AND intent.job_id IS NULL OR prep.failure IS NOT NULL) AS pending,
			(prep.failure IN ` + postgresMoveBlockers + `) IS TRUE AS blocked,
			CASE WHEN run.status='succeeded' OR report.evidence_json::jsonb->'run' IS NOT NULL OR intent.job_id IS NOT NULL
				THEN earlier.position END AS work) move`

// Legacy failures elsewhere also leave the original owner unchanged.
// The run is j, its membership m and its Thread t.
// A notebook run has a workspace of its own and goes on only from an earlier result, so failures leave it free.
// The first run in another project is free too. Outside a notebook it finds no workspace there, so it fails on any Worker.
func postgresFilesSource(notebook string) string {
	return ` LEFT JOIN LATERAL (SELECT first_value(owner.worker_id) OVER (ORDER BY CASE
			WHEN run.status='succeeded' OR (move.started AND NOT move.pending) THEN -earlier.position ELSE earlier.position END) AS worker_id,
			max((claimed.harness_json::jsonb->>'ticket_start')::int) FILTER (WHERE NOT (move.started AND move.pending)) OVER () AS ticket_start,
			first_value(move.work) OVER latest AS last_work, first_value(run.id) OVER latest AS source_id,
			first_value(run.status) OVER latest AS source_status, first_value(saved.policy_json) OVER latest AS policy_json,
			earlier.position, move.blocked, (prep.failure IN ('no_files','ticket_identity')) IS TRUE AS missing
		FROM factory_thread_jobs earlier
		JOIN factory_jobs run ON run.id=earlier.job_id
		JOIN factory_rest_worker_ownership owner ON owner.job_id=run.id
		LEFT JOIN factory_rest_remote_claims claimed ON claimed.job_id=run.id AND claimed.generation=owner.generation
` + postgresMoveState + `
		WHERE t.thread_sessions AND earlier.thread_id=m.thread_id AND earlier.position<m.position
		AND run.request_json::jsonb->>'repository'=j.request_json::jsonb->>'repository'
		-- Checks discard their copies; a return still belongs to the builder's Worker.
		AND NOT EXISTS (SELECT 1 FROM factory_ticket_steps WHERE job_id=run.id AND kind='check')
		-- A published Check fetches its own copy. Like prepareStep, look past
		-- prior Check attempts and questions to find the actual build.
		AND NOT EXISTS (
			SELECT 1 FROM factory_ticket_steps step
			JOIN factory_job_provider_outcomes result ON result.job_id=(
				SELECT prev.job_id FROM factory_thread_jobs prev
				WHERE prev.thread_id=m.thread_id AND prev.position<m.position
				AND NOT EXISTS (SELECT 1 FROM factory_ticket_steps WHERE job_id=prev.job_id AND kind='check')
				ORDER BY prev.position DESC LIMIT 1)
			WHERE step.job_id=j.id AND step.kind='check' AND result.provider_json::jsonb->>'commit'<>''
		)
		AND NOT (move.started AND move.pending AND NOT move.blocked) AND (run.status='succeeded' OR NOT ` + notebook + `)
		WINDOW latest AS (ORDER BY move.work DESC NULLS LAST)
		ORDER BY earlier.position DESC LIMIT 1) files ON true
		-- After a reported run the checkout is in use, not waiting for installation.
		CROSS JOIN LATERAL (SELECT CASE WHEN files.ticket_start > COALESCE(files.last_work,0) THEN files.ticket_start ELSE 0 END AS resume_start) retry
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

// An interruption pins the retry to its Worker until that Worker says the
// checkout is absent. A missing copy is not itself evidence of agent work.
const postgresFreeFiles = `NOT files.blocked AND ((files.missing AND files.last_work IS NULL) OR
 ((files.missing OR files.position=files.last_work) AND ` + postgresPublishedFiles + `))`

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
	files, err := s.LocalFiles(id, notebook, destination)
	return files.Worker, err
}

// TicketFiles describes the local copy needed by the waiting job.
type TicketFiles struct {
	Worker     string
	Missing    bool
	NeedsStart bool
}

func (s *PostgresStore) LocalFiles(id string, notebook bool, destination RemotePublicationPolicy) (TicketFiles, error) {
	if err := s.checkOpen(); err != nil {
		return TicketFiles{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var files TicketFiles
	settings, _ := json.Marshal(destination)
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(files.worker_id,''), COALESCE(files.missing,false), retry.resume_start<>0 FROM factory_jobs j
		JOIN factory_thread_jobs m ON m.job_id=j.id JOIN factory_threads t ON t.id=m.thread_id `+postgresFilesSource("$2::boolean")+`
        CROSS JOIN (SELECT $3::jsonb AS settings) destination WHERE j.id=$1 AND (`+postgresFreeFiles+`) IS NOT TRUE`, id, notebook, string(settings)).Scan(&files.Worker, &files.Missing, &files.NeedsStart)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TicketFiles{}, errors.New("read PostgreSQL Thread files")
	}
	if files.Worker != "" && destination.Provider != "" {
		if _, err := projectReview(ctx, s.db, id, destination, true); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return TicketFiles{}, err
		}
	}
	return files, nil
}
