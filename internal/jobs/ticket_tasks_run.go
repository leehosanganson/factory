package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Both admission and the ticket are locked. Each revision gets at most one
// attempt: a failed run or a question must not become an automatic retry.
func (s *PostgresStore) advanceTasks(ctx context.Context, tx *sql.Tx, id string, tasks []TicketTask) error {
	var starter string
	err := tx.QueryRowContext(ctx, `SELECT tasks_started_by FROM factory_threads WHERE id=$1 AND NOT tasks_stopped AND completed_at IS NULL`, id).Scan(&starter)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || starter == "" {
		return err
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id LEFT JOIN factory_job_provider_attempts p ON p.job_id=j.id
 WHERE m.thread_id=$1 AND (j.status IN ('queued','running') OR p.attempt_json::jsonb->>'uncertain'='true' AND NOT EXISTS(SELECT FROM factory_job_provider_outcomes WHERE job_id=j.id)))`, id).Scan(&busy); err != nil || busy {
		return err
	}
	blocked, err := blockedTx(ctx, tx, id)
	if err != nil || blocked {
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
		req := ticketRequest(ThreadRepository(current), prompt.String(), task.Agent)
		req.line = task.ID
		job, err := s.admitStepMemberTx(ctx, tx, id, starter, starter, req, len(current.Jobs)+1)
		if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrIssueChanged) {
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
		_, err := tx.ExecContext(ctx, `UPDATE factory_ticket_tasks k SET state='done',result=left($2,2000),finished_by=k.agent,finished_by_kind='agent',finished_at=(extract(epoch from clock_timestamp())*1000000)::bigint,revision=k.revision+1 FROM factory_ticket_task_runs r WHERE r.job_id=$1 AND k.id=r.task_id AND k.revision=r.revision AND k.state='open'`, job, e.Reply)
		if err != nil {
			return err
		}
	}
	tasks, err := readTasks(ctx, tx, id)
	if err != nil {
		return err
	}
	return s.advanceTasks(ctx, tx, id, tasks)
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
