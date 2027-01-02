package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// HandInPlan holds the decisions that need the final state of the run. It never comes from the Worker.
type HandInPlan struct {
	Results     []string
	AddList     func(*VerificationEvidence, []string)
	Assignments []HandInAssignment
	Tasks       *HandInTaskFile
	Notebook    bool
}

type HandInAssignment struct {
	Position                         int
	ThreadID, Repository, Actor, Via string
	SourceThreadID                   string
	noPublish                        bool
	Operator, New                    bool
	Agent, Owner, Name, Comment      string
	Link, File                       string
}

func (s *PostgresStore) FinishHandInAttempt(a AttemptHandle, evidence VerificationEvidence, publication *RemotePublicationResult, plan HandInPlan) error {
	return s.finishRemoteAttempt(a, StatusSucceeded, evidence, publication, &plan)
}

// The finish owns the Job lock. A retry sees its receipt instead of admitting another run.
func (s *PostgresStore) assignHandInTx(ctx context.Context, tx *sql.Tx, job string, noPublish bool, plan *HandInPlan) error {
	if len(plan.Assignments) == 0 {
		return nil
	}
	var steps int
	if err := tx.QueryRowContext(ctx, `SELECT assignment_steps FROM factory_jobs WHERE id=$1`, job).Scan(&steps); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, a := range plan.Assignments {
		reason := "the ticket was named twice"
		if !seen[a.ThreadID] {
			seen[a.ThreadID] = true
			var err error
			a.noPublish = noPublish && !plan.Notebook
			reason, err = s.giveTicketTx(ctx, tx, a, steps)
			if err != nil {
				return err
			}
		}
		result := "+" + a.Link + ", " + a.Name
		if reason != "" {
			result = "-" + a.File + ": " + reason
			if a.New {
				result = "+" + a.Link + ", not assigned: " + reason
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE factory_rest_hand_ins SET result=$3 WHERE job_id=$1 AND position=$2 AND result=''`, job, a.Position, result)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrInvalidTransition
		}
		plan.Results[a.Position] = result
	}
	return nil
}

func (s *PostgresStore) giveTicketTx(ctx context.Context, tx *sql.Tx, a HandInAssignment, steps int) (string, error) {
	if _, err := tx.ExecContext(ctx, `SELECT id FROM factory_threads WHERE id=$1 FOR UPDATE`, a.ThreadID); err != nil {
		return "", err
	}
	current, err := s.threadSnapshotTx(ctx, tx, a.ThreadID, "")
	t := current.Thread
	if errors.Is(err, ErrNotFound) || err == nil && (!threadOwnerMayChange(a.Actor, a.Operator, t.Submitter, t.Owner) || ThreadRepository(current) != a.Repository) {
		return "the ticket is not available", nil
	}
	if err != nil {
		return "", err
	}
	rule, canOpen, err := s.threadReader(ctx, tx, t.ID, true)
	if err != nil {
		return "", err
	}
	if !canOpen(a.Actor) || a.Owner != "" && !canOpen(a.Owner) {
		return "the ticket is not available", nil
	}
	switch {
	case t.CompletedAt != nil:
		return "the ticket is complete", nil
	case current.activeStep() != "" || a.noPublish && a.Agent != "" && len(current.Steps) > 0:
		return "only a person can change ticket steps", nil
	case t.Status == ThreadStatusNeedsAnswer:
		return "the ticket waits for an answer", nil
	case t.Status != ThreadStatusTodo && t.Status != ThreadStatusDone:
		return "the ticket already has work in progress", nil
	}
	if blocked, err := blockedTx(ctx, tx, t.ID); err != nil {
		return "", err
	} else if blocked && a.Agent != "" {
		return "the ticket is waiting for another ticket", nil
	}
	// The run belongs to the requester, even if another person reviews it.
	waiting := a.Agent != "" && steps >= 5
	var jobID string
	if a.Agent != "" && !waiting {
		request, ok := assignmentRequest(current, a.Agent)
		if !ok {
			return "the ticket cannot start now", nil
		}
		// Hand-ins can only target the source project. Carry the locked job's choice, not the target's history.
		request.NoPublish = a.noPublish
		var starter string
		if a.SourceThreadID != "" {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(owner,'') FROM factory_threads WHERE id=$1`, a.SourceThreadID).Scan(&starter); err != nil {
				return "", err
			}
			// An open project does not by itself require an enabled account.
			if starter != "" && (rule.people == nil || !rule.people.IsEnabled(starter) || !canOpen(starter)) {
				starter = ""
			}
		}
		jobID, err = s.admitStepMemberTx(ctx, tx, t.ID, a.Actor, starter, request, len(current.Jobs)+1)
		if errors.Is(err, ErrIssueChanged) {
			return "a person must start a GitHub issue", nil
		}
		if errors.Is(err, ErrQueueFull) {
			return "the queue is full", nil
		}
		if err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET assignment_steps=$2 WHERE id=$1`, jobID, steps+1); err != nil {
			return "", err
		}
	}
	// A person must start this ticket now, so an earlier waiting start may not. Admitting the run above used it up.
	if jobID == "" {
		if err := clearPending(ctx, tx, t.ID); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=$2 WHERE id=$1`, t.ID, a.Agent); err != nil {
		return "", err
	}
	if a.Owner != "" && a.Owner != t.Owner {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET started_at=NULL,owner=$2,owner_changed_by=$3,owner_changed_at=clock_timestamp() WHERE id=$1`, t.ID, a.Owner, a.Actor); err != nil {
			return "", err
		}
	}
	if err := markThreadChanged(ctx, tx, t.ID, personOrVia(a.Actor, a.Via)); err != nil {
		return "", err
	}
	notify := a.Owner
	if waiting {
		notify = a.Actor
	}
	if notify != "" {
		if err := s.notifyAssignedTx(ctx, tx, t.ID, "", notify, true); err != nil {
			return "", err
		}
	}
	if !a.New {
		if err := a.assignmentCommentTx(ctx, tx, jobID != ""); err != nil {
			return "", err
		}
	}
	if waiting {
		return "", a.commentTx(ctx, tx, "This ticket waits for a person to start it.", "none")
	}
	return "", nil
}

// A hand-off is a comment, not another request for mention replies.
func (a HandInAssignment) assignmentCommentTx(ctx context.Context, tx *sql.Tx, queued bool) error {
	body := a.Comment
	if body == "" {
		body = "Assigned to " + a.Name + "."
	}
	delivery := "none"
	if queued {
		delivery = "next_run"
	}
	return a.commentTx(ctx, tx, body, delivery)
}

func (a HandInAssignment) commentTx(ctx context.Context, tx *sql.Tx, body, delivery string) error {
	id, err := newJobID()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_thread_entries(id,thread_id,kind,author_kind,author,body,delivery,created_at,idempotency_key,mentions,via) VALUES($1,$2,'comment','person',$3,$4,$5,$6,$1,'[]',$7)`, id, a.ThreadID, a.Actor, body, delivery, time.Now().UTC().Format(time.RFC3339Nano), a.Via)
	return err
}
