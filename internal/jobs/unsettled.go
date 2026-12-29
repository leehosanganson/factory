package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// An answer cannot finish a ticket while an earlier run may have sent work that Factory never confirmed.
// The ticket would say "No files were changed" and hide that work.

// refuseUnsettledAnswer checks the runs before job in the same ticket. The caller holds the job in tx.
func refuseUnsettledAnswer(ctx context.Context, tx *sql.Tx, job string) error {
	var unsettled bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_thread_jobs j JOIN factory_thread_jobs prev ON prev.thread_id=j.thread_id AND prev.position<j.position JOIN factory_job_provider_attempts p ON p.job_id=prev.job_id WHERE j.job_id=$1 AND NOT EXISTS(SELECT 1 FROM factory_job_provider_outcomes o WHERE o.job_id=prev.job_id))`, job).Scan(&unsettled); err != nil {
		return errors.New("check earlier provider attempts")
	}
	if unsettled {
		return ErrInvalidTransition
	}
	return nil
}

// refuseLocalAnswer applies the rule to a run in process, whose evidence and outcome are already stored.
func refuseLocalAnswer(ctx context.Context, tx *sql.Tx, job string, status Status) error {
	if status != StatusSucceeded {
		return nil
	}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=$1 AND NOT EXISTS(SELECT 1 FROM factory_job_provider_outcomes WHERE job_id=$1)`, job).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	var evidence VerificationEvidence
	if err != nil || json.Unmarshal([]byte(raw), &evidence) != nil {
		return errors.New("read verification evidence")
	}
	if !evidence.AnswerOnly() {
		return nil
	}
	return refuseUnsettledAnswer(ctx, tx, job)
}

func (j *job) unsettled() bool { return j.providerAttempt != nil && j.snapshot.Provider == nil }

func (m *LocalManager) refuseAnswerLocked(entry *job, status Status) error {
	thread := m.threads[entry.threadID]
	if thread == nil || status != StatusSucceeded || entry.snapshot.Provider != nil || entry.snapshot.Verification == nil || !entry.snapshot.Verification.AnswerOnly() {
		return nil
	}
	if thread.unsettled {
		return ErrInvalidTransition
	}
	for _, id := range thread.jobIDs {
		if id == entry.snapshot.ID {
			break
		}
		if earlier := m.jobs[id]; earlier != nil && earlier.unsettled() {
			return ErrInvalidTransition
		}
	}
	return nil
}
