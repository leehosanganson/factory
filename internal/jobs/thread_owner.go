package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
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

// ErrOwnerConflict means the owner changed, or work started, after the change to take back.
var ErrOwnerConflict = errors.New("ticket owner changed or work started since")

// OwnerChoice is who owns a Thread and whether a person has decided that. Nobody may be a choice too: a cleared owner
// stays cleared when a run starts, while a Thread without any choice takes the person who starts it.
type OwnerChoice struct {
	Owner  string `json:"owner"`
	Chosen bool   `json:"chosen"`
}

func (t Thread) ownerChoice() OwnerChoice {
	return OwnerChoice{Owner: t.Owner, Chosen: t.Owner != "" || t.OwnerChangedAt != nil}
}

// OwnerRevision names the last owner change; zero when there is none. Microseconds are what every store keeps.
func (t Thread) OwnerRevision() int64 {
	if t.OwnerChangedAt == nil {
		return 0
	}
	return t.OwnerChangedAt.UnixMicro()
}

// nextOwnerChange is the time of a change after the previous one, always with a newer OwnerRevision. In memory two
// changes can fall in one microsecond; a database takes longer than that for each.
func nextOwnerChange(previous *time.Time) time.Time {
	now := time.Now().UTC()
	if previous != nil && now.UnixMicro() <= previous.UnixMicro() {
		return previous.Add(time.Microsecond)
	}
	return now
}

// ownerChange is a new owner, or the way back to an earlier choice while revision is still the last change.
type ownerChange struct {
	OwnerChoice
	backlog  *bool
	revision int64
	shown    *ShownAssignment
}

func newOwnerChange(owner string, shown []*ShownAssignment) (ownerChange, error) {
	change := ownerChange{shown: expectedAssignment(shown), OwnerChoice: OwnerChoice{Owner: owner, Chosen: true}}
	if owner == "" {
		return change, nil
	}
	var err error
	change.Owner, err = normalizePrincipalID(owner)
	return change, err
}

func ownerRestore(earlier OwnerChoice, revision int64, shown []*ShownAssignment) (ownerChange, error) {
	if revision < 1 || !earlier.Chosen && earlier.Owner != "" {
		return ownerChange{}, ErrInvalidInput
	}
	change, err := newOwnerChange(earlier.Owner, shown)
	change.Chosen, change.revision = earlier.Chosen, revision
	return change, err
}

// check refuses to take back a change that something else was built on. A person's start renews the
// revision, so it counts even after they stopped again.
func (c ownerChange) check(current ThreadSnapshot, actor string) error {
	if !c.shown.matchesOwnerChange(current) {
		return ErrOwnerConflict
	}
	if c.backlog != nil {
		t := current.Thread
		return checkWorking(t.Owner, actor, t.CompletedAt == nil && len(current.Jobs) == 0 && t.StartedAt == nil, true)
	}
	if c.revision == 0 {
		return nil
	}
	if current.Thread.OwnerRevision() != c.revision {
		return ErrOwnerConflict
	}
	for _, job := range current.Jobs {
		if job.CreatedAt.After(*current.Thread.OwnerChangedAt) {
			return ErrOwnerConflict
		}
	}
	return nil
}

// changes reports whether the write is needed. Clearing an owner nobody has chosen records nothing.
func (c ownerChange) changes(current Thread) bool {
	return c.Owner != current.Owner || !c.Chosen && current.OwnerChangedAt != nil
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
