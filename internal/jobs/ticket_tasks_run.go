package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const currentTaskRunSQL = ` k.state='open' AND k.agent<>'' AND k.revision=r.revision AND r.answer_id IS NULL`

// NULL for ordinary runs. Keep the original question in the run evidence even
// when it no longer needs an answer on the ticket.
const taskQuestionSQL = `(SELECT` + currentTaskRunSQL + `
 FROM factory_ticket_task_runs r JOIN factory_ticket_tasks k ON k.id=r.task_id WHERE r.job_id=j.id)`

// Link the comment to the question even if this revision must wait for another
// run or Start. Only an immediate admission belongs in the comment response.
func (s *PostgresStore) answerTask(ctx context.Context, tx *sql.Tx, c Comment, question, entry string) (string, error) {
	var task string
	var revision int64
	err := tx.QueryRowContext(ctx, `UPDATE factory_ticket_tasks k SET revision=k.revision+1 FROM factory_ticket_task_runs r
 WHERE r.job_id=$1 AND r.task_id=k.id AND k.thread_id=$2 AND`+currentTaskRunSQL+`
 RETURNING k.id,k.revision`, question, c.ThreadID).Scan(&task, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_ticket_task_runs SET answer_id=$1 WHERE job_id=$2`, entry, question); err != nil {
		return "", err
	}
	if !c.CanStart {
		return "", waitForTaskStarter(ctx, tx, c.ThreadID)
	}
	tasks, err := readTasks(ctx, tx, c.ThreadID)
	if err != nil {
		return "", err
	}
	if err = s.advanceTasks(ctx, tx, c.ThreadID, tasks, c.Author); err != nil {
		return "", err
	}
	var job string
	err = tx.QueryRowContext(ctx, `UPDATE factory_thread_entries e SET job_id=r.job_id FROM factory_ticket_task_runs r WHERE e.id=$1 AND r.task_id=$2 AND r.revision=$3 RETURNING r.job_id`, entry, task, revision).Scan(&job)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return job, err
}

// Both admission and the ticket are locked. Each revision gets at most one
// attempt: a failed run or a question must not become an automatic retry.
func (s *PostgresStore) advanceTasks(ctx context.Context, tx *sql.Tx, id string, tasks []TicketTask, actor string) error {
	var starter, owner, submitter string
	err := tx.QueryRowContext(ctx, `SELECT tasks_started_by,COALESCE(owner,''),submitter FROM factory_threads WHERE id=$1 AND NOT tasks_stopped AND completed_at IS NULL`, id).Scan(&starter, &owner, &submitter)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || starter == "" {
		return err
	}
	rule, open, err := s.threadReader(ctx, tx, id, true)
	if err != nil {
		return err
	}
	// A reader may complete their own task, but that change must not
	// authorize work later when another run ends or a blocker clears.
	if actor != "" && !rule.people.mayStart(actor, submitter, owner) {
		for _, task := range tasks {
			if task.Agent != "" && task.State == TaskOpen && len(openWaits(tasks, task)) == 0 {
				return waitForTaskStarter(ctx, tx, id)
			}
		}
	}
	blocked, err := blockedTx(ctx, tx, id)
	if err != nil || blocked {
		return err
	}
	for _, task := range tasks {
		if task.Person != "" && task.State == TaskOpen && len(openWaits(tasks, task)) == 0 && open(task.Person) {
			if err := notifyReadyTask(ctx, tx, id, task); err != nil {
				return err
			}
		}
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id LEFT JOIN factory_job_provider_attempts p ON p.job_id=j.id
 WHERE m.thread_id=$1 AND (j.status IN ('queued','running') OR p.attempt_json::jsonb->>'uncertain'='true' AND NOT EXISTS(SELECT FROM factory_job_provider_outcomes WHERE job_id=j.id)))`, id).Scan(&busy); err != nil || busy {
		return err
	}

	var closed bool
	err = tx.QueryRowContext(ctx, `SELECT g.closed_at IS NOT NULL FROM factory_goal_threads m JOIN factory_goals g ON g.id=m.goal_id WHERE m.thread_id=$1 FOR SHARE OF g`, id).Scan(&closed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if closed {
		return nil
	}
	for _, task := range tasks {
		if task.Agent == "" || task.State != TaskOpen || len(openWaits(tasks, task)) != 0 {
			continue
		}
		var ran bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_ticket_task_runs WHERE task_id=$1 AND revision=$2)`, task.ID, task.Revision).Scan(&ran); err != nil {
			return err
		}
		if ran {
			continue
		}
		if !open(starter) || !rule.people.mayStart(starter, submitter, owner) {
			return waitForTaskStarter(ctx, tx, id)
		}
		current, err := s.threadMembersTx(ctx, tx, id, "")
		if err != nil {
			return err
		}
		var prompt strings.Builder
		prompt.WriteString(current.assignmentTask())
		prompt.WriteString("\n\nYour task: " + task.Text)
		for _, prior := range tasks {
			if prior.State == TaskDone && prior.Result != "" {
				prompt.WriteString("\nCompleted: " + prior.Text + "\nResult: " + prior.Result)
			}
		}
		var answer string
		err = tx.QueryRowContext(ctx, `SELECT e.body FROM factory_ticket_task_runs r JOIN factory_thread_entries e ON e.id=r.answer_id WHERE r.task_id=$1 AND r.revision=$2`, task.ID, task.Revision-1).Scan(&answer)
		if err == nil {
			line := current.inLine(task.ID)
			if len(line.Jobs) > 0 {
				if evidence := line.Jobs[len(line.Jobs)-1].Verification; evidence != nil && evidence.AwaitingAnswer != nil {
					prompt.WriteString("\nQuestion: " + evidence.AwaitingAnswer.Question)
				}
			}
			prompt.WriteString("\nAnswer: " + answer)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		req := ticketRequest(ThreadRepository(current), prompt.String(), task.Agent)
		req.line = task.ID
		job, err := s.admitStepMemberTx(ctx, tx, id, starter, starter, req, len(current.Jobs)+1)
		if errors.Is(err, ErrIssueChanged) {
			_, err = tx.ExecContext(ctx, `UPDATE factory_threads SET tasks_stopped=true,tasks_wait='A person must review the changed GitHub issue and start the tasks.' WHERE id=$1`, id)
			return err
		}
		if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrDeliveryBusy) || errors.Is(err, ErrStepActive) || errors.Is(err, ErrThreadBlocked) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO factory_ticket_task_runs(job_id,task_id,revision) VALUES($1,$2,$3)`, job, task.ID, task.Revision)
		return err
	}
	return nil
}

func (s *PostgresStore) finishTask(ctx context.Context, tx *sql.Tx, id, job string, status Status, e VerificationEvidence) error {
	if status == StatusSucceeded && e.AwaitingAnswer == nil {
		_, err := tx.ExecContext(ctx, `UPDATE factory_ticket_tasks k SET state='done',result=left($2,2000),finished_by=k.agent,finished_by_kind='agent',finished_at=(extract(epoch from clock_timestamp())*1000000)::bigint,revision=k.revision+1 FROM factory_ticket_task_runs r WHERE r.job_id=$1 AND k.id=r.task_id AND k.revision=r.revision AND k.state='open'`, job, e.words())
		if err != nil {
			return err
		}
	}
	tasks, err := readTasks(ctx, tx, id)
	if err != nil {
		return err
	}
	return s.advanceTasks(ctx, tx, id, tasks, "")
}

// A late finish cannot satisfy a task reopened or changed since admission.
func (s *PostgresStore) cancelChangedTask(ctx context.Context, tx *sql.Tx, id string, c TaskChange, tasks []TicketTask) error {
	var job, task string
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT r.job_id,r.task_id,r.revision FROM factory_ticket_task_runs r JOIN factory_jobs j ON j.id=r.job_id JOIN factory_ticket_tasks k ON k.id=r.task_id WHERE k.thread_id=$1 AND j.status IN ('queued','running')`, id).Scan(&job, &task, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	i := taskIndex(tasks, task)
	if i < 0 {
		return ErrInvalidTransition
	}
	if c.Do != TaskStop && tasks[i].Revision == revision && len(openWaits(tasks, tasks[i])) == 0 {
		return nil
	}
	if s.recoveryNeededWithQuery(ctx, tx, job) {
		if c.Do == TaskStop {
			return nil
		}
		return ErrInvalidTransition
	}
	if err := s.cancelTx(ctx, tx, job); err != nil {
		return err
	}
	if tasks[i].Revision == revision {
		tasks[i].Revision++
		_, err = tx.ExecContext(ctx, `UPDATE factory_ticket_tasks SET revision=revision+1 WHERE id=$1`, task)
	}
	return err
}

func waitForTaskStarter(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE factory_threads SET tasks_stopped=true,tasks_wait='A person who can start agents must start these tasks.' WHERE id=$1`, id)
	return err
}

func notifyReadyTask(ctx context.Context, tx *sql.Tx, id string, task TicketTask) error {
	_, err := tx.ExecContext(ctx, `WITH ready AS (
 UPDATE factory_ticket_tasks SET notified=revision WHERE id=$1 AND notified<>revision RETURNING person
 ), cycle AS (
 UPDATE factory_threads SET done_cycle=done_cycle+1 WHERE id=$2 AND EXISTS(SELECT FROM ready) RETURNING done_cycle
 ) INSERT INTO factory_thread_notifications(thread_id,done_cycle,owner,status) SELECT $2,done_cycle,person,'needs_answer' FROM ready,cycle`, task.ID, id)
	return err
}

func taskClaimAllowed(ctx context.Context, tx *sql.Tx, rule *projectRule, job string) (bool, error) {
	var starter, submitter, owner string
	err := tx.QueryRowContext(ctx, `SELECT j.submitter,t.submitter,COALESCE(t.owner,'') FROM factory_ticket_task_runs r JOIN factory_jobs j ON j.id=r.job_id JOIN factory_thread_jobs m ON m.job_id=j.id JOIN factory_threads t ON t.id=m.thread_id WHERE r.job_id=$1`, job).Scan(&starter, &submitter, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return rule.people.mayStart(starter, submitter, owner), nil
}

// RecoverTasks retries admission, never execution. Recheck the list under
// the same locks as a finish, including after another Controller won.
func (s *PostgresStore) RecoverTasks(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id FROM factory_threads t WHERE tasks_started_by<>'' AND NOT tasks_stopped AND completed_at IS NULL
 AND EXISTS(SELECT FROM factory_ticket_tasks k WHERE k.thread_id=t.id AND k.state='open' AND k.agent<>''
 AND NOT EXISTS(SELECT FROM factory_ticket_task_runs r WHERE r.task_id=k.id AND r.revision=k.revision)
 AND NOT EXISTS(SELECT FROM factory_ticket_task_waits w JOIN factory_ticket_tasks p ON p.id=w.waits_for WHERE w.task_id=k.id AND p.state='open'))
 AND NOT EXISTS(SELECT FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=t.id AND j.status IN ('queued','running'))`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var result error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.recoverTicketTasks(ctx, id); err != nil {
			result = err
		}
	}
	return result
}
func (s *PostgresStore) recoverTicketTasks(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `SELECT id FROM factory_threads WHERE id=$1 FOR UPDATE`, id); err != nil {
		return err
	}
	tasks, err := readTasks(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = s.advanceTasks(ctx, tx, id, tasks, ""); err != nil {
		return err
	}
	return tx.Commit()
}
