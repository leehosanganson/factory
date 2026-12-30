package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// AdmitThreadJobAs atomically adds a Job, submitted by principalID, to a Thread they hold. Its idempotency
// namespace is scoped by principal and Thread, separate from standalone Jobs
// and Thread creation.
func (m *LocalManager) AdmitThreadJobAs(threadID, idempotencyKey, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	key, normalized, err := normalizeAdmission(idempotencyKey, request, m.config.MaxTaskBytes)
	if err != nil || validatePublicAdmissionKey(key) != nil || normalized.Issue != nil || normalized.IssueProvenance != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	principalID, err = normalizePrincipalID(principalID)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, Snapshot{}, false, ErrManagerClosed
	}
	thread := m.threads[threadID]
	if thread == nil || !HoldsThread(principalID, thread.submitter, thread.owner) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrNotFound
	}
	identity := threadJobIdentity{principalID: principalID, threadID: threadID, key: key}
	if jobID := m.threadJobKeys[identity]; jobID != "" {
		entry := m.jobs[jobID]
		if entry == nil {
			return ThreadSnapshot{}, Snapshot{}, false, fmt.Errorf("Thread member idempotency invariant violated")
		}
		if !sameRequest(entry.snapshot.Request, normalized) {
			return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
		}
		return m.threadSnapshotLocked(thread), cloneSnapshot(entry.snapshot), true, nil
	}
	if normalized.UpdateOf != "" && (len(thread.jobIDs) == 0 || !m.jobs[thread.jobIDs[len(thread.jobIDs)-1]].snapshot.CanUpdate(normalized.UpdateOf)) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
	}
	if thread.initialJobID == "" && normalized.Repository != thread.repository {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if thread.completedAt != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrThreadClosed
	}
	if err := m.checkMemberStartLocked(thread); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if len(m.queue) >= m.config.QueueCapacity {
		return ThreadSnapshot{}, Snapshot{}, false, ErrQueueFull
	}
	jobID, err := newJobID()
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, fmt.Errorf("create job ID: %w", err)
	}
	now := time.Now().UTC()
	created := Snapshot{ID: jobID, Submitter: principalID, Request: normalized, Status: StatusQueued, CreatedAt: now, UpdatedAt: now}
	entry := &job{snapshot: created, sequence: m.nextSequence + 1, threadID: threadID}
	initialEvent := Event{Type: "queued", Message: "Job admitted to Thread"}
	charge := recordBytes(normalized, key, principalID) + threadRecordOverheadBytes + eventBytes(initialEvent)
	if !m.makeThreadRoomLocked(charge, m.jobs[thread.initialJobID]) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrRegistryFull
	}
	entry.accountedBytes = charge
	m.registryBytes += charge
	m.nextSequence++
	m.jobs[jobID] = entry
	thread.jobIDs = append(thread.jobIDs, jobID)
	thread.reopened = false
	m.touchThreadLocked(thread.id)
	// The first Job of a Thread created without a run becomes its initial Job.
	first := thread.initialJobID == ""
	if first {
		thread.initialJobID = jobID
	}
	m.threadJobKeys[identity] = jobID
	if !m.appendEventLocked(entry, initialEvent.Type, initialEvent.Message) {
		delete(m.jobs, jobID)
		thread.jobIDs = thread.jobIDs[:len(thread.jobIDs)-1]
		if first {
			thread.initialJobID = ""
		}
		delete(m.threadJobKeys, identity)
		m.registryBytes -= entry.accountedBytes
		m.nextSequence--
		return ThreadSnapshot{}, Snapshot{}, false, ErrRegistryFull
	}
	thread.backlog = false
	m.startedLocked(thread)
	thread.recordStarter(principalID, now)
	thread.startedAt = nil
	m.queue = append(m.queue, jobID)
	m.signalLocked()
	return m.threadSnapshotLocked(thread), cloneSnapshot(created), false, nil
}

func addThreadJobSQLite(ctx context.Context, db *sql.DB, config Config, threadID, key, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	key, request, err := normalizeThreadJobAdmission(config, threadID, key, principalID, request)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, sqliteBusyTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	// Acquire the SQLite writer lock before inspecting membership or completion,
	// serializing this admission with explicit completion across connections.
	if result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_at=completed_at WHERE id=?`, threadID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("lock SQLite Thread admission")
	} else if rows, _ := result.RowsAffected(); rows == 0 {
		return ThreadSnapshot{}, Snapshot{}, false, ErrNotFound
	}
	var submitter, owner string
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=?`, threadID).Scan(&submitter, &owner); errors.Is(err, sql.ErrNoRows) || err == nil && !HoldsThread(principalID, submitter, owner) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("read SQLite Thread owner")
	}
	var jobID, raw string
	err = tx.QueryRowContext(ctx, `SELECT job_id,request_json FROM factory_thread_job_idempotency WHERE principal_id=? AND thread_id=? AND key=?`, principalID, threadID, key).Scan(&jobID, &raw)
	if err == nil {
		var existing Request
		if json.Unmarshal([]byte(raw), &existing) != nil {
			return ThreadSnapshot{}, Snapshot{}, false, errors.New("SQLite Thread member record is invalid")
		}
		if !sameRequest(existing, request) {
			return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
		}
		snapshot, _, err := readThreadSnapshot(ctx, tx, threadID, false)
		if err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		added, err := readJobSnapshotSQLite(ctx, tx, jobID)
		if err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, fmt.Errorf("read replayed SQLite Thread Job %s: %w", jobID, err)
		}
		if err := tx.Commit(); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, errors.New("finish SQLite Thread member replay")
		}
		return snapshot, added, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("read SQLite Thread member idempotency record")
	}
	if err := checkUpdateTarget(ctx, tx, threadID, request.UpdateOf); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	var completedAt, initialJob sql.NullString
	var repository string
	if err := tx.QueryRowContext(ctx, `SELECT completed_at,initial_job_id,repository FROM factory_threads WHERE id=?`, threadID).Scan(&completedAt, &initialJob, &repository); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("read SQLite Thread completion")
	}
	if !initialJob.Valid && request.Repository != repository {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if completedAt.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, ErrThreadClosed
	}
	if err := checkMemberStart(ctx, tx, threadID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if err := checkQueueCapacityTx(ctx, tx, config); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	var position int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),0)+1 FROM factory_thread_jobs WHERE thread_id=?`, threadID).Scan(&position); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("allocate SQLite Thread member position")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("allocate SQLite job queue position")
	}
	if position == 1 && initialJob.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("SQLite Thread has no initial membership")
	}
	jobID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("create SQLite Thread member Job ID")
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	encoded, err := json.Marshal(request)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,history_truncated,submitter) VALUES(?,?,?,?,?,?,0,?)`, jobID, string(encoded), StatusQueued, stamp, stamp, sequence, principalID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist SQLite Thread member Job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES(?,?,?,?)`, threadID, jobID, position, stamp); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist SQLite Thread membership")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_by=NULL WHERE id=? AND completed_at IS NULL AND completed_by=''`, threadID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if err := recordStarterTx(ctx, tx, threadID, principalID, false); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	// The first Job of a Thread created without a run becomes its initial Job.
	if position == 1 {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL,initial_job_id=? WHERE id=?`, jobID, threadID); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist SQLite Thread initial Job")
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_job_idempotency(principal_id,thread_id,key,job_id,request_json) VALUES(?,?,?,?,?)`, principalID, threadID, key, jobID, string(encoded)); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist SQLite Thread member idempotency key")
	}
	if err := insertEvent(ctx, tx, jobID, "queued", "Job admitted to Thread", now, config.MaxEventsPerJob); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist SQLite Thread member history")
	}
	snapshot, _, err := readThreadSnapshot(ctx, tx, threadID, false)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	added, err := readJobSnapshotSQLite(ctx, tx, jobID)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("commit SQLite Thread member admission")
	}
	return snapshot, added, false, nil
}

// A paired answer belongs to the caller's input, not the agent at the time
// of a retry. Keep this marker only in the idempotency record, never the job.
type stepAnswerInput struct {
	Request
	Omitted *bool `json:"agent_omitted,omitempty"`
}

func (s *PostgresStore) addThreadJob(ctx context.Context, threadID, key, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	db, config := s.db, s.config
	key, request, err := normalizeThreadJobAdmission(config, threadID, key, principalID, request)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	// All PostgreSQL Job admissions take the capacity gate before resource rows.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("lock PostgreSQL Thread member capacity")
	}
	var submitter, owner, repository string
	var completedAt sql.NullTime
	var initialJob sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at,initial_job_id,repository FROM factory_threads WHERE id=$1 FOR UPDATE`, threadID).Scan(&submitter, &owner, &completedAt, &initialJob, &repository); errors.Is(err, sql.ErrNoRows) || err == nil && !HoldsThread(principalID, submitter, owner) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("lock PostgreSQL Thread member admission")
	}
	var jobID, raw string
	err = tx.QueryRowContext(ctx, `SELECT job_id,request_json FROM factory_thread_job_idempotency WHERE principal_id=$1 AND thread_id=$2 AND key=$3`, principalID, threadID, key).Scan(&jobID, &raw)
	if err == nil {
		var existing stepAnswerInput
		if json.Unmarshal([]byte(raw), &existing) != nil {
			return ThreadSnapshot{}, Snapshot{}, false, errors.New("PostgreSQL Thread member record is invalid")
		}
		if existing.Omitted != nil {
			if *existing.Omitted != request.AgentOmitted {
				return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
			}
			if request.AgentOmitted {
				request.Agent = ""
			}
		}
		if !sameRequest(existing.Request, request) {
			return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
		}
		return s.finishThreadJob(ctx, tx, threadID, jobID, true)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, Snapshot{}, false, fmt.Errorf("read PostgreSQL Thread member idempotency record: %w", err)
	}
	if request.UpdateOf != "" {
		current, err := threadMembers(ctx, tx, threadID, "", true)
		if err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		if !current.CanUpdate(request.UpdateOf) {
			return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
		}
	}
	if err := cancelQueuedDelivery(ctx, tx, threadID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if !initialJob.Valid && request.Repository != repository {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if completedAt.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, ErrThreadClosed
	}
	if err := checkMemberStart(ctx, tx, threadID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if err := checkQueueCapacityTx(ctx, tx, config); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	var position int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),0)+1 FROM factory_thread_jobs WHERE thread_id=$1`, threadID).Scan(&position); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("allocate PostgreSQL Thread member position")
	}
	if position <= 1 && initialJob.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("PostgreSQL Thread has no initial membership")
	}
	jobID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("create PostgreSQL Thread member Job ID")
	}
	original := request
	step, err := followupStep(ctx, tx, threadID, &request, true)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	var queueSequence int64
	if err := tx.QueryRowContext(ctx, `SELECT nextval('factory_rest_job_sequence')`).Scan(&queueSequence); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("allocate PostgreSQL queue position")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,history_truncated,submitter) VALUES($1,$2,'queued',clock_timestamp(),clock_timestamp(),$3,false,$4)`, jobID, string(encoded), queueSequence, principalID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist PostgreSQL Thread member Job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position) VALUES($1,$2,$3)`, threadID, jobID, position); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist PostgreSQL Thread membership")
	}
	if request.UpdateOf == "" {
		if err := clearWithdrawnStep(ctx, tx, threadID); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_by=NULLIF(completed_by,''),started_at=NULL,personal_step=false,backlog=false WHERE id=$1 AND completed_at IS NULL AND (completed_by='' OR started_at IS NOT NULL OR personal_step OR backlog)`, threadID); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		if err := recordStarterTx(ctx, tx, threadID, principalID, true); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
	}
	if step != nil {
		if err = step.save(ctx, tx, jobID); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		if original.AgentOmitted {
			original.Agent = ""
		}
		encoded, err = json.Marshal(stepAnswerInput{Request: original, Omitted: &original.AgentOmitted})
		if err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
		}
	}
	// The first Job of a Thread created without a run becomes its initial Job.
	if position == 1 {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL,initial_job_id=$1 WHERE id=$2`, jobID, threadID); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist PostgreSQL Thread initial Job")
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_job_idempotency(principal_id,thread_id,key,job_id,request_json) VALUES($1,$2,$3,$4,$5)`, principalID, threadID, key, jobID, string(encoded)); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist PostgreSQL Thread member idempotency key")
	}
	if err := insertPostgresEvent(ctx, tx, jobID, "queued", "Job admitted to Thread", config.MaxEventsPerJob); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist PostgreSQL Thread member history")
	}
	return s.finishThreadJob(ctx, tx, threadID, jobID, false)
}

func (s *PostgresStore) finishThreadJob(ctx context.Context, tx *sql.Tx, threadID, jobID string, replay bool) (ThreadSnapshot, Snapshot, bool, error) {
	snapshot, err := s.threadSnapshotTx(ctx, tx, threadID, "")
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	for _, member := range snapshot.Jobs {
		if member.ID != jobID {
			continue
		}
		if err := tx.Commit(); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, errors.New("commit PostgreSQL Thread member admission")
		}
		return snapshot, member, replay, nil
	}
	return ThreadSnapshot{}, Snapshot{}, false, ErrNotFound
}

// A finished Check reviews the delivery but does not replace it.
func (s ThreadSnapshot) CanUpdate(id string) bool {
	if len(s.Jobs) == 0 {
		return false
	}
	last := s.Jobs[len(s.Jobs)-1]
	if len(s.Steps) == 0 {
		return last.CanUpdate(id)
	}
	d := s.ReviewDecision()
	return d.Result != nil && d.Result.ID == id && (last.Request.UpdateOf == "" || last.CanUpdate(id))
}

// CanUpdate checks the latest job while admitting an update of a reviewed result.
func (latest Snapshot) CanUpdate(result string) bool {
	return result != "" && (latest.ID == result && latest.Status == StatusSucceeded || (latest.Status == StatusFailed || latest.Status == StatusCanceled) && latest.Request.UpdateOf == result)
}

// Under the ticket's writer lock, a second reviewer cannot enqueue another
// update of the same result, even with a different idempotency key.
func checkUpdateTarget(ctx context.Context, tx *sql.Tx, threadID, expected string) error {
	if expected == "" {
		return nil
	}
	var latest Snapshot
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT j.id,j.status,j.request_json FROM factory_thread_jobs m JOIN factory_jobs j ON m.job_id=j.id WHERE m.thread_id=$1 ORDER BY m.position DESC LIMIT 1`, threadID).Scan(&latest.ID, &latest.Status, &raw)
	if err == nil {
		err = json.Unmarshal(raw, &latest.Request)
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && !latest.CanUpdate(expected) {
		return ErrIdempotencyConflict
	}
	return err
}

func normalizeThreadJobAdmission(config Config, threadID, key, principalID string, request Request) (string, Request, error) {
	key, normalized, err := normalizeAdmission(key, request, config.MaxTaskBytes)
	if err != nil || validatePublicAdmissionKey(key) != nil || normalized.Issue != nil || normalized.IssueProvenance != nil || threadID == "" {
		return "", Request{}, ErrInvalidInput
	}
	if _, err := normalizePrincipalID(principalID); err != nil {
		return "", Request{}, err
	}
	return key, normalized, nil
}

func readThreadSnapshot(ctx context.Context, tx *sql.Tx, threadID string, postgres bool) (ThreadSnapshot, Snapshot, error) {
	snapshot, err := threadMembers(ctx, tx, threadID, "", postgres)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, err
	}
	if len(snapshot.Jobs) == 0 {
		return ThreadSnapshot{}, Snapshot{}, errors.New("Thread has no members")
	}
	snapshot.Thread.Status = DeriveThreadStatus(snapshot.Jobs, nil)
	return snapshot, snapshot.Jobs[len(snapshot.Jobs)-1], nil
}

func readJobSnapshotSQLite(ctx context.Context, tx *sql.Tx, id string) (Snapshot, error) {
	snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, sqliteSnapshotQuery+`WHERE j.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, errors.New("read SQLite Thread member Job")
	}
	return snapshot, nil
}
