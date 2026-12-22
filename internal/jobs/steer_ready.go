package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// LiveSteerReady reports whether a note sent to the Job now could reach its
// agent before the next run: the current attempt announced live notes, its
// lease is valid, no stop is requested, and the interruption limit is not reached.
func (m *LocalManager) LiveSteerReady(ctx context.Context, jobID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	entry := m.jobs[jobID]
	if entry == nil || !m.liveAnnouncedLocked(jobID) || entry.snapshot.CancellationRequested || !time.Now().UTC().Before(entry.leaseUntil) {
		return false, nil
	}
	var highest int64
	for _, record := range m.comments {
		if record.entry.SteerJobID == jobID {
			highest = max(highest, record.entry.liveBatch)
		}
	}
	return highest < MaxLiveSteerBatches, nil
}

func (s *SQLiteStore) LiveSteerReady(ctx context.Context, jobID string) (bool, error) {
	return liveSteerReadySQL(ctx, s.db, `SELECT EXISTS(SELECT 1 FROM factory_worker_ownership o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=$1 AND j.status='running' AND o.generation>0 AND o.live_notes_generation=o.generation AND NOT j.cancellation_requested AND julianday(o.lease_until)>julianday('now'))`, jobID)
}

func (s *PostgresStore) LiveSteerReady(ctx context.Context, jobID string) (bool, error) {
	return liveSteerReadySQL(ctx, s.db, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=$1 AND j.status='running' AND o.generation>0 AND o.live_notes_generation=o.generation AND NOT j.cancellation_requested AND o.lease_until>clock_timestamp())`, jobID)
}

// liveSteerReadySQL checks the attempt state in one statement and then the
// number of interruption batches the Job has already taken.
func liveSteerReadySQL(ctx context.Context, db *sql.DB, attemptQuery, jobID string) (bool, error) {
	var attempt bool
	if err := db.QueryRowContext(ctx, attemptQuery, jobID).Scan(&attempt); err != nil {
		return false, errors.New("read live steer state")
	}
	if !attempt {
		return false, nil
	}
	var highest int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(live_batch),0) FROM factory_thread_entries WHERE steer_job_id=$1`, jobID).Scan(&highest); err != nil {
		return false, errors.New("read live steer batches")
	}
	return highest < MaxLiveSteerBatches, nil
}
