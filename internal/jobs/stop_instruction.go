package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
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
	c := Comment{Author: entry.Author, Key: entry.Key, Body: entry.Body, Agent: entry.stopAgent, Stop: true, SteerJobID: entry.SteerJobID, CanStart: allowed(ThreadRepository(snapshot))}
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

func pendingInstructions(ctx context.Context, tx *sql.Tx, threadID, jobID string, postgres bool) ([]ThreadEntry, error) {
	rows, err := tx.QueryContext(ctx, commentSelectSQL(postgres)+` AND steer_job_id=$2 AND delivery='pending' ORDER BY seq`, threadID, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []ThreadEntry
	for rows.Next() {
		entry, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func startStoppedTx(ctx context.Context, tx *sql.Tx, store commentStore, config Config, threadID, jobID string) error {
	const pending = ` WHERE thread_id=$1 AND steer_job_id=$2 AND delivery='pending'`
	_, postgres := store.(*PostgresStore)
	entries, err := pendingInstructions(ctx, tx, threadID, jobID, postgres)
	if err != nil || len(entries) == 0 {
		return err
	}
	rule, mayOpen, err := store.threadReader(ctx, tx, threadID, postgres)
	if err != nil {
		return err
	}
	// A Worker process with its own store does not know the admin, so it starts the run of anyone. A run is checked again
	// when it is handed out.
	next := slices.IndexFunc(entries, func(entry ThreadEntry) bool { return rule.people == nil || mayOpen(entry.Author) })
	// Only the first instruction of someone who may still open the ticket becomes the task. All others go through normal
	// note delivery, which leaves out the notes of people who may not.
	if _, err = tx.ExecContext(ctx, `UPDATE factory_thread_entries SET delivery='next_run'`+pending, threadID, jobID); err != nil {
		return err
	}
	if next < 0 {
		return nil
	}
	first := entries[next]
	// Disposition holds the recovery lock. Read members without deriving recovery status.
	snapshot, err := store.threadMembersTx(ctx, tx, threadID, "")
	if err != nil {
		return err
	}
	request := first.followup(snapshot, config, store.allowsStopRun)
	if request == nil {
		return nil
	}
	id, err := store.admitMemberTx(ctx, tx, threadID, first.Author, first.Author, *request, len(snapshot.Jobs)+1)
	if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrRegistryFull) || errors.Is(err, ErrIssueChanged) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE factory_thread_entries SET delivery='none',job_id=$1 WHERE id=$2`, id, first.ID)
	return err
}
