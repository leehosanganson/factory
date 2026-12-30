package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// GitHubChecks belongs to the commit in the adjacent CheckReport, never to a branch.
type GitHubChecks struct {
	State  string          `json:"state"`
	Failed []GitHubFailure `json:"failed,omitempty"`
}
type GitHubFailure struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Required bool   `json:"required"`
}

func (s ThreadSnapshot) githubChecks() *GitHubChecks {
	if len(s.Steps) == 0 || len(s.Jobs) == 0 || s.Thread.CompletedAt != nil {
		return nil
	}
	step := s.Steps[len(s.Steps)-1]
	if step.JobID != s.Jobs[len(s.Jobs)-1].ID {
		return nil
	}
	return step.GitHub
}

func (g *GitHubChecks) blocks() bool { return g != nil && g.State != "passed" }

// Claim only the queue row. Never keep a connection or a ticket lock during HTTP.
type GitHubWait struct {
	Thread, Job string
	lease       time.Time
	failures    int
}

func (s *PostgresStore) ClaimGitHubWait(ctx context.Context) (*GitHubWait, error) {
	var w GitHubWait
	err := s.db.QueryRowContext(ctx, `WITH candidate AS (
 SELECT q.job_id,m.thread_id FROM factory_github_check_waits q
 JOIN factory_thread_jobs m ON m.job_id=q.job_id WHERE q.due<=now()
 ORDER BY q.due LIMIT 1 FOR UPDATE OF q SKIP LOCKED)
 UPDATE factory_github_check_waits q SET due=now()+interval '1 minute'
 FROM candidate c WHERE c.job_id=q.job_id RETURNING c.thread_id,q.job_id,q.due,q.failures`).Scan(&w.Thread, &w.Job, &w.lease, &w.failures)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &w, err
}

func (w GitHubWait) Delivery(snapshot ThreadSnapshot) (*Snapshot, string) {
	if !snapshot.githubChecks().blocks() {
		return nil, ""
	}
	step := snapshot.Steps[len(snapshot.Steps)-1]
	if step.JobID != w.Job || step.Report == nil || step.Report.Stale {
		return nil, ""
	}
	return snapshot.DeliveredResult(), step.Report.Commit
}

// FinishGitHubWait fences late replies by both lease and latest job. A push
// invalidates the agent's proof too, so it requires a new Check, not just CI.
func (s *PostgresStore) FinishGitHubWait(ctx context.Context, w GitHubWait, g *GitHubChecks) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var open bool
	if err = tx.QueryRowContext(ctx, `SELECT completed_at IS NULL FROM factory_threads WHERE id=$1 FOR UPDATE`, w.Thread).Scan(&open); err != nil {
		return err
	}
	var current bool
	err = tx.QueryRowContext(ctx, `DELETE FROM factory_github_check_waits WHERE job_id=$1 AND due=$2 RETURNING job_id=(SELECT job_id FROM factory_thread_jobs WHERE thread_id=$3 ORDER BY position DESC LIMIT 1)`, w.Job, w.lease, w.Thread).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// A dashboard read can also observe a push during the poll. Serialize
	// against that observation before accepting a reply for the previous SHA.
	var stale bool
	if err = tx.QueryRowContext(ctx, `SELECT report::jsonb ? 'stale' FROM factory_ticket_steps WHERE job_id=$1 FOR UPDATE`, w.Job).Scan(&stale); err != nil {
		return err
	}
	if stale {
		g = &GitHubChecks{State: "stale"}
	}
	if !open || !current {
		return tx.Commit()
	}
	if g != nil && (g.State == "waiting" || g.State == "offline") {
		// One look takes about five requests; GitHub allows 5,000 an hour.
		failures, delay := 0, 60
		if g.State == "offline" {
			failures = min(w.failures+1, 6)
			delay = min(15<<failures, 600)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO factory_github_check_waits(job_id,due,failures) VALUES($1,now()+$2 * interval '1 second',$3)`, w.Job, delay, failures); err != nil {
			return err
		}
	}
	var data any
	stale = false
	if g != nil {
		raw, err := json.Marshal(g)
		if err != nil {
			return err
		}
		data = string(raw)
		stale = g.State == "stale"
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_ticket_steps SET github_checks=$2,report=CASE WHEN $3 THEN jsonb_set(report::jsonb,'{stale}','true')::text ELSE report END WHERE job_id=$1`, w.Job, data, stale); err != nil {
		return err
	}
	status, err := postgresThreadStatus(ctx, tx, w.Thread)
	if err != nil {
		return err
	}
	if threadNotifies(status) {
		if err = s.insertThreadNotification(ctx, tx, w.Thread, status); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *PostgresStore) stopGitHubWait(ctx context.Context, tx *sql.Tx, snap ThreadSnapshot, actor, previous, next string) error {
	g := snap.githubChecks()
	if !g.blocks() || g.State == "stopped" || previous != g.State || next != OwnerStep && next != SkipStep {
		return ErrInvalidTransition
	}
	job := snap.Steps[len(snap.Steps)-1].JobID
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_github_check_waits WHERE job_id=$1`, job); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_ticket_steps SET github_checks='{"state":"stopped"}',report=jsonb_set(report::jsonb,'{stale}','true')::text WHERE job_id=$1`, job); err != nil {
		return err
	}
	if next == OwnerStep && snap.Thread.Owner != actor {
		return s.applyOwnerTx(ctx, tx, snap.Thread, actor, ownerChange{OwnerChoice: OwnerChoice{Owner: actor, Chosen: true}})
	}
	return nil
}
