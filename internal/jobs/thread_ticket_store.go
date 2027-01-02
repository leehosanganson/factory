package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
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
	if ticket.GitHub != nil {
		id, err := githubTicket(ctx, tx, ticket.GitHub.Key())
		if err != nil {
			return ThreadSnapshot{}, false, err
		}
		if id != "" {
			snap, err := s.threadSnapshotTx(ctx, tx, id, "")
			return snap, true, err
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT thread_id,request_json FROM factory_thread_idempotency WHERE principal_id=? AND key=?`, principalID, key).Scan(&threadID, &raw)
	if err == nil {
		if !sameTicket(raw, ticket, false) {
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
	threadID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("create SQLite Thread identifier")
	}
	encoded, err := encodeTicket(ticket)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := s.insertTicket(ctx, tx, threadID, principalID, ticket); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := markThreadChanged(ctx, tx, threadID, personOrVia(principalID, ticket.Via)); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := insertCriteria(ctx, tx, threadID, principalID, ticket.Via, ticket.Criteria); err != nil {
		return ThreadSnapshot{}, false, err
	}
	tasks, err := ticket.initialTasks(principalID, false)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := writeTasks(ctx, tx, threadID, nil, tasks); err != nil {
		return ThreadSnapshot{}, false, err
	}

	if err := s.linkGoalTicket(ctx, tx, threadID, principalID, ticket); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_idempotency(principal_id,key,thread_id,request_json) VALUES(?,?,?,?)`, principalID, key, threadID, encoded); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread idempotency key")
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

func (s *SQLiteStore) AssignThreadAgentAs(id, key, actor string, operator bool, agent string, start bool, issueVersion ...string) (AgentAssignment, error) {
	return s.AssignTicketAs(id, key, actor, operator, agent, start, AssignmentChange{Shown: (*ShownAssignment)(nil).WithIssueReview(issueVersion...)})
}
func (s *SQLiteStore) AssignTicketAs(id, idempotencyKey, actorID string, operator bool, agent string, start bool, change AssignmentChange) (AgentAssignment, error) {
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
	var submitter, owner string
	var completedAt sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at FROM factory_threads WHERE id=?`, id).Scan(&submitter, &owner, &completedAt); err != nil {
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
			return s.replayAgentAssignment(ctx, tx, id, storedAgent, storedJob.String, change.identity(agent, start), "")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return AgentAssignment{}, errors.New("read SQLite Thread agent idempotency record")
		}
	}
	if completedAt.Valid {
		return AgentAssignment{}, ErrThreadClosed
	}
	current, err := s.threadMembersTx(ctx, tx, id, "")
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := change.check(current); err != nil {
		return AgentAssignment{}, err
	}
	if change.Owner != nil {
		if err := s.applyOwnerTx(ctx, tx, current.Thread, actorID, ownerChange{OwnerChoice: *change.Owner}); err != nil {
			return AgentAssignment{}, err
		}
	}
	jobID := ""
	// The factory_cancel_waiting_start trigger ends the earlier waiting start, so save the agent before a new one.
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=? WHERE id=?`, agent, id); err != nil {
		return AgentAssignment{}, errors.New("persist SQLite Thread agent")
	}
	deferred, err := deferAssignment(ctx, tx, id, agent, actorID, start)
	if err != nil {
		return AgentAssignment{}, err
	}
	request, ok := assignmentRequest(current, agent)
	run := ok && start && !deferred && !repeatsAssignment(current, key, agent)
	if change.NoPublish && !run {
		return AgentAssignment{}, ErrInvalidTransition
	}
	request.NoPublish = change.NoPublish
	if start && agent != "" {
		if err := prepareIssueStart(ctx, tx, id, current.Thread.GitHub, change.Shown.review(), deferred); err != nil {
			return AgentAssignment{}, err
		}
	}
	if run {
		if jobID, err = s.admitMemberTx(ctx, tx, id, actorID, actorID, request, len(current.Jobs)+1); err != nil {
			return AgentAssignment{}, err
		}
	}
	if jobID != "" || current.Thread.Agent != agent {
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return AgentAssignment{}, err
		}
	}
	if key != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_agent_idempotency(principal_id,thread_id,key,agent,job_id) VALUES(?,?,?,?,?)`, actorID, id, key, change.identity(agent, start), nullableText(jobID)); err != nil {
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

// Only an explicit action by a person supplies a review. Admission failure rolls it back.
func prepareIssueStart(ctx context.Context, tx *sql.Tx, id string, issue *GitHubIssue, version []string, deferred bool) error {
	if issue == nil {
		return nil
	}
	if err := reviewIssueTx(ctx, tx, id, version); err != nil {
		return err
	}
	if deferred {
		return checkIssueStartTx(ctx, tx, id, &Request{})
	}
	return nil
}

// admitMemberTx admits a Thread Job with the capacity, position and history steps of AdmitThreadAs.
func (s *SQLiteStore) admitMemberTx(ctx context.Context, tx *sql.Tx, threadID, submitter, starter string, request Request, position int) (string, error) {
	if err := checkMemberStart(ctx, tx, threadID, request.NoPublish); err != nil {
		return "", err
	}
	jobID, err := s.enqueueTicketJobTx(ctx, tx, threadID, submitter, request)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL,initial_job_id=? WHERE id=? AND initial_job_id IS NULL`, jobID, threadID); err != nil {
		return "", errors.New("persist SQLite Thread initial Job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at,line) VALUES(?,?,?,?,?)`, threadID, jobID, position, time.Now().UTC().Format(time.RFC3339Nano), request.line); err != nil {
		return "", errors.New("persist SQLite Thread membership")
	}
	return jobID, recordStarterTx(ctx, tx, threadID, starter, false)
}

func (s *SQLiteStore) enqueueTicketJobTx(ctx context.Context, tx *sql.Tx, threadID, submitter string, request Request) (string, error) {
	if err := checkIssueStartTx(ctx, tx, threadID, &request); err != nil {
		return "", err
	}
	if err := checkQueueCapacityTx(ctx, tx, s.config); err != nil {
		return "", err
	}
	jobID, err := newJobID()
	if err != nil {
		return "", errors.New("create SQLite job identifier")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return "", errors.New("allocate SQLite queue position")
	}
	requestJSON, err := json.Marshal(storedTicketRequest{request, request.reviewedIssue})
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
	if ticket.GitHub != nil {
		id, err := githubTicket(ctx, tx, ticket.GitHub.Key())
		if err != nil {
			return ThreadSnapshot{}, false, err
		}
		if id != "" {
			snap, err := s.threadSnapshotTx(ctx, tx, id, "")
			return snap, true, err
		}
	}
	var existingSessions bool
	err = tx.QueryRowContext(ctx, `SELECT i.thread_id,i.request_json,t.thread_sessions FROM factory_thread_idempotency i JOIN factory_threads t ON t.id=i.thread_id WHERE i.principal_id=$1 AND i.key=$2`, principalID, key).Scan(&threadID, &raw, &existingSessions)
	if err == nil {
		if !sameTicket(raw, ticket, strings.HasPrefix(key, "hand-in:")) || existingSessions != ticket.Sessions {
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
	threadID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("create PostgreSQL Thread identifier")
	}
	encoded, err := encodeTicket(ticket)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := s.insertTicket(ctx, tx, threadID, principalID, ticket); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := markThreadChanged(ctx, tx, threadID, personOrVia(principalID, ticket.Via)); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := insertCriteria(ctx, tx, threadID, principalID, ticket.Via, ticket.Criteria); err != nil {
		return ThreadSnapshot{}, false, err
	}
	tasks, err := ticket.initialTasks(principalID, true)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := writeTasks(ctx, tx, threadID, nil, tasks); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if ticket.StartTasks {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET tasks_started_by=$2 WHERE id=$1`, threadID, principalID); err != nil {
			return ThreadSnapshot{}, false, err
		}
		if err := s.advanceTasks(ctx, tx, threadID, tasks, principalID); err != nil {
			return ThreadSnapshot{}, false, err
		}
	}
	if err := s.linkGoalTicket(ctx, tx, threadID, principalID, ticket); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if ticket.PlanAgent != "" {
		if ticket.PlanGoal == "" || !ValidAgentName(ticket.PlanAgent) {
			return ThreadSnapshot{}, false, ErrInvalidInput
		}
		if _, err := s.assignThreadAgentTx(ctx, tx, threadID, key, principalID, ticket.GoalOperator, ticket.PlanAgent, true, AssignmentChange{}); err != nil {
			return ThreadSnapshot{}, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_idempotency(principal_id,key,thread_id,request_json) VALUES($1,$2,$3,$4)`, principalID, key, threadID, encoded); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist PostgreSQL Thread idempotency key")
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

func (s *PostgresStore) AssignThreadAgentAs(id, idempotencyKey, actorID string, operator bool, agent string, start bool, issueVersion ...string) (AgentAssignment, error) {
	return s.AssignTicketAs(id, idempotencyKey, actorID, operator, agent, start, AssignmentChange{Shown: (*ShownAssignment)(nil).WithIssueReview(issueVersion...)})
}

func (s *PostgresStore) StartTicketSteps(id, key, actor string, operator bool, builder, checker string, expected ...*ShownAssignment) (AgentAssignment, error) {
	return s.StartTicketStepsWithFeedback(id, key, actor, operator, builder, checker, "", expectedAssignment(expected))
}

func (s *PostgresStore) StartTicketStepsWithFeedback(id, key, actor string, operator bool, builder, checker, feedback string, shown *ShownAssignment) (AgentAssignment, error) {
	if strings.TrimSpace(key) == "" || builder == "" || checker == "" || !ValidAgentName(builder) || !ValidAgentName(checker) || builder == checker || builder == AgentAutomatic || checker == AgentAutomatic {
		return AgentAssignment{}, ErrInvalidInput
	}
	if feedback != "" {
		comment := Comment{Key: key, Author: actor, Body: feedback, Agent: builder}
		if err := comment.normalize(); err != nil || len(comment.Body) > s.config.MaxTaskBytes {
			return AgentAssignment{}, ErrInvalidInput
		}
		feedback = comment.Body
	}
	return s.AssignTicketAs(id, key, actor, operator, builder, true, AssignmentChange{checker: checker, feedback: feedback, Shown: shown})
}

func (s *PostgresStore) AssignTicketAs(id, idempotencyKey, actorID string, operator bool, agent string, start bool, step AssignmentChange) (AgentAssignment, error) {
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
	result, err := s.assignThreadAgentTx(ctx, tx, id, key, actorID, operator, agent, start, step)
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentAssignment{}, errors.New("commit PostgreSQL Thread agent")
	}
	return result, nil
}

func (s *PostgresStore) assignThreadAgentTx(ctx context.Context, tx *sql.Tx, id, key, actorID string, operator bool, agent string, start bool, step AssignmentChange) (AgentAssignment, error) {
	checker := step.checker
	var submitter, owner string
	var completedAt sql.NullTime

	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner, &completedAt); errors.Is(err, sql.ErrNoRows) {
		return AgentAssignment{}, ErrNotFound
	} else if err != nil {
		return AgentAssignment{}, errors.New("lock PostgreSQL Thread agent")
	}
	if !threadOwnerMayChange(actorID, operator, submitter, owner) {
		return AgentAssignment{}, ErrNotFound
	}
	identity := step.identity(agent, start)
	if key != "" {
		var storedAgent string
		var storedJob sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT agent,job_id FROM factory_thread_agent_idempotency WHERE principal_id=$1 AND thread_id=$2 AND key=$3`, actorID, id, key).Scan(&storedAgent, &storedJob)
		if err == nil {
			if storedAgent != identity {
				return AgentAssignment{}, ErrIdempotencyConflict
			}
			snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
			if err != nil {
				return AgentAssignment{}, err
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
	if start && checker == "" && agent != "" {
		var planned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_ticket_tasks WHERE thread_id=$1 AND state='open' AND agent<>'')`, id).Scan(&planned); err != nil {
			return AgentAssignment{}, err
		}
		if planned {
			return AgentAssignment{}, ErrTasksOpen
		}
	}
	if checker != "" {
		if tasks, err := readTasks(ctx, tx, id); err != nil {
			return AgentAssignment{}, err
		} else if len(tasks) > 0 {
			return AgentAssignment{}, ErrTasksAndCheck
		}
	}
	current, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return AgentAssignment{}, err
	}
	if err := step.check(current); err != nil {
		return AgentAssignment{}, err
	}
	if start && agent != "" {
		if err := prepareIssueStart(ctx, tx, id, current.Thread.GitHub, step.Shown.review(), true); err != nil {
			return AgentAssignment{}, err
		}
	}
	var jobID string
	replacing := current.activeStep() != ""
	if replacing {
		if !start {
			return AgentAssignment{}, ErrInvalidTransition
		}
		person := ""
		if step.Owner != nil {
			person = step.Owner.Owner
		}
		if err := s.assignStepTx(ctx, tx, current, actorID, agent, person); err != nil {
			return AgentAssignment{}, err
		}
	}
	if !replacing || agent != "" {
		if step.Owner != nil {
			if err := s.applyOwnerTx(ctx, tx, current.Thread, actorID, ownerChange{OwnerChoice: *step.Owner}); err != nil {
				return AgentAssignment{}, err
			}
		}
		// The factory_cancel_waiting_start trigger ends the earlier waiting start, so save the agent before a new one.
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=$1 WHERE id=$2`, agent, id); err != nil {
			return AgentAssignment{}, errors.New("persist PostgreSQL Thread agent")
		}
		deferred, err := deferAssignment(ctx, tx, id, agent, actorID, start)
		if err != nil {
			return AgentAssignment{}, err
		}
		request, ok := assignmentRequest(current, agent)
		position := len(current.Jobs) + 1
		if replacing {
			// handoffStep removed the queued member under the claim lock.
			position--
			request, ok = ticketRequest(ThreadRepository(current), current.assignmentTask(), agent), true
		}
		if checker != "" {
			if step.feedback != "" {
				if current.githubChecks().blocks() {
					request, ok = ticketRequest(ThreadRepository(current), step.feedback, agent), true
				}
				request.Task = step.feedback
			}
			if len(current.Steps) > 0 {
				request.line = current.Current().stepLine("build")
			}
			lines, err := stepCriteria(ctx, tx, current.Thread)
			if err != nil {
				return AgentAssignment{}, err
			}
			if len(lines) == 0 {
				return AgentAssignment{}, ErrCheckCriteria
			}
		}
		run := ok && start && !deferred && (replacing || !repeatsAssignment(current, key, agent))
		if step.NoPublish && (!run || checker != "" || len(current.Steps) > 0) {
			return AgentAssignment{}, ErrInvalidTransition
		}
		request.NoPublish = step.NoPublish
		if run {
			if jobID, err = s.admitStepMemberTx(ctx, tx, id, actorID, actorID, request, position); err != nil {
				return AgentAssignment{}, err
			}
		}
		if checker != "" {
			if deferred {
				return AgentAssignment{}, ErrThreadBlocked
			}
			if jobID == "" {
				return AgentAssignment{}, ErrInvalidTransition
			}
			var session bool
			if err := tx.QueryRowContext(ctx, `SELECT thread_sessions AND plan_goal IS NULL FROM factory_threads WHERE id=$1`, id).Scan(&session); err != nil {
				return AgentAssignment{}, err
			}
			if !session {
				return AgentAssignment{}, ErrInvalidInput
			}
			step := firstBuild(agent, checker)
			if err := step.save(ctx, tx, jobID); err != nil {
				return AgentAssignment{}, err
			}
		}
	}
	if jobID != "" || current.Thread.Agent != agent {
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return AgentAssignment{}, err
		}
	}
	if key != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_agent_idempotency(principal_id,thread_id,key,agent,job_id) VALUES($1,$2,$3,$4,$5)`, actorID, id, key, identity, nullableText(jobID)); err != nil {
			return AgentAssignment{}, errors.New("persist PostgreSQL Thread agent idempotency key")
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return AgentAssignment{}, err
	}
	return agentAssignment(snapshot, jobID), nil
}

func (s *PostgresStore) admitMemberTx(ctx context.Context, tx *sql.Tx, threadID, submitter, starter string, request Request, position int) (string, error) {
	step, err := followupStep(ctx, tx, threadID, &request, false)
	if err != nil {
		return "", err
	}
	id, err := s.admitStepMemberTx(ctx, tx, threadID, submitter, starter, request, position)
	if err == nil && step != nil {
		err = step.save(ctx, tx, id)
	}
	return id, err
}

func (s *PostgresStore) admitStepMemberTx(ctx context.Context, tx *sql.Tx, threadID, submitter, starter string, request Request, position int) (string, error) {
	if err := cancelQueuedDelivery(ctx, tx, threadID); err != nil {
		return "", err
	}
	// An update of the pull request is not a new turn.
	if request.UpdateOf == "" {
		if err := clearWithdrawnStep(ctx, tx, threadID); err != nil {
			return "", err
		}
	}
	if err := checkMemberStart(ctx, tx, threadID, request.NoPublish); err != nil {
		return "", err
	}
	jobID, err := s.enqueueTicketJobTx(ctx, tx, threadID, submitter, request)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position,line) VALUES($1,$2,$3,$4)`, threadID, jobID, position, request.line); err != nil {
		return "", errors.New("persist PostgreSQL Thread membership")
	}
	if request.UpdateOf != "" {
		return jobID, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL,personal_step=false,initial_job_id=COALESCE(initial_job_id,$1) WHERE id=$2 AND (initial_job_id IS NULL OR started_at IS NOT NULL OR personal_step OR backlog)`, jobID, threadID); err != nil {
		return "", errors.New("persist PostgreSQL Thread initial Job")
	}
	return jobID, recordStarterTx(ctx, tx, threadID, starter, true)
}

func (s *PostgresStore) enqueueTicketJobTx(ctx context.Context, tx *sql.Tx, threadID, submitter string, request Request) (string, error) {
	if err := checkIssueStartTx(ctx, tx, threadID, &request); err != nil {
		return "", err
	}
	if err := checkQueueCapacityTx(ctx, tx, s.config); err != nil {
		return "", err
	}
	jobID, err := newJobID()
	if err != nil {
		return "", errors.New("create PostgreSQL job identifier")
	}
	requestJSON, err := json.Marshal(storedTicketRequest{request, request.reviewedIssue})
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

func (s *SQLiteStore) insertTicket(ctx context.Context, tx *sql.Tx, threadID, principalID string, ticket Ticket) error {
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return errors.New("allocate SQLite listing position")
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	var owner, ownerBy, ownerAt any
	if ticket.Owner != "" {
		owner, ownerBy, ownerAt = ticket.Owner, principalID, stamp
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_threads(id,submitter,created_at,task,repository,list_sequence,owner,owner_changed_by,owner_changed_at,via,backlog) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, threadID, principalID, stamp, ticket.Task, ticket.Repository, sequence, owner, ownerBy, ownerAt, ticket.Via, ticket.Backlog); err != nil {
		return errors.New("persist SQLite Thread")
	}
	if err := attachIssue(ctx, tx, threadID, ticket.GitHub); err != nil {
		return err
	}
	if err := s.notifyAssignedTx(ctx, tx, threadID, principalID, ticket.Owner, false); err != nil {
		return errors.New("persist SQLite Thread assignment notice")
	}
	return nil
}

func (s *PostgresStore) insertTicket(ctx context.Context, tx *sql.Tx, threadID, principalID string, ticket Ticket) error {
	var owner, ownerBy any
	if ticket.Owner != "" {
		owner, ownerBy = ticket.Owner, principalID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_threads(id,submitter,created_at,thread_sessions,task,repository,list_sequence,owner,owner_changed_by,owner_changed_at,via,backlog) VALUES($1,$2,clock_timestamp(),$3,$4,$5,nextval('factory_rest_job_sequence'),$6::text,$7::text,CASE WHEN $6::text IS NULL THEN NULL ELSE clock_timestamp() END,$8,$9)`, threadID, principalID, ticket.Sessions, ticket.Task, ticket.Repository, owner, ownerBy, ticket.Via, ticket.Backlog); err != nil {
		return errors.New("persist PostgreSQL Thread")
	}
	if err := attachIssue(ctx, tx, threadID, ticket.GitHub); err != nil {
		return err
	}
	if err := s.notifyAssignedTx(ctx, tx, threadID, principalID, ticket.Owner, true); err != nil {
		return errors.New("persist PostgreSQL Thread assignment notice")
	}
	return nil
}
