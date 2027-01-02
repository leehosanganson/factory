package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ThreadEntry describes a stored comment or a read-only projection of a Job.
type ThreadEntry struct {
	Key        string `json:"-"`
	ClientID   string `json:"client_id,omitempty"`
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	AuthorKind string `json:"author_kind"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	// Via names the connected agent that wrote the comment for its author. Empty when the person wrote it.
	Via  string `json:"via,omitempty"`
	Body string `json:"body"`
	// Report is what the agent of a result or question handed in. Factory is set on a question Factory asks itself.
	Report          *AgentReport     `json:"report,omitempty"`
	Factory         *FactoryQuestion `json:"factory,omitempty"`
	Mentions        []Mention        `json:"mentions"`
	ReplyState      string           `json:"reply_state,omitempty"`
	ReplyTo         string           `json:"reply_to,omitempty"`
	RequestedBy     string           `json:"requested_by,omitempty"`
	RequestedByName string           `json:"requested_by_name,omitempty"`
	SkippedReplies  []SkippedReply   `json:"skipped_replies,omitempty"`
	JobID           string           `json:"job_id,omitempty"`
	Stop            bool             `json:"stop,omitempty"`
	AlreadyFinished bool             `json:"-"`
	SteerJobID      string           `json:"steer_job_id,omitempty"`
	DeliveredJobID  string           `json:"delivered_job_id,omitempty"`
	Delivery        string           `json:"delivery"`
	// LiveState says whether a steer note is waiting for, or has reached, the running agent.
	LiveState string    `json:"live_state,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	stopAgent string
	// Stored live state of a steer note. The public LiveState is derived from it.
	liveState      string
	liveGeneration int64
	liveBatch      int64
}

type Comment struct {
	ThreadID, Author, Key, Body string
	// Via names the connected agent writing for Author; see ThreadEntry.Via.
	Via        string
	SteerJobID string
	Stop       bool
	// The controller supplies a validated inherited agent and checks project access.
	Agent        string
	CanStart     bool
	IssueVersion string
	// liveAnnounced is set by the store when the running attempt can take live notes.
	liveAnnounced bool
	RecordOnly    bool // Approval receipts never instruct the agent.
	NoStart       bool // Never start a follow-up. A separate mention reply still needs Reply.
	RequireRun    bool // Send back must start a run, not just save a comment.
	RequireHolder bool // No independent project or operator access.
	Directory     MentionDirectory
	Reply         *ReplyPolicy
}

type EntryStore interface {
	ThreadReplies(context.Context, string) ([]ThreadReply, error)
	ThreadComments(context.Context, string) ([]ThreadEntry, error)
	AddComment(context.Context, Comment) (ThreadEntry, error)
	LiveSteerReady(context.Context, string) (bool, error)
}

func (c *Comment) normalize() error {
	c.Key = strings.TrimSpace(c.Key)
	c.Body = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, c.Body))
	if c.Stop && c.SteerJobID == "" || !validText(c.Key, 1, maxKeyBytes, false) || validatePublicAdmissionKey(c.Key) != nil || !utf8.ValidString(c.Body) || c.Body == "" || utf8.RuneCountInString(c.Body) > 4000 || !ValidAgentName(c.Agent) || c.Via != "" && !ValidAgentKeyName(c.Via) {
		return ErrInvalidInput
	}
	var err error
	c.Author, err = normalizePrincipalID(c.Author)
	return err
}

func (c Comment) replay(entry ThreadEntry) (ThreadEntry, error) {
	if c.RequireRun && entry.JobID == "" || entry.Stop != c.Stop || entry.Body != c.Body || entry.Via != c.Via || entry.SteerJobID != c.SteerJobID {
		return ThreadEntry{}, ErrIdempotencyConflict
	}
	return entry, nil
}

// Decide whether to admit while holding the same lock as membership changes.
// ErrCannotStart refuses a comment that would start a run while none may start.
// Nothing is saved, so the person can send it again.
var ErrCannotStart = fmt.Errorf("no run may start now: %w", ErrInvalidInput)

// ReachesAgent is shared by the provider check and the locked review write.
// A reply-only mention can reach an agent even before the first assignment.
func (c Comment) ReachesAgent(s ThreadSnapshot) bool {
	if c.Via != "" || !HoldsThread(c.Author, s.Thread.Submitter, s.Thread.Owner) {
		return false
	}
	if c.Reply != nil {
		for _, mention := range resolveMentions(c.Body, c.Directory.Visible(s.Thread)) {
			if mention.Kind == "agent" && slices.Contains(c.Reply.ReadyAgents, mention.ID) {
				return true
			}
		}
	}
	if c.RecordOnly || c.NoStart || s.Thread.CompletedAt != nil {
		return false
	}
	if c.SteerJobID != "" {
		return slices.ContainsFunc(s.Jobs, func(job Snapshot) bool {
			return job.ID == c.SteerJobID && (job.Status == StatusRunning || c.Stop && c.CanStart)
		})
	}
	return c.CanStart && (len(s.Jobs) != 0 || s.Thread.Agent != "") && !s.commentStaysWithPeople()
}

// commentStaysWithPeople says that a plain comment starts no work, because a
// person has the turn or nobody does. A comment that sends a result back does.
func (s ThreadSnapshot) commentStaysWithPeople() bool {
	s = s.Current()
	turn := s.turn()
	return !s.ReviewDecision().CommentBack &&
		(turn.who == NobodyTurn || turn.who == PersonTurn || turn.personal && s.Thread.Agent == "")
}

func (c Comment) review(s ThreadSnapshot) []string {
	if c.IssueVersion != "" && c.ReachesAgent(s) {
		return []string{c.IssueVersion}
	}
	return nil
}

func (c Comment) prepare(s ThreadSnapshot, maxBytes int) (ThreadEntry, *Request, error) {
	id, err := newJobID()
	if err != nil {
		return ThreadEntry{}, nil, err
	}
	entry := ThreadEntry{Key: c.Key, ID: id, Kind: "comment", AuthorKind: "person", Author: c.Author, Via: c.Via, Body: c.Body, Mentions: resolveMentions(c.Body, c.Directory.Visible(s.Thread)), Delivery: "none", CreatedAt: time.Now().UTC()}
	if c.SteerJobID != "" {
		if !HoldsThread(c.Author, s.Thread.Submitter, s.Thread.Owner) || len(c.Body) > maxPromptCommentBytes {
			return ThreadEntry{}, nil, ErrInvalidInput
		}
		for _, job := range s.Jobs {
			if job.ID != c.SteerJobID {
				continue
			}
			// An assignee steers only a run they started; the submitter steers any.
			if c.Author != s.Thread.Submitter && c.Author != job.Submitter {
				return ThreadEntry{}, nil, ErrInvalidInput
			}
			if c.Stop {
				if !c.CanStart || s.Thread.CompletedAt != nil {
					return ThreadEntry{}, nil, ErrCannotStart
				}
				entry.Kind, entry.SteerJobID, entry.Stop, entry.stopAgent = "steer_note", job.ID, true, c.Agent
				if job.Status.Terminal() {
					entry.AlreadyFinished = true
					break
				}
				if _, _, err := normalizeAdmission(c.Key, Request{Repository: ThreadRepository(s), Task: c.Body, Agent: c.Agent}, maxBytes); err != nil {
					return ThreadEntry{}, nil, err
				}
				entry.Delivery = "pending"
				return entry, nil, nil
			}
			if job.Status == StatusRunning && s.Thread.CompletedAt == nil {
				entry.Kind, entry.SteerJobID, entry.Delivery = "steer_note", job.ID, "next_run"
				if c.liveAnnounced {
					entry.liveState = liveWaiting
				}
				entry.LiveState = publicLiveState(entry.liveState, true)
				return entry, nil, nil
			}
		}
		if !entry.AlreadyFinished {
			return ThreadEntry{}, nil, ErrInvalidTransition
		}
	}
	request, delivery, err := c.followupRequest(s, maxBytes)
	if c.RequireRun && request == nil && err == nil {
		return ThreadEntry{}, nil, ErrInvalidTransition
	}
	entry.Delivery = delivery
	return entry, request, err
}

func (c Comment) followupRequest(s ThreadSnapshot, maxBytes int) (*Request, string, error) {
	if c.RecordOnly || !HoldsThread(c.Author, s.Thread.Submitter, s.Thread.Owner) || s.Thread.CompletedAt != nil {
		return nil, "none", nil
	}
	project := ThreadRepository(s)
	// An answer goes to the line of work that asked, and an instruction to the one of the run it stopped.
	if c.SteerJobID != "" {
		s = s.LineOf(c.SteerJobID)
	} else {
		s = s.Current()
	}
	turn := s.turn()
	back := s.ReviewDecision().CommentBack
	if s.commentStaysWithPeople() {
		return nil, "none", nil
	}
	for _, job := range s.stepHistory() {
		if !job.Status.Terminal() {
			return nil, "next_run", nil
		}
	}
	if c.NoStart {
		return nil, "none", nil
	}
	if !back && turn.who == AgentTurn && s.threadStatus(nil) != ThreadStatusNeedsAnswer {
		step := s.Steps[len(s.Steps)-1]
		if !c.Stop || c.SteerJobID != step.JobID {
			return nil, "none", nil
		}
		c.Agent = step.Agent
	}
	if !c.CanStart {
		return nil, "", ErrCannotStart
	}
	if back {
		step := s.Steps[len(s.Steps)-1]
		c.Agent = step.Builder
		if c.Agent == SkipStep {
			c.Agent = step.Checker
		}
	}
	_, req, err := normalizeAdmission(c.Key, Request{Repository: project, Task: c.Body, Agent: c.Agent}, maxBytes)
	if len(s.Jobs) > 0 {
		req.line = s.Jobs[len(s.Jobs)-1].Line
		req.NoPublish = s.Jobs[len(s.Jobs)-1].Request.NoPublish
	}
	return &req, "none", err
}

func (entry ThreadEntry) clone() ThreadEntry {
	entry.Mentions = slices.Clone(entry.Mentions)
	entry.SkippedReplies = slices.Clone(entry.SkippedReplies)
	return entry
}

type memoryComment struct {
	threadID, key string
	entry         ThreadEntry
}

func (m *LocalManager) ThreadComments(ctx context.Context, id string) ([]ThreadEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ThreadEntry
	for _, record := range m.comments {
		if record.threadID == id {
			out = append(out, m.memoryPublic(record.entry.clone()))
		}
	}
	return out, ctx.Err()
}
func (m *LocalManager) AddComment(ctx context.Context, c Comment) (result ThreadEntry, err error) {
	if err := c.normalize(); err != nil {
		return ThreadEntry{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return ThreadEntry{}, err
	}
	if m.closed {
		return ThreadEntry{}, ErrManagerClosed
	}
	thread := m.threads[c.ThreadID]
	if thread == nil || c.RequireHolder && !HoldsThread(c.Author, thread.submitter, thread.owner) {
		return ThreadEntry{}, ErrNotFound
	}
	for _, record := range m.comments {
		if record.threadID == c.ThreadID && record.entry.Author == c.Author && record.key == c.Key {
			replayed, err := c.replay(record.entry.clone())
			return m.memoryPublic(replayed), err
		}
	}
	c.liveAnnounced = c.SteerJobID != "" && m.liveAnnouncedLocked(c.SteerJobID)
	snapshot := m.threadSnapshotLocked(thread)
	entry, request, err := c.prepare(snapshot, m.config.MaxTaskBytes)
	if err != nil {
		return ThreadEntry{}, err
	}
	index := -1
	if len(m.comments) >= m.config.MaxRecords {
		index = slices.IndexFunc(m.comments, func(r memoryComment) bool { return r.entry.Delivery != "pending" })
		if index < 0 {
			return ThreadEntry{}, ErrRegistryFull
		}
	}
	if version := c.review(snapshot); snapshot.Thread.GitHub != nil && len(version) > 0 {
		previous := thread.issueReviewed
		if err := thread.reviewIssue(version); err != nil {
			return ThreadEntry{}, err
		}
		defer func() {
			if err != nil {
				thread.issueReviewed, thread.ticket.GitHub = previous, snapshot.Thread.GitHub
			}
		}()
	}
	if request != nil {
		job, err := m.admitMemberLocked(thread, c.Author, *request)
		if err != nil {
			return ThreadEntry{}, err
		}
		entry.JobID = job.ID
	} else if entry.Kind == "comment" && c.Reply != nil && entry.mentionsAgent() {
		if err := m.admitRepliesLocked(thread, snapshot, &entry, c.Reply); err != nil {
			return ThreadEntry{}, err
		}
	}
	if index >= 0 {
		for id, ref := range m.replies {
			if ref.TriggerEntryID == m.comments[index].entry.ID && m.jobs[id].snapshot.Status.Terminal() {
				delete(m.replies, id)
			}
		}
		m.comments = slices.Delete(m.comments, index, index+1)
	}
	m.touchThreadLocked(c.ThreadID)
	m.comments = append(m.comments, memoryComment{c.ThreadID, c.Key, entry.clone()})
	if entry.Delivery == "pending" {
		thread.pendingStops++
		if _, err := m.cancelLocked(c.SteerJobID); err != nil {
			return ThreadEntry{}, err
		}
		entry = m.comments[len(m.comments)-1].entry.clone()
	}
	m.notifyCommentLocked(snapshot.Thread, entry)
	return m.memoryPublic(entry), nil
}

// commentSelectSQL reads a thread's entries. The live state is derived in the query, so a read
// writes nothing: see liveReadStateSQL.
func commentSelectSQL(postgres bool) string {
	return `SELECT id,author,body,COALESCE(job_id,''),COALESCE(delivered_job_id,''),CASE WHEN omitted_job_id IS NULL THEN delivery ELSE 'omitted' END,created_at,mentions,skipped_replies,COALESCE(steer_job_id,''),idempotency_key,stop_agent,via,` + liveReadStateSQL(postgres) + `,COALESCE((SELECT j.status FROM factory_jobs j WHERE j.id=factory_thread_entries.steer_job_id),'') FROM factory_thread_entries WHERE thread_id=$1`
}

func scanComment(row interface{ Scan(...any) error }) (ThreadEntry, error) {
	entry := ThreadEntry{Kind: "comment", AuthorKind: "person", Mentions: []Mention{}}
	var stamp, mentions, skipped, liveState, jobStatus string
	var agent sql.NullString
	if err := row.Scan(&entry.ID, &entry.Author, &entry.Body, &entry.JobID, &entry.DeliveredJobID, &entry.Delivery, &stamp, &mentions, &skipped, &entry.SteerJobID, &entry.Key, &agent, &entry.Via, &liveState, &jobStatus); err != nil {
		return ThreadEntry{}, err
	}
	entry.Stop, entry.stopAgent = agent.Valid, agent.String
	if entry.SteerJobID != "" {
		entry.Kind = "steer_note"
		entry.LiveState = publicLiveState(liveState, jobStatus == string(StatusRunning))
	}
	if skipped != "[]" {
		if err := json.Unmarshal([]byte(skipped), &entry.SkippedReplies); err != nil {
			return ThreadEntry{}, err
		}
	}
	if err := json.Unmarshal([]byte(mentions), &entry.Mentions); err != nil {
		return ThreadEntry{}, err
	}
	var err error
	entry.CreatedAt, err = time.Parse(time.RFC3339Nano, stamp)
	return entry, err
}
func readComments(ctx context.Context, db replyReader, id string, postgres bool) ([]ThreadEntry, error) {
	return queryComments(ctx, db, commentSelectSQL(postgres)+` ORDER BY seq`, id)
}
func queryComments(ctx context.Context, db replyReader, query string, args ...any) ([]ThreadEntry, error) {
	rows, err := db.QueryContext(ctx, query, args...)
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
func (s *SQLiteStore) ThreadComments(ctx context.Context, id string) ([]ThreadEntry, error) {
	return readComments(ctx, s.db, id, false)
}
func (s *PostgresStore) ThreadComments(ctx context.Context, id string) ([]ThreadEntry, error) {
	return readComments(ctx, s.db, id, true)
}

func (entry ThreadEntry) mentionsAgent() bool {
	return slices.ContainsFunc(entry.Mentions, func(m Mention) bool { return m.Kind == "agent" })
}

type commentStore interface {
	cancelTx(context.Context, *sql.Tx, string) error
	allowsStopRun(string) bool
	threadReader(context.Context, *sql.Tx, string, bool) (projectRule, func(string) bool, error)
	enqueueTicketJobTx(context.Context, *sql.Tx, string, string, Request) (string, error)
	checkAccepting() error
	notifyCommentTx(context.Context, *sql.Tx, Thread, ThreadEntry, bool) error
	threadMembersTx(context.Context, *sql.Tx, string, string) (ThreadSnapshot, error)
	threadSnapshotTx(context.Context, *sql.Tx, string, string) (ThreadSnapshot, error)
	admitMemberTx(context.Context, *sql.Tx, string, string, string, Request, int) (string, error)
}

func (s *SQLiteStore) AddComment(ctx context.Context, c Comment) (ThreadEntry, error) {
	return insertComment(ctx, s, s.db, s.config, c, false)
}
func (s *PostgresStore) AddComment(ctx context.Context, c Comment) (ThreadEntry, error) {
	return insertComment(ctx, s, s.db, s.config, c, true)
}
func insertComment(ctx context.Context, store commentStore, db *sql.DB, config Config, c Comment, postgres bool) (ThreadEntry, error) {
	if err := c.normalize(); err != nil {
		return ThreadEntry{}, err
	}
	if err := store.checkAccepting(); err != nil {
		return ThreadEntry{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadEntry{}, err
	}
	defer tx.Rollback()
	if postgres {
		// Finish locks the Job before its Thread. Take locks in the same order.
		// A steer note reads the announcement under the Job lock, which close and take also hold, so a
		// note cannot become waiting just after its attempt closed.
		if c.Stop || c.SteerJobID != "" {
			if _, err = lockTaskAdmission(ctx, tx, c.SteerJobID); err != nil {
				return ThreadEntry{}, err
			}
			if _, err = tx.ExecContext(ctx, `SELECT id FROM factory_jobs WHERE id=$1 FOR UPDATE`, c.SteerJobID); err != nil {
				return ThreadEntry{}, err
			}
		}
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
			return ThreadEntry{}, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_threads SET completed_at=completed_at WHERE id=$1`, c.ThreadID); err != nil {
		return ThreadEntry{}, err
	}
	// The comment goes to the line of work the Board shows, so read interrupted runs too.
	snapshot, err := store.threadSnapshotTx(ctx, tx, c.ThreadID, "")
	if err != nil {
		return ThreadEntry{}, err
	}
	if c.RequireHolder && !HoldsThread(c.Author, snapshot.Thread.Submitter, snapshot.Thread.Owner) {
		return ThreadEntry{}, ErrNotFound
	}
	prior, err := scanComment(tx.QueryRowContext(ctx, commentSelectSQL(postgres)+` AND author=$2 AND idempotency_key=$3`, c.ThreadID, c.Author, c.Key))
	if err == nil {
		return c.replay(prior)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ThreadEntry{}, err
	}
	review := c.review(snapshot)
	var planned bool
	if postgres && (c.Stop || !c.RecordOnly && !c.NoStart && c.SteerJobID == "") {
		// An ordinary comment must not bypass task order or restart stopped work.
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_ticket_tasks WHERE thread_id=$1 AND state='open' AND agent<>'')`, c.ThreadID).Scan(&planned); err != nil {
			return ThreadEntry{}, err
		}
		if planned {
			if c.Stop || c.RequireRun {
				return ThreadEntry{}, ErrCannotStart
			}
			c.NoStart = true
		}
	}
	if c.SteerJobID != "" {
		ownership := "factory_worker_ownership"
		if postgres {
			ownership = "factory_rest_worker_ownership"
		}
		if c.liveAnnounced, err = liveAnnouncedTx(ctx, tx, ownership, c.SteerJobID); err != nil {
			return ThreadEntry{}, err
		}
	}
	entry, request, err := c.prepare(snapshot, config.MaxTaskBytes)
	if err != nil {
		return ThreadEntry{}, err
	}
	var question string
	if planned && !entry.mentionsAgent() {
		jobs := snapshot.Current().Jobs
		if snapshot.Thread.Status == ThreadStatusNeedsAnswer && len(jobs) > 0 && jobs[len(jobs)-1].taskRun && jobs[len(jobs)-1].AwaitingAnswer() {
			question = jobs[len(jobs)-1].ID
		} else {
			review = nil
		}
	}
	if err := reviewIssueTx(ctx, tx, c.ThreadID, review); err != nil {
		return ThreadEntry{}, err
	}
	if request != nil {
		entry.JobID, err = store.admitMemberTx(ctx, tx, c.ThreadID, c.Author, c.Author, *request, len(snapshot.Jobs)+1)
		if err != nil {
			return ThreadEntry{}, err
		}
	}
	mentions, err := json.Marshal(entry.Mentions)
	if err != nil {
		return ThreadEntry{}, err
	}
	var agent *string
	if c.Stop {
		agent = &c.Agent
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_thread_entries(id,thread_id,kind,author_kind,author,body,job_id,delivery,created_at,idempotency_key,mentions,steer_job_id,stop_agent,live_state,via) VALUES($1,$2,'comment','person',$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, entry.ID, c.ThreadID, c.Author, c.Body, nullableText(entry.JobID), entry.Delivery, entry.CreatedAt.Format(time.RFC3339Nano), c.Key, string(mentions), nullableText(entry.SteerJobID), agent, nullableText(entry.liveState), c.Via)
	if err != nil {
		return ThreadEntry{}, err
	}
	if question != "" {
		entry.JobID, err = store.(*PostgresStore).answerTask(ctx, tx, c, question, entry.ID)
		if err != nil {
			return ThreadEntry{}, err
		}
	}
	if question == "" && request == nil && entry.Kind == "comment" && c.Reply != nil && entry.mentionsAgent() {
		if err := admitReplyTx(ctx, store, tx, config, snapshot, &entry, c.Reply, postgres); err != nil {
			return ThreadEntry{}, err
		}
		if len(entry.SkippedReplies) > 0 {
			skipped, err := json.Marshal(entry.SkippedReplies)
			if err != nil {
				return ThreadEntry{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET skipped_replies=$1 WHERE id=$2`, string(skipped), entry.ID); err != nil {
				return ThreadEntry{}, err
			}
		}
	}
	if entry.Delivery == "pending" {
		if err := store.cancelTx(ctx, tx, c.SteerJobID); err != nil {
			return ThreadEntry{}, err
		}
		entry, err = scanComment(tx.QueryRowContext(ctx, commentSelectSQL(postgres)+` AND id=$2`, c.ThreadID, entry.ID))
		if err != nil {
			return ThreadEntry{}, err
		}
	}
	if err := store.notifyCommentTx(ctx, tx, snapshot.Thread, entry, postgres); err != nil {
		return ThreadEntry{}, err
	}
	return entry, tx.Commit()
}
