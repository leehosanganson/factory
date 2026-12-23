package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
)

// The controller knows about live project registrations as well as static aliases.
// The lookup must not call back into the store: it runs inside a terminal transition.
type stopPolicy struct {
	allowed atomic.Pointer[func(string) bool]
}

func (p *stopPolicy) SetStopRepositoryAllowed(allowed func(string) bool) { p.allowed.Store(&allowed) }
func (p *stopPolicy) allowsStopRun(repository string) bool {
	allowed := p.allowed.Load()
	return allowed == nil || (*allowed)(repository)
}

// Reuse ordinary comment admission with the validated agent saved at submission.
func (entry ThreadEntry) followup(snapshot ThreadSnapshot, config Config, allowed func(string) bool) *Request {
	c := Comment{Author: entry.Author, Key: entry.Key, Body: entry.Body, Agent: entry.stopAgent, CanStart: allowed(ThreadRepository(snapshot))}
	request, _, err := c.followupRequest(snapshot, config.MaxTaskBytes)
	if err != nil {
		return nil
	}
	return request
}

func (m *LocalManager) startStoppedLocked(thread *threadRecord, jobID string) {
	if thread.pendingStops == 0 {
		return
	}
	var first *ThreadEntry
	for i := range m.comments {
		e := &m.comments[i].entry
		if e.SteerJobID == jobID && e.Delivery == "pending" {
			thread.pendingStops--
			e.Delivery = "next_run"
			if first == nil {
				first = e
			}
		}
	}
	if first == nil || m.closed {
		return
	}
	if request := first.followup(m.threadSnapshotLocked(thread), m.config, m.allowsStopRun); request != nil {
		if job, err := m.admitMemberLocked(thread, first.Author, *request); err == nil {
			first.JobID, first.Delivery = job.ID, "none"
		}
	}
}

func startStoppedTx(ctx context.Context, tx *sql.Tx, store commentStore, config Config, threadID, jobID string) error {
	const pending = ` WHERE thread_id=$1 AND steer_job_id=$2 AND delivery='pending'`
	_, postgres := store.(*PostgresStore)
	first, err := scanComment(tx.QueryRowContext(ctx, commentSelectSQL(postgres)+` AND steer_job_id=$2 AND delivery='pending' ORDER BY seq LIMIT 1`, threadID, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Only the first instruction becomes the task. All others go through normal note delivery.
	if _, err = tx.ExecContext(ctx, `UPDATE factory_thread_entries SET delivery='next_run'`+pending, threadID, jobID); err != nil {
		return err
	}
	// Disposition holds the recovery lock. Read members without deriving recovery status.
	snapshot, err := store.threadMembersTx(ctx, tx, threadID, "")
	if err != nil {
		return err
	}
	request := first.followup(snapshot, config, store.allowsStopRun)
	if request == nil {
		return nil
	}
	id, err := store.admitMemberTx(ctx, tx, threadID, first.Author, *request, len(snapshot.Jobs)+1)
	if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrRegistryFull) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE factory_thread_entries SET delivery='none',job_id=$1 WHERE id=$2`, id, first.ID)
	return err
}
