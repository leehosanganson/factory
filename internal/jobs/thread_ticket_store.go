package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func (s *SQLiteStore) CreateTicketAs(idempotencyKey, principalID string, ticket Ticket) (ThreadSnapshot, bool, error) {
	key, principalID, ticket, err := normalizeTicket(idempotencyKey, principalID, ticket, s.config.MaxTaskBytes)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	ticket.Sessions = false
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	var threadID, raw string
	err = tx.QueryRowContext(ctx, `SELECT thread_id,request_json FROM factory_thread_idempotency WHERE principal_id=? AND key=?`, principalID, key).Scan(&threadID, &raw)
	if err == nil {
		if !sameTicket(raw, ticket) {
			return ThreadSnapshot{}, false, ErrIdempotencyConflict
		}
		snapshot, err := s.threadSnapshotTx(ctx, tx, threadID, "")
		if err != nil {
			return ThreadSnapshot{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return ThreadSnapshot{}, false, errors.New("finish SQLite Thread idempotency lookup")
		}
		return snapshot, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, false, errors.New("read SQLite Thread idempotency record")
	}
	var retained int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM factory_jobs)+(SELECT COUNT(*) FROM factory_threads WHERE initial_job_id IS NULL)`).Scan(&retained); err != nil {
		return ThreadSnapshot{}, false, errors.New("check SQLite retained-record capacity")
	}
	if retained >= s.config.MaxRecords {
		return ThreadSnapshot{}, false, ErrRegistryFull
	}
	threadID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("create SQLite Thread identifier")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return ThreadSnapshot{}, false, errors.New("allocate SQLite listing position")
	}
	encoded, err := encodeTicket(ticket)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	var owner, ownerBy, ownerAt any
	if ticket.Owner != "" {
		owner, ownerBy, ownerAt = ticket.Owner, principalID, stamp
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_threads(id,submitter,created_at,task,repository,list_sequence,owner,owner_changed_by,owner_changed_at) VALUES(?,?,?,?,?,?,?,?,?)`, threadID, principalID, stamp, ticket.Task, ticket.Repository, sequence, owner, ownerBy, ownerAt); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_idempotency(principal_id,key,thread_id,request_json) VALUES(?,?,?,?)`, principalID, key, threadID, encoded); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread idempotency key")
	}
	if err := notifyAssignedTx(ctx, tx, threadID, principalID, ticket.Owner, false); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread assignment notice")
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, threadID, "")
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, false, errors.New("commit SQLite Thread")
	}
	return snapshot, false, nil
}

func (s *SQLiteStore) AssignThreadAgentAs(id, idempotencyKey, actorID string, operator bool, agent string) (AgentAssignment, error) {
	key, actorID, err := normalizeAgentAssignment(idempotencyKey, actorID, agent)
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := s.checkAccepting(); err != nil {
		return AgentAssignment{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentAssignment{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=agent WHERE id=?`, id); err != nil {
		return AgentAssignment{}, errors.New("lock SQLite Thread agent")
	} else if count, _ := result.RowsAffected(); count == 0 {
		return AgentAssignment{}, ErrNotFound
	}
	var submitter, owner, task, repository string
	var completedAt, initialJob sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),task,repository,completed_at,initial_job_id FROM factory_threads WHERE id=?`, id).Scan(&submitter, &owner, &task, &repository, &completedAt, &initialJob); err != nil {
		return AgentAssignment{}, errors.New("read SQLite Thread agent")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return AgentAssignment{}, ErrNotFound
	}
	if key != "" {
		var storedAgent string
		var storedJob sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT agent,job_id FROM factory_thread_agent_idempotency WHERE principal_id=? AND thread_id=? AND key=?`, actorID, id, key).Scan(&storedAgent, &storedJob)
		if err == nil {
			return s.replayAgentAssignment(ctx, tx, id, storedAgent, storedJob.String, agent, "")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return AgentAssignment{}, errors.New("read SQLite Thread agent idempotency record")
		}
	}
	if completedAt.Valid {
		return AgentAssignment{}, ErrThreadClosed
	}
	var members int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_thread_jobs WHERE thread_id=?`, id).Scan(&members); err != nil {
		return AgentAssignment{}, errors.New("read SQLite Thread members")
	}
	jobID := ""
	if agent != "" && members == 0 && !initialJob.Valid {
		if jobID, err = s.admitMemberTx(ctx, tx, id, actorID, ticketRequest(repository, task, agent), 1); err != nil {
			return AgentAssignment{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=? WHERE id=?`, agent, id); err != nil {
		return AgentAssignment{}, errors.New("persist SQLite Thread agent")
	}
	if key != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_agent_idempotency(principal_id,thread_id,key,agent,job_id) VALUES(?,?,?,?,?)`, actorID, id, key, agent, nullableText(jobID)); err != nil {
			return AgentAssignment{}, errors.New("persist SQLite Thread agent idempotency key")
		}
	}
	result, err := s.agentAssignmentTx(ctx, tx, id, jobID, "")
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentAssignment{}, errors.New("commit SQLite Thread agent")
	}
	return result, nil
}

// admitMemberTx admits a Thread Job with the capacity, position and history steps of AdmitThreadAs.
func (s *SQLiteStore) admitMemberTx(ctx context.Context, tx *sql.Tx, threadID, submitter string, request Request, position int) (string, error) {
	jobID, err := s.enqueueTicketJobTx(ctx, tx, submitter, request)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET initial_job_id=? WHERE id=? AND initial_job_id IS NULL`, jobID, threadID); err != nil {
		return "", errors.New("persist SQLite Thread initial Job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES(?,?,?,?)`, threadID, jobID, position, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return "", errors.New("persist SQLite Thread membership")
	}
	return jobID, nil
}

func (s *SQLiteStore) enqueueTicketJobTx(ctx context.Context, tx *sql.Tx, submitter string, request Request) (string, error) {
	var retained, active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(status IN ('queued','running')),0) FROM factory_jobs`).Scan(&retained, &active); err != nil {
		return "", errors.New("check SQLite job capacity")
	}
	// The ticket's own record becomes this Job, so only retained Jobs count here.
	if retained >= s.config.MaxRecords {
		return "", ErrRegistryFull
	}
	if active >= s.config.QueueCapacity+s.config.MaxConcurrentJobs {
		return "", ErrQueueFull
	}
	jobID, err := newJobID()
	if err != nil {
		return "", errors.New("create SQLite job identifier")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return "", errors.New("allocate SQLite queue position")
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		return "", ErrInvalidInput
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,history_truncated,submitter) VALUES(?,?,?,?,?,?,0,?)`, jobID, string(requestJSON), StatusQueued, stamp, stamp, sequence, submitter); err != nil {
		return "", errors.New("persist SQLite Thread job")
	}
	if err := insertEvent(ctx, tx, jobID, "queued", "Job admitted", now, s.config.MaxEventsPerJob); err != nil {
		return "", errors.New("persist SQLite Thread admission history")
	}
	return jobID, nil
}

func (s *SQLiteStore) replayAgentAssignment(ctx context.Context, tx *sql.Tx, id, storedAgent, storedJob, agent, principalID string) (AgentAssignment, error) {
	if storedAgent != agent {
		return AgentAssignment{}, ErrIdempotencyConflict
	}
	result, err := s.agentAssignmentTx(ctx, tx, id, storedJob, principalID)
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentAssignment{}, errors.New("finish SQLite Thread agent idempotency lookup")
	}
	result.Replayed = true
	return result, nil
}

func (s *SQLiteStore) agentAssignmentTx(ctx context.Context, tx *sql.Tx, id, jobID, principalID string) (AgentAssignment, error) {
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, principalID)
	if err != nil {
		return AgentAssignment{}, err
	}
	return agentAssignment(snapshot, jobID), nil
}

// agentAssignment pairs a Thread with the Job an assignment started, when it is still retained.
func agentAssignment(snapshot ThreadSnapshot, jobID string) AgentAssignment {
	result := AgentAssignment{Thread: snapshot}
	for i := range snapshot.Jobs {
		if jobID != "" && snapshot.Jobs[i].ID == jobID {
			job := snapshot.Jobs[i]
			result.Job = &job
		}
	}
	return result
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *PostgresStore) CreateTicketAs(idempotencyKey, principalID string, ticket Ticket) (ThreadSnapshot, bool, error) {
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	key, principalID, ticket, err := normalizeTicket(idempotencyKey, principalID, ticket, s.config.MaxTaskBytes)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return ThreadSnapshot{}, false, errors.New("lock PostgreSQL admission")
	}
	var threadID, raw string
	var existingSessions bool
	err = tx.QueryRowContext(ctx, `SELECT i.thread_id,i.request_json,t.thread_sessions FROM factory_thread_idempotency i JOIN factory_threads t ON t.id=i.thread_id WHERE i.principal_id=$1 AND i.key=$2`, principalID, key).Scan(&threadID, &raw, &existingSessions)
	if err == nil {
		if !sameTicket(raw, ticket) || existingSessions != ticket.Sessions {
			return ThreadSnapshot{}, false, ErrIdempotencyConflict
		}
		snapshot, err := s.threadSnapshotTx(ctx, tx, threadID, "")
		if err != nil {
			return ThreadSnapshot{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return ThreadSnapshot{}, false, errors.New("finish PostgreSQL Thread idempotency lookup")
		}
		return snapshot, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, false, errors.New("read PostgreSQL Thread idempotency record")
	}
	var retained int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM factory_jobs)+(SELECT COUNT(*) FROM factory_threads WHERE initial_job_id IS NULL)`).Scan(&retained); err != nil {
		return ThreadSnapshot{}, false, errors.New("check PostgreSQL retained-record capacity")
	}
	if retained >= s.config.MaxRecords {
		return ThreadSnapshot{}, false, ErrRegistryFull
	}
	threadID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("create PostgreSQL Thread identifier")
	}
	encoded, err := encodeTicket(ticket)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	var owner, ownerBy any
	if ticket.Owner != "" {
		owner, ownerBy = ticket.Owner, principalID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_threads(id,submitter,created_at,thread_sessions,task,repository,list_sequence,owner,owner_changed_by,owner_changed_at) VALUES($1,$2,clock_timestamp(),$3,$4,$5,nextval('factory_rest_job_sequence'),$6::text,$7::text,CASE WHEN $6::text IS NULL THEN NULL ELSE clock_timestamp() END)`, threadID, principalID, ticket.Sessions, ticket.Task, ticket.Repository, owner, ownerBy); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist PostgreSQL Thread")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_idempotency(principal_id,key,thread_id,request_json) VALUES($1,$2,$3,$4)`, principalID, key, threadID, encoded); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist PostgreSQL Thread idempotency key")
	}
	if err := notifyAssignedTx(ctx, tx, threadID, principalID, ticket.Owner, true); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist PostgreSQL Thread assignment notice")
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, threadID, "")
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, false, errors.New("commit PostgreSQL Thread")
	}
	return snapshot, false, nil
}

func (s *PostgresStore) AssignThreadAgentAs(id, idempotencyKey, actorID string, operator bool, agent string) (AgentAssignment, error) {
	key, actorID, err := normalizeAgentAssignment(idempotencyKey, actorID, agent)
	if err != nil {
		return AgentAssignment{}, err
	}
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	if err := s.checkAccepting(); err != nil {
		return AgentAssignment{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentAssignment{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	// The admission lock comes before the Thread row, in the same order as Thread admission.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return AgentAssignment{}, errors.New("lock PostgreSQL admission")
	}
	var submitter, owner, task, repository string
	var completedAt sql.NullTime
	var initialJob sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),task,repository,completed_at,initial_job_id FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner, &task, &repository, &completedAt, &initialJob); errors.Is(err, sql.ErrNoRows) {
		return AgentAssignment{}, ErrNotFound
	} else if err != nil {
		return AgentAssignment{}, errors.New("lock PostgreSQL Thread agent")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return AgentAssignment{}, ErrNotFound
	}
	if key != "" {
		var storedAgent string
		var storedJob sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT agent,job_id FROM factory_thread_agent_idempotency WHERE principal_id=$1 AND thread_id=$2 AND key=$3`, actorID, id, key).Scan(&storedAgent, &storedJob)
		if err == nil {
			if storedAgent != agent {
				return AgentAssignment{}, ErrIdempotencyConflict
			}
			snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
			if err != nil {
				return AgentAssignment{}, err
			}
			if err := tx.Commit(); err != nil {
				return AgentAssignment{}, errors.New("finish PostgreSQL Thread agent idempotency lookup")
			}
			result := agentAssignment(snapshot, storedJob.String)
			result.Replayed = true
			return result, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return AgentAssignment{}, errors.New("read PostgreSQL Thread agent idempotency record")
		}
	}
	if completedAt.Valid {
		return AgentAssignment{}, ErrThreadClosed
	}
	var members int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_thread_jobs WHERE thread_id=$1`, id).Scan(&members); err != nil {
		return AgentAssignment{}, errors.New("read PostgreSQL Thread members")
	}
	jobID := ""
	if agent != "" && members == 0 && !initialJob.Valid {
		if jobID, err = s.admitMemberTx(ctx, tx, id, actorID, ticketRequest(repository, task, agent), 1); err != nil {
			return AgentAssignment{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=$1 WHERE id=$2`, agent, id); err != nil {
		return AgentAssignment{}, errors.New("persist PostgreSQL Thread agent")
	}
	if key != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_agent_idempotency(principal_id,thread_id,key,agent,job_id) VALUES($1,$2,$3,$4,$5)`, actorID, id, key, agent, nullableText(jobID)); err != nil {
			return AgentAssignment{}, errors.New("persist PostgreSQL Thread agent idempotency key")
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentAssignment{}, errors.New("commit PostgreSQL Thread agent")
	}
	return agentAssignment(snapshot, jobID), nil
}

// admitMemberTx admits a Thread Job with the capacity, position and history steps of Thread admission.
func (s *PostgresStore) admitMemberTx(ctx context.Context, tx *sql.Tx, threadID, submitter string, request Request, position int) (string, error) {
	jobID, err := s.enqueueTicketJobTx(ctx, tx, submitter, request)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET initial_job_id=$1 WHERE id=$2 AND initial_job_id IS NULL`, jobID, threadID); err != nil {
		return "", errors.New("persist PostgreSQL Thread initial Job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position) VALUES($1,$2,$3)`, threadID, jobID, position); err != nil {
		return "", errors.New("persist PostgreSQL Thread membership")
	}
	return jobID, nil
}

func (s *PostgresStore) enqueueTicketJobTx(ctx context.Context, tx *sql.Tx, submitter string, request Request) (string, error) {
	var retained, active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(*) FILTER (WHERE status IN ('queued','running')) FROM factory_jobs`).Scan(&retained, &active); err != nil {
		return "", errors.New("check PostgreSQL job capacity")
	}
	if retained >= s.config.MaxRecords {
		return "", ErrRegistryFull
	}
	if active >= s.config.QueueCapacity+s.config.MaxConcurrentJobs {
		return "", ErrQueueFull
	}
	jobID, err := newJobID()
	if err != nil {
		return "", errors.New("create PostgreSQL job identifier")
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		return "", ErrInvalidInput
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) VALUES($1,$2,'queued',clock_timestamp(),clock_timestamp(),nextval('factory_rest_job_sequence'),$3)`, jobID, string(requestJSON), submitter); err != nil {
		return "", errors.New("persist PostgreSQL Thread job")
	}
	if err := insertPostgresEvent(ctx, tx, jobID, "queued", "Job admitted", s.config.MaxEventsPerJob); err != nil {
		return "", errors.New("persist PostgreSQL Thread admission history")
	}
	return jobID, nil
}
