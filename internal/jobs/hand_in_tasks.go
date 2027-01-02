package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// HandInTaskFile comes from the Controller, never the Worker. The finish owns
// the retry receipt, so all its lines and the run commit together.
type HandInTaskFile struct {
	Position               int
	ThreadID, Actor, Agent string
	Operator               bool
	Lines                  []HandInTask
}

type HandInTask struct {
	Text, Person, Agent string
	Title, Refusal      string
}

func (s *PostgresStore) addHandInTasksTx(ctx context.Context, tx *sql.Tx, job string, plan *HandInPlan, taskRun bool) error {
	f := plan.Tasks
	var submitter, owner string
	// A mention, unlike a task run, has no row in factory_thread_jobs to lock the ticket through.
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,'') FROM factory_threads WHERE id=$1 FOR UPDATE`, f.ThreadID).Scan(&submitter, &owner); err != nil {
		return err
	}
	_, open, err := s.threadReader(ctx, tx, f.ThreadID, true)
	if err != nil {
		return err
	}
	tasks, err := readTasks(ctx, tx, f.ThreadID)
	if err != nil {
		return err
	}
	var results []string
	limited, added := false, false
	for i, line := range f.Lines {
		reason := line.Refusal
		switch {
		case !threadOwnerMayChange(f.Actor, f.Operator, submitter, owner) || !open(f.Actor) || f.Agent == "":
			reason = "the person who asked cannot change this ticket"
		case line.Person != "" && !open(line.Person):
			reason = "choose someone who can open this ticket"
		case reason == "":
			c := TaskChange{Do: TaskAdd, Key: job, Text: &line.Text, Agent: f.Agent}
			if line.Person != "" {
				c.Person = &line.Person
			} else if line.Agent != "" {
				c.TaskAgent = &line.Agent
			}
			var list TaskList
			if _, err = c.normalize(); err == nil {
				err = applyTaskTx(ctx, tx, f.ThreadID, f.Actor, c, tasks, &list)
			}
			switch {
			case err == nil:
				tasks = list.Tasks
				task := tasks[len(tasks)-1]
				if task.Person == "" && task.Agent == "" && (line.Person != "" || line.Agent != "") {
					limited = true
				}
				added = true
				results = append(results, "+Task: "+line.Title)
				continue
			case errors.Is(err, ErrInvalidInput):
				reason = "use one line of 1 to 500 characters"
			case errors.Is(err, ErrThreadClosed):
				reason = "the ticket is complete"
			case errors.Is(err, ErrTasksAndCheck), errors.Is(err, ErrTooManyTasks):
				reason = err.Error()
			default:
				return err
			}
		}
		results = append(results, fmt.Sprintf("-Task %d: %s", i+1, reason))
	}
	if limited {
		results = append(results, "+After ten tasks from agents, a person must assign the rest.")
	}
	receipt, err := tx.ExecContext(ctx, `UPDATE factory_rest_hand_ins SET result=$3 WHERE job_id=$1 AND position=$2 AND result=''`, job, f.Position, strings.Join(results, "\n"))
	if err != nil {
		return err
	}
	if n, _ := receipt.RowsAffected(); n != 1 {
		return ErrInvalidTransition
	}
	plan.Results[f.Position] = results[0]
	plan.Results = append(plan.Results, results[1:]...)
	// finishTask advances after marking the current task done.
	if added && !taskRun {
		return s.advanceTasks(ctx, tx, f.ThreadID, tasks, f.Actor)
	}
	return nil
}
