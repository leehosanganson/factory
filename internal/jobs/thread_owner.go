package restjobs

import (
	"context"
	"database/sql"
	"errors"
)

// HoldsThread reports whether a Thread is principalID's: they created it, or it is assigned to them now.
// It decides who may list, read and run it. Being assigned gives that Thread only, and ends with the
// assignment. holdsThreadSQL is the same rule for the stores.
func HoldsThread(principalID, submitter, owner string) bool {
	return principalID != "" && (principalID == submitter || principalID == owner)
}

// holdsThreadSQL is HoldsThread for one factory_threads row. table names the row and placeholder the principal.
func holdsThreadSQL(table, placeholder string) string {
	return placeholder + ` IN (` + table + `.submitter,` + table + `.owner)`
}

// threadOwnerMayChange reports whether actorID may change or complete a Thread:
// whoever holds it, or an operator.
func threadOwnerMayChange(actorID string, operator bool, submitter, owner string) bool {
	return operator || HoldsThread(actorID, submitter, owner)
}

// ReadsThreadJob grants the creator every run and the current owner only their own.
func ReadsThreadJob(principal, creator, owner, startedBy string) bool {
	return HoldsThread(principal, creator, owner) && (principal == creator || principal == startedBy)
}

func (m *LocalManager) IsInitialThreadJob(jobID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[jobID]
	if entry == nil {
		return false
	}
	thread := m.threads[entry.threadID]
	return thread != nil && thread.initialJobID == jobID
}

const initialThreadJobSQL = `SELECT EXISTS(SELECT 1 FROM factory_threads WHERE initial_job_id=$1)`

func (s *SQLiteStore) IsInitialThreadJob(jobID string) bool {
	var first bool
	return s.db.QueryRow(initialThreadJobSQL, jobID).Scan(&first) == nil && first
}

func (s *PostgresStore) IsInitialThreadJob(jobID string) bool {
	var first bool
	return s.db.QueryRow(initialThreadJobSQL, jobID).Scan(&first) == nil && first
}

func (m *LocalManager) JobThreadID(_ context.Context, jobID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry := m.jobs[jobID]; entry != nil && entry.threadID != "" {
		return entry.threadID, nil
	}
	return m.replies[jobID].ThreadID, nil
}

func (s *SQLiteStore) JobThreadID(ctx context.Context, jobID string) (string, error) {
	return jobThreadID(ctx, s.db, jobID)
}

func (s *PostgresStore) JobThreadID(ctx context.Context, jobID string) (string, error) {
	return jobThreadID(ctx, s.db, jobID)
}

func jobThreadID(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, jobID string) (string, error) {
	var threadID string
	err := db.QueryRowContext(ctx, `SELECT thread_id FROM factory_thread_jobs WHERE job_id=$1 UNION SELECT thread_id FROM factory_agent_replies WHERE job_id=$1`, jobID).Scan(&threadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("read the Thread of a job")
	}
	return threadID, nil
}

// A reply belongs to its requester only while they hold the ticket. The API checks
// independent project access. The request marker survives deletion of the ticket.
func readsJobByIDSQL(p, request string) string {
	return `CASE WHEN ` + request + `->>'reply' IS NOT NULL THEN j.submitter=` + p + ` AND EXISTS (
 SELECT 1 FROM factory_agent_replies r JOIN factory_threads t ON t.id=r.thread_id
 WHERE r.job_id=j.id AND ` + holdsThreadSQL("t", p) + `) ELSE ` + readsJobSQL(p) + ` END`
}

// readsJobSQL is for non-reply Jobs; listings exclude replies entirely.
func readsJobSQL(p string) string {
	return `COALESCE((SELECT t.submitter=` + p + ` OR (COALESCE(t.owner,'')=` + p + ` AND j.submitter=` + p + `)
 FROM factory_thread_jobs m JOIN factory_threads t ON t.id=m.thread_id WHERE m.job_id=j.id), j.submitter=` + p + `)`
}
