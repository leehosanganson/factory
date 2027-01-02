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
	current := m.threadSnapshotLocked(thread)
	if normalized.UpdateOf != "" && !current.CanUpdate(normalized.UpdateOf) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
	}
	if thread.initialJobID == "" && normalized.Repository != thread.repository {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if thread.completedAt != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrThreadClosed
	}
	if normalized.IssueVersion != "" && thread.ticket != nil {
		previous, reviewed := thread.ticket.GitHub, thread.issueReviewed
		if err := thread.reviewIssue([]string{normalized.IssueVersion}); err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		defer func() {
			if err != nil {
				thread.ticket.GitHub, thread.issueReviewed = previous, reviewed
			}
		}()
		normalized.IssueVersion = ""
	}
	normalized.line = current.followupLine(normalized.UpdateOf)
	created, err := m.admitMemberLocked(thread, principalID, normalized, key)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	thread.reopened = false
	thread.backlog = false
	thread.startedAt = nil
	m.touchThreadLocked(thread.id)
	m.threadJobKeys[identity] = created.ID
	return m.threadSnapshotLocked(thread), created, false, nil
}

func (s *SQLiteStore) addThreadJob(ctx context.Context, threadID, key, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	db, config := s.db, s.config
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
	var position int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),0)+1 FROM factory_thread_jobs WHERE thread_id=?`, threadID).Scan(&position); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("allocate SQLite Thread member position")
	}
	if err := reviewIssueTx(ctx, tx, threadID, []string{request.IssueVersion}); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if position == 1 && initialJob.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("SQLite Thread has no initial membership")
	}
	if request.line, err = followupLine(ctx, tx, threadID, request.UpdateOf, s.threadSnapshotTx); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	jobID, err = s.admitMemberTx(ctx, tx, threadID, principalID, principalID, request, position)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_by=NULL WHERE id=? AND completed_at IS NULL AND completed_by=''`, threadID); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_job_idempotency(principal_id,thread_id,key,job_id,request_json) VALUES(?,?,?,?,?)`, principalID, threadID, key, jobID, string(encoded)); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist SQLite Thread member idempotency key")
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
	var planned, active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_ticket_tasks WHERE thread_id=$1 AND state='open' AND agent<>''),
 EXISTS(SELECT FROM factory_ticket_task_runs r JOIN factory_jobs j ON j.id=r.job_id JOIN factory_ticket_tasks k ON k.id=r.task_id WHERE k.thread_id=$1 AND j.status IN ('queued','running'))`, threadID).Scan(&planned, &active); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if planned && (request.UpdateOf == "" || active) {
		return ThreadSnapshot{}, Snapshot{}, false, ErrTasksOpen
	}
	if request.UpdateOf != "" {
		current, err := threadMembers(ctx, tx, threadID, "", true)
		if err != nil {
			return ThreadSnapshot{}, Snapshot{}, false, err
		}
		if planned {
			var published bool
			for _, source := range current.Jobs {
				if source.ID == request.UpdateOf && source.Provider != nil && source.Provider.Provider == ProviderGitHub && source.Request.Repository == request.Repository {
					published = true
					break
				}
			}
			if !published {
				return ThreadSnapshot{}, Snapshot{}, false, ErrTasksOpen
			}
		}
		if !current.CanUpdate(request.UpdateOf) {
			return ThreadSnapshot{}, Snapshot{}, false, ErrIdempotencyConflict
		}
	}
	if !initialJob.Valid && request.Repository != repository {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if completedAt.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, ErrThreadClosed
	}
	var position int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position),0)+1 FROM factory_thread_jobs WHERE thread_id=$1`, threadID).Scan(&position); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("allocate PostgreSQL Thread member position")
	}
	if err := reviewIssueTx(ctx, tx, threadID, []string{request.IssueVersion}); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	if position <= 1 && initialJob.Valid {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("PostgreSQL Thread has no initial membership")
	}
	if request.line, err = followupLine(ctx, tx, threadID, request.UpdateOf, s.threadSnapshotTx); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	original := request
	step, err := followupStep(ctx, tx, threadID, &request, true)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	jobID, err = s.admitStepMemberTx(ctx, tx, threadID, principalID, principalID, request, position)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, ErrInvalidInput
	}
	if request.UpdateOf == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_by=NULL WHERE id=$1 AND completed_at IS NULL AND completed_by=''`, threadID); err != nil {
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
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_job_idempotency(principal_id,thread_id,key,job_id,request_json) VALUES($1,$2,$3,$4,$5)`, principalID, threadID, key, jobID, string(encoded)); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, errors.New("persist PostgreSQL Thread member idempotency key")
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
	s = s.LineOf(id)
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

// CanUpdate checks the latest job of the line of work while admitting an update of a reviewed result.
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
	err := tx.QueryRowContext(ctx, `SELECT j.id,j.status,j.request_json FROM factory_thread_jobs m JOIN factory_jobs j ON m.job_id=j.id WHERE m.thread_id=$1 AND m.line=(SELECT line FROM factory_thread_jobs WHERE job_id=$2) ORDER BY m.position DESC LIMIT 1`, threadID, expected).Scan(&latest.ID, &latest.Status, &raw)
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
	snapshot.settle(nil)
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
