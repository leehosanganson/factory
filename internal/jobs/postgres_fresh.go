package restjobs

import (
	"context"
	"fmt"
)

// A later move, even back to the same computer, invalidates the confirmation.
func freshDestination(worker, agent string, revision uint64) string {
	return fmt.Sprintf("%s/%s/%d", worker, agent, revision)
}

// ConfirmedFreshCopy distinguishes an approved move from one still waiting for files.
func (s *PostgresStore) ConfirmedFreshCopy(ctx context.Context, job, worker, agent string, revision uint64) (bool, error) {
	var confirmed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_thread_jobs current
	 JOIN factory_thread_jobs prior ON prior.thread_id=current.thread_id AND prior.position<=current.position
	 JOIN factory_jobs j ON j.id=prior.job_id WHERE current.job_id=$1 AND j.status='queued' AND j.request_json::jsonb->>'_fresh'=$2)`, job, freshDestination(worker, agent, revision)).Scan(&confirmed)
	return confirmed, err
}

// FreshCopy checks or records permission to start this queued run without its
// predecessor's files. Only the Controller writes _fresh; it isn't a Request
// field. The admission receipt and the queue position stay unchanged.
func (s *PostgresStore) FreshCopy(ctx context.Context, thread, job, person, worker, agent string, revision uint64, confirm bool) (bool, error) {
	target := freshDestination(worker, agent, revision)
	const eligible = ` factory_thread_jobs m JOIN factory_threads t ON t.id=m.thread_id
 WHERE j.id=m.job_id AND m.thread_id=$1 AND j.id=$2 AND t.thread_sessions AND t.completed_at IS NULL
 AND (t.submitter=$3 OR t.owner=$3) AND j.status='queued' AND NOT j.cancellation_requested
 AND j.request_json::jsonb->>'agent'=$4 AND COALESCE(j.request_json::jsonb->>'_fresh','')<>$5
 AND NOT EXISTS (SELECT 1 FROM factory_thread_jobs other JOIN factory_jobs run ON run.id=other.job_id
 LEFT JOIN factory_rest_worker_ownership owner ON owner.job_id=other.job_id
 ` + postgresMoveState + `
 WHERE other.thread_id=t.id AND other.position<m.position AND (run.status IN ('queued','running') OR (owner.worker_id=$6 AND NOT move.pending)))`
	args := []any{thread, job, person, agent, target, worker}
	if !confirm {
		var ok bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_jobs j,`+eligible+`)`, args...).Scan(&ok)
		return ok, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE factory_jobs j SET request_json=(j.request_json::jsonb || jsonb_build_object('_fresh',$5::text))::text, updated_at=clock_timestamp() FROM`+eligible, args...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	if err := markThreadChanged(ctx, tx, thread, Changer{ChangerPerson, person}); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
