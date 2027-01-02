package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

var errTasks = errors.New("ticket tasks unavailable")

// openTaskSQL is true for a ticket, t, with an open task.
const openTaskSQL = `EXISTS (SELECT 1 FROM factory_ticket_tasks k WHERE k.thread_id=t.id AND k.state='open')`

func (s sqlAssetIDs) TicketTasks(ctx context.Context, id string) ([]TicketTask, error) {
	return readTasks(ctx, s.db, id)
}

// readTasks uses one statement, so a list and its waits are always of one moment.
func readTasks(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id string) ([]TicketTask, error) {
	rows, err := q.QueryContext(ctx, `SELECT k.id,k.position,k.text,k.person,k.agent,t.tasks_wait,k.state,k.result,COALESCE(k.finished_by,''),COALESCE(k.finished_by_kind,''),COALESCE(k.finished_at,0),
 k.revision,k.added_by,k.added_by_kind,k.added_at,COALESCE(w.waits_for,''),
 EXISTS(SELECT 1 FROM factory_ticket_task_runs r WHERE r.task_id=k.id) FROM factory_ticket_tasks k JOIN factory_threads t ON t.id=k.thread_id LEFT JOIN factory_ticket_task_waits w ON w.task_id=k.id
 WHERE k.thread_id=$1 ORDER BY k.position,k.id`, id)
	if err != nil {
		return nil, errTasks
	}
	defer rows.Close()
	var tasks []TicketTask
	for rows.Next() {
		var t TicketTask
		var finished, added int64
		var wait string
		if err := rows.Scan(&t.ID, &t.position, &t.Text, &t.Person, &t.Agent, &t.WaitReason, &t.State, &t.Result, &t.FinishedBy, &t.FinishedByKind, &finished, &t.Revision, &t.AddedBy, &t.AddedByKind, &added, &wait, &t.ran); err != nil {
			return nil, errTasks
		}
		if n := len(tasks); n == 0 || tasks[n-1].ID != t.ID {
			if finished != 0 {
				t.FinishedAt = time.UnixMicro(finished).UTC()
			}
			t.AddedAt = time.UnixMicro(added).UTC()
			tasks = append(tasks, t)
		}
		if last := &tasks[len(tasks)-1]; wait != "" {
			last.WaitsFor = append(last.WaitsFor, wait)
		}
	}
	if rows.Err() != nil {
		return nil, errTasks
	}
	return arrangeTasks(tasks), nil
}

// writeTasks stores the difference between two lists.
func writeTasks(ctx context.Context, tx *sql.Tx, id string, old, next []TicketTask) error {
	for _, t := range old {
		if taskIndex(next, t.ID) >= 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_ticket_tasks WHERE id=$1`, t.ID); err != nil {
			return errTasks
		}
	}
	var waits []TicketTask
	for _, t := range next {
		i := taskIndex(old, t.ID)
		if i >= 0 && old[i].Revision == t.Revision {
			if old[i].position != t.position {
				if _, err := tx.ExecContext(ctx, `UPDATE factory_ticket_tasks SET position=$1 WHERE id=$2`, t.position, t.ID); err != nil {
					return errTasks
				}
			}
			if !slices.Equal(old[i].WaitsFor, t.WaitsFor) {
				waits = append(waits, t)
			}
			continue
		}
		waits = append(waits, t)
		var finished any
		if !t.FinishedAt.IsZero() {
			finished = t.FinishedAt.UnixMicro()
		}
		var err error
		if i < 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO factory_ticket_tasks(id,thread_id,position,text,person,state,result,revision,added_by,added_by_kind,added_at,agent) VALUES($1,$2,$3,$4,$5,$6,'',$7,$8,$9,$10,$11)`,
				t.ID, id, t.position, t.Text, t.Person, t.State, t.Revision, t.AddedBy, t.AddedByKind, t.AddedAt.UnixMicro(), t.Agent)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE factory_ticket_tasks SET position=$1,text=$2,person=$3,state=$4,result=$5,finished_by=NULLIF($6,''),finished_by_kind=NULLIF($7,''),finished_at=$8,revision=$9,agent=$11 WHERE id=$10`,
				t.position, t.Text, t.Person, t.State, t.Result, t.FinishedBy, t.FinishedByKind, finished, t.Revision, t.ID, t.Agent)
		}
		if err != nil {
			return errTasks
		}
	}
	for _, t := range waits {
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_ticket_task_waits WHERE task_id=$1`, t.ID); err != nil {
			return errTasks
		}
		for _, wait := range t.WaitsFor {
			if _, err := tx.ExecContext(ctx, `INSERT INTO factory_ticket_task_waits(task_id,waits_for) VALUES($1,$2)`, t.ID, wait); err != nil {
				return errTasks
			}
		}
	}
	return nil
}

func changeTask(actor, hash string, change TaskChange, result *TaskList) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		tasks, err := readTasks(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := change.owned(tasks, actor); err != nil {
			return err
		}
		var storedHash, taskID string
		switch err := tx.QueryRowContext(ctx, `SELECT request_hash,task_id FROM factory_ticket_task_idempotency WHERE principal_id=$1 AND thread_id=$2 AND key=$3`, actor, id, change.Key).Scan(&storedHash, &taskID); {
		case err == nil && storedHash != hash:
			return ErrIdempotencyConflict
		case err == nil:
			*result = TaskList{Tasks: tasks, TaskID: taskID, Replayed: true}
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return errTasks
		}
		if err := applyTaskTx(ctx, tx, id, actor, change, tasks, result); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_ticket_task_idempotency(principal_id,thread_id,key,request_hash,task_id) VALUES($1,$2,$3,$4,$5)`, actor, id, change.Key, hash, result.TaskID); err != nil {
			return errTasks
		}
		return nil
	}
}

// The ticket is locked. A direct change and a Worker finish have separate retry receipts.
func applyTaskTx(ctx context.Context, tx *sql.Tx, id, actor string, change TaskChange, tasks []TicketTask, result *TaskList) error {
	if change.Do == TaskRetry || change.Do == TaskRemove {
		var linked bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_ticket_task_runs r JOIN factory_jobs j ON j.id=r.job_id WHERE task_id=$1 AND ($2 OR revision=$3 AND j.status IN ('failed','succeeded','canceled')))`, change.ID, change.Do == TaskRemove, change.Revision).Scan(&linked); err != nil {
			return errTasks
		}
		if linked == (change.Do == TaskRemove) {
			return ErrInvalidTransition
		}
	}
	if change.BadPerson {
		return ErrTaskPerson
	}
	var closed bool
	var added int
	if err := tx.QueryRowContext(ctx, `SELECT completed_at IS NOT NULL,agent_tasks_added FROM factory_threads WHERE id=$1`, id).Scan(&closed, &added); err != nil {
		return errTasks
	}
	if closed {
		return ErrThreadClosed
	}
	if change.Do == TaskAdd {
		var paired bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_ticket_steps s LEFT JOIN factory_thread_jobs m ON m.job_id=s.job_id WHERE m.thread_id=$1 OR s.withdrawn_thread=$1)`, id).Scan(&paired); err != nil {
			return errTasks
		}
		if paired {
			return ErrTasksAndCheck
		}
	}
	next, taskID, err := change.apply(slices.Clone(tasks), actor, added)
	if err != nil {
		*result = TaskList{Tasks: tasks}
		return err
	}
	if !sameTasks(next, tasks) {
		if err := writeTasks(ctx, tx, id, tasks, next); err != nil {
			return err
		}
		if change.agentAddition() {
			if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent_tasks_added=agent_tasks_added+1 WHERE id=$1`, id); err != nil {
				return errTasks
			}
		}
		if err := markThreadChanged(ctx, tx, id, change.changer(actor)); err != nil {
			return err
		}
	}
	*result = TaskList{Tasks: next, TaskID: taskID}
	return nil
}

func changeTaskIn(actor string, change TaskChange, run func(actor string, change func(context.Context, *sql.Tx, string) error) error) (TaskList, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return TaskList{}, err
	}
	hash, err := change.normalize()
	if err != nil {
		return TaskList{}, err
	}
	var list TaskList
	err = run(actor, changeTask(actor, hash, change, &list))
	return list, err
}

func (s *SQLiteStore) ChangeTicketTaskAs(id, actor string, operator bool, change TaskChange) (TaskList, error) {
	if change.Do == TaskStart || change.Do == TaskStop || change.Do == TaskRetry || change.TaskAgent != nil && *change.TaskAgent != "" {
		return TaskList{}, ErrAgentTasks
	}
	return changeTaskIn(actor, change, func(actor string, apply func(context.Context, *sql.Tx, string) error) error {
		_, err := s.changeThreadAs(id, actor, operator || change.Own, apply)
		return err
	})
}

func (s *PostgresStore) ChangeTicketTaskAs(id, actor string, operator bool, change TaskChange) (TaskList, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return TaskList{}, err
	}
	hash, err := change.normalize()
	if err != nil {
		return TaskList{}, err
	}
	var list TaskList
	_, err = s.changeThreadAs(id, actor, operator || change.Own, true, func(ctx context.Context, tx *sql.Tx, id string) error {
		if err := changeTask(actor, hash, change, &list)(ctx, tx, id); err != nil || list.Replayed {
			return err
		}
		if change.Above != "" || change.Below != "" {
			// A move keeps the revision, so a person whose task waits again must be told again when it is ready.
			if _, err := tx.ExecContext(ctx, `UPDATE factory_ticket_tasks k SET notified=0 WHERE k.thread_id=$1 AND k.notified<>0
 AND EXISTS(SELECT FROM factory_ticket_task_waits w JOIN factory_ticket_tasks p ON p.id=w.waits_for WHERE w.task_id=k.id AND p.state='open')`, id); err != nil {
				return errTasks
			}
		}
		if change.IssueVersion != "" {
			if err := reviewIssueTx(ctx, tx, id, []string{change.IssueVersion}); err != nil {
				return err
			}
		}
		if change.Do == TaskStart {
			if len(list.Tasks) == 0 {
				return ErrInvalidTransition
			}
			if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET tasks_started_by=$2,tasks_stopped=false,tasks_wait='' WHERE id=$1`, id, actor); err != nil {
				return err
			}
		}
		if change.Do == TaskStop {
			if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET tasks_stopped=true WHERE id=$1`, id); err != nil {
				return err
			}
		}
		if err := s.cancelChangedTask(ctx, tx, id, change, list.Tasks); err != nil {
			return err
		}
		if err := s.advanceTasks(ctx, tx, id, list.Tasks, actor); err != nil {
			return err
		}
		if change.Do == TaskStart || change.Do == TaskRetry || change.Own {
			var reason string
			if err := tx.QueryRowContext(ctx, `SELECT tasks_wait FROM factory_threads WHERE id=$1`, id).Scan(&reason); err != nil {
				return err
			}
			for i := range list.Tasks {
				list.Tasks[i].WaitReason = reason
			}
		}
		return nil
	})
	return list, err
}

// LastTaskThread returns the ticket to recheck for a merge after a Worker finish.
func (s *PostgresStore) LastTaskThread(ctx context.Context, job string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT t.id FROM factory_ticket_task_runs r JOIN factory_ticket_tasks task ON task.id=r.task_id JOIN factory_threads t ON t.id=task.thread_id
 WHERE r.job_id=$1 AND task.state='done' AND task.revision=r.revision+1 AND t.completed_at IS NULL AND NOT `+openTaskSQL, job).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// checkTasks refuses to finish a ticket with an open task. A merge is only put off: the last task finishes the ticket.
func checkTasks(ctx context.Context, tx *sql.Tx, id string, merged bool) error {
	var open bool
	if err := tx.QueryRowContext(ctx, `SELECT `+openTaskSQL+` FROM factory_threads t WHERE t.id=$1`, id).Scan(&open); err != nil {
		return errTasks
	}
	return tasksOpen(open, merged)
}

func tasksOpen(open, merged bool) error {
	switch {
	case !open:
		return nil
	case merged:
		return ErrNotFound
	}
	return ErrTasksOpen
}
