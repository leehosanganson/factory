package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	ReplyQueueLimit           = 10 * time.Minute
	MaxPendingRepliesPerAgent = 1
	MaxRepliesPerTicketHour   = 5
	MaxRepliesPerPersonHour   = 20
	MaxReplyAgentsPerComment  = 2

	ReplyPending = "pending"
	ReplyDone    = "done"
	ReplyFailed  = "failed"
)

type ReplyRef struct {
	ThreadID       string `json:"thread_id"`
	TriggerEntryID string `json:"trigger_entry_id"`
	Agent          string `json:"agent"`
	AgentName      string `json:"agent_name"`
	RequestedBy    string `json:"requested_by"`
}

func sameReply(a, b *ReplyRef) bool { return a == b || a != nil && b != nil && *a == *b }

// ReplyPolicy is a Controller snapshot of the ready agents for one repository.
type ReplyPolicy struct {
	Repository  string
	ReadyAgents []string
	// Names maps person IDs to display names. Names are untrusted text.
	Names map[string]string
}

type SkippedReply struct {
	Agent  string `json:"agent"`
	Reason string `json:"reason"`
}

type ThreadReply struct {
	ReplyRef
	JobID  string
	Status Status
	// CreatedAt is when the reply was requested; limits and staleness count from it.
	CreatedAt time.Time
	// At places the reply in the timeline: when it finished, or CreatedAt while pending.
	At    time.Time
	State string
	Text  string
}

// Staleness never requeues an interrupted Job, but a stale reply no longer
// blocks a new one for the same agent. A stale running reply is past its Job
// timeout, and Workers refuse queued replies older than the queue limit, so a
// stale reply cannot post late. finished is the Job's last update; a stale
// reply is placed where it went stale.
func (r *ThreadReply) project(now time.Time, timeout time.Duration, finished time.Time, text string) {
	r.State = ReplyFailed
	r.At = finished
	age := now.Sub(r.CreatedAt)
	switch r.Status {
	case StatusQueued:
		r.At = r.CreatedAt.Add(ReplyQueueLimit)
		if age <= ReplyQueueLimit {
			r.State, r.At = ReplyPending, r.CreatedAt
		}
	case StatusRunning:
		r.At = r.CreatedAt.Add(timeout + 2*time.Minute)
		if age <= timeout+2*time.Minute {
			r.State, r.At = ReplyPending, r.CreatedAt
		}
	case StatusSucceeded:
		if strings.TrimSpace(text) != "" {
			r.State = ReplyDone
			r.Text = text
		}
	}
}

func invalidReplyEvidence(e VerificationEvidence) bool {
	return len(e.Changes) > 0 || e.ChangesTruncated || e.AwaitingAnswer != nil
}

func rejectReplyWrite(ctx context.Context, tx *sql.Tx, id string) error {
	// The marker survives even if deleting a thread has cascaded to its links.
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT request_json FROM factory_jobs WHERE id=$1`, id).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	var req Request
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return err
	}
	if req.Reply != nil {
		return ErrInvalidInput
	}
	return nil
}

func (m *LocalManager) ThreadReplies(ctx context.Context, id string) ([]ThreadReply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.threadRepliesLocked(id), ctx.Err()
}

func (m *LocalManager) threadRepliesLocked(id string) []ThreadReply {
	var out []ThreadReply
	now := time.Now()
	for jobID, ref := range m.replies {
		if ref.ThreadID != id {
			continue
		}
		j := m.jobs[jobID].snapshot
		r := ThreadReply{ReplyRef: ref, JobID: jobID, CreatedAt: j.CreatedAt, Status: j.Status}
		var body string
		if j.Verification != nil {
			body = j.Verification.Reply
		}
		r.project(now, m.config.JobTimeout, j.UpdatedAt, body)
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ThreadReply) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

func (s *SQLiteStore) ThreadReplies(ctx context.Context, id string) ([]ThreadReply, error) {
	return readReplies(ctx, s.db, id, s.config.JobTimeout, false)
}
func (s *PostgresStore) ThreadReplies(ctx context.Context, id string) ([]ThreadReply, error) {
	return readReplies(ctx, s.db, id, s.config.JobTimeout, true)
}

type replyReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readReplies(ctx context.Context, db replyReader, id string, timeout time.Duration, postgres bool) ([]ThreadReply, error) {
	fields := `j.request_json->'reply'->>'agent_name',COALESCE(v.evidence_json->>'reply','')`
	if postgres {
		fields = `j.request_json::jsonb->'reply'->>'agent_name',COALESCE(v.evidence_json::jsonb->>'reply','')`
	}
	rows, err := db.QueryContext(ctx, `SELECT r.job_id,r.trigger_entry_id,r.agent,r.requested_by,r.created_at,j.status,j.updated_at,`+fields+`
 FROM factory_agent_replies r JOIN factory_jobs j ON j.id=r.job_id
 LEFT JOIN factory_job_verification_evidence v ON v.job_id=j.id
 WHERE r.thread_id=$1 ORDER BY j.queue_sequence`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	var out []ThreadReply
	for rows.Next() {
		var r ThreadReply
		var stamp, updated, body string
		if err := rows.Scan(&r.JobID, &r.TriggerEntryID, &r.Agent, &r.RequestedBy, &stamp, &r.Status, &updated, &r.AgentName, &body); err != nil {
			return nil, err
		}
		r.ThreadID = id
		r.CreatedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return nil, err
		}
		finished, err := time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return nil, err
		}
		r.project(now, timeout, finished, body)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (entry *ThreadEntry) skipReply(agent, reason string) {
	entry.SkippedReplies = append(entry.SkippedReplies, SkippedReply{agent, reason})
}

// Each admission runs under the same lock as the comment. Capacity errors
// skip just that reply; a storage error aborts the transaction.
func (entry *ThreadEntry) admitReplies(policy *ReplyPolicy, s ThreadSnapshot, history []ThreadEntry, replies []ThreadReply, personCount, limit int, enqueue func(Request) error) error {
	pending := make(map[string]int)
	ticketCount := 0
	for _, r := range replies {
		if r.CreatedAt.After(entry.CreatedAt.Add(-time.Hour)) {
			ticketCount++
		}
		if r.State == ReplyPending {
			pending[r.Agent]++
		}
	}
	seen := make(map[string]bool)
	for _, a := range entry.Mentions {
		if a.Kind != "agent" || seen[a.ID] {
			continue
		}
		seen[a.ID] = true
		switch {
		case len(seen) > MaxReplyAgentsPerComment:
			entry.skipReply(a.ID, "comment_limit")
		case policy.Repository != ThreadRepository(s) || !slices.Contains(policy.ReadyAgents, a.ID) || !ValidAgentName(a.ID):
			entry.skipReply(a.ID, "not_ready")
		case pending[a.ID] >= MaxPendingRepliesPerAgent:
			entry.skipReply(a.ID, "pending")
		case ticketCount >= MaxRepliesPerTicketHour:
			entry.skipReply(a.ID, "ticket_limit")
		case personCount >= MaxRepliesPerPersonHour:
			entry.skipReply(a.ID, "person_limit")
		default:
			name := a.Name
			if name == "" {
				name = a.ID
			}
			task := replyPrompt(name, SnapshotPublicTitle(s), history, replies, *entry, limit, policy.Names)
			if task == "" {
				entry.skipReply(a.ID, "task_limit")
				continue
			}
			ref := &ReplyRef{ThreadID: s.Thread.ID, TriggerEntryID: entry.ID, Agent: a.ID, AgentName: name, RequestedBy: entry.Author}
			err := enqueue(Request{Repository: policy.Repository, Agent: a.ID, Task: task, Reply: ref})
			switch {
			case errors.Is(err, ErrQueueFull):
				entry.skipReply(a.ID, "queue_full")
			case errors.Is(err, ErrRegistryFull):
				entry.skipReply(a.ID, "registry_full")
			case err != nil:
				return err
			default:
				ticketCount++
				personCount++
			}
		}
	}
	return nil
}

func (m *LocalManager) admitRepliesLocked(thread *threadRecord, s ThreadSnapshot, entry *ThreadEntry, policy *ReplyPolicy) error {
	var history []ThreadEntry
	for _, c := range m.comments {
		if c.threadID == thread.id {
			history = append(history, c.entry)
		}
	}
	personCount := 0
	for id, r := range m.replies {
		if r.RequestedBy == entry.Author && m.jobs[id].snapshot.CreatedAt.After(entry.CreatedAt.Add(-time.Hour)) {
			personCount++
		}
	}
	// Allocate IDs before changing the queue: unlike SQL, memory has no rollback.
	var ids [MaxReplyAgentsPerComment]string
	for i := range ids {
		id, err := newJobID()
		if err != nil {
			return err
		}
		ids[i] = id
	}
	next := 0
	return entry.admitReplies(policy, s, history, m.threadRepliesLocked(thread.id), personCount, m.config.MaxTaskBytes, func(req Request) error {
		// A reply cannot replace a ticket's record or evict its member Jobs.
		if m.retainedRecordsLocked() >= m.config.MaxRecords {
			return ErrRegistryFull
		}
		id := ids[next]
		next++
		if _, err := m.enqueueTicketJobLocked(thread, id, entry.Author, req); err != nil {
			return err
		}
		m.replies[id] = *req.Reply
		return nil
	})
}

// Fixed-width UTC timestamps compare in chronological order in both stores.
const replyStamp = "2006-01-02T15:04:05.000000000Z"

func admitReplyTx(ctx context.Context, store commentStore, tx *sql.Tx, config Config, s ThreadSnapshot, entry *ThreadEntry, policy *ReplyPolicy, postgres bool) error {
	var personCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_agent_replies WHERE requested_by=$1 AND created_at>$2`, entry.Author, entry.CreatedAt.Add(-time.Hour).Format(replyStamp)).Scan(&personCount); err != nil {
		return err
	}
	replies, err := readReplies(ctx, tx, s.Thread.ID, config.JobTimeout, postgres)
	if err != nil {
		return err
	}
	history, err := queryComments(ctx, tx, commentSelect+` AND id<>$2 ORDER BY seq DESC LIMIT $3`, s.Thread.ID, entry.ID, maxPromptComments)
	if err != nil {
		return err
	}
	slices.Reverse(history)
	return entry.admitReplies(policy, s, history, replies, personCount, config.MaxTaskBytes, func(req Request) error {
		// Unlike the first member Job, a reply leaves an unassigned ticket in the registry.
		var retained int
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM factory_jobs)+(SELECT COUNT(*) FROM factory_threads WHERE initial_job_id IS NULL)`).Scan(&retained); err != nil {
			return err
		}
		if retained >= config.MaxRecords {
			return ErrRegistryFull
		}
		id, err := store.enqueueTicketJobTx(ctx, tx, entry.Author, req)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO factory_agent_replies(job_id,thread_id,trigger_entry_id,agent,requested_by,created_at) VALUES ($1,$2,$3,$4,$5,$6)`, id, s.Thread.ID, entry.ID, req.Agent, entry.Author, entry.CreatedAt.Format(replyStamp))
		return err
	})
}
