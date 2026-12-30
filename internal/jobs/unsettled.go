package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// An answer cannot finish a ticket while an earlier run may have sent work that Factory never confirmed.
// The ticket would say "No files were changed" and hide that work.

// unsettledRuns reads the earlier runs of a ticket that saved a provider attempt without an outcome.
// Only PostgreSQL sends again, so only it can have a later send whose answer is missing.
const (
	ticketRuns         = ` FROM factory_thread_jobs j JOIN factory_thread_jobs prev ON prev.thread_id=j.thread_id AND prev.position<j.position`
	unsettledRuns      = `SELECT p.attempt_json,COALESCE(e.evidence_json,''),%s%s JOIN factory_job_provider_attempts p ON p.job_id=prev.job_id LEFT JOIN factory_job_verification_evidence e ON e.job_id=prev.job_id WHERE j.job_id=$1 AND NOT EXISTS(SELECT 1 FROM factory_job_provider_outcomes o WHERE o.job_id=prev.job_id)`
	postgresSentAgain  = `EXISTS(SELECT 1 FROM factory_deliveries d WHERE d.job_id=prev.job_id AND ` + deliveryState + ` IN ('send','check','sending','checking','uncertain'))`
	sqliteNeverResends = `FALSE`
)

// neverSent says whether a run ended with proof that its commit did not arrive: the provider refused the push,
// or Factory held it back.
func neverSent(attempt ProviderAttempt, evidence *VerificationEvidence) bool {
	return !attempt.Uncertain && evidence != nil && !evidence.Failure.DescriptionRefused() && (evidence.Failure.PublicationRefused() || evidence.Failure == FailureNotFound || evidence.Failure == FailureSecret)
}

// refuseUnsettledAnswer checks the runs before job in the same ticket. The caller holds the job in tx.
func refuseUnsettledAnswer(ctx context.Context, tx *sql.Tx, job, sentAgain, runs string) error {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(unsettledRuns, sentAgain, runs), job)
	if err != nil {
		return errors.New("check earlier provider attempts")
	}
	defer rows.Close()
	for rows.Next() {
		var rawAttempt, rawEvidence string
		var again bool
		var attempt ProviderAttempt
		var evidence VerificationEvidence
		if err := rows.Scan(&rawAttempt, &rawEvidence, &again); err != nil || json.Unmarshal([]byte(rawAttempt), &attempt) != nil {
			return errors.New("read earlier provider attempt")
		}
		if rawEvidence != "" && json.Unmarshal([]byte(rawEvidence), &evidence) != nil {
			return errors.New("read earlier verification evidence")
		}
		if again || !neverSent(attempt, &evidence) {
			return ErrInvalidTransition
		}
	}
	if rows.Err() != nil {
		return errors.New("check earlier provider attempts")
	}
	return nil
}

// refuseLocalAnswer applies the rule to a run in process, whose evidence and outcome are already stored.
func refuseLocalAnswer(ctx context.Context, tx *sql.Tx, job string, status Status, sentAgain string) error {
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
	return refuseUnsettledAnswer(ctx, tx, job, sentAgain, ticketRuns)
}

func (j *job) unsettled() bool {
	return j.providerAttempt != nil && j.snapshot.Provider == nil && !neverSent(*j.providerAttempt, j.snapshot.Verification)
}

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
