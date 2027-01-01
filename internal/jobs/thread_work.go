package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ThreadWorkQuery asks for the Threads of one user: a person or an agent.
type ThreadWorkQuery struct {
	Person, Agent string
	// Reader is the person who may read the Threads they hold and those of Projects. Without one the reader is an
	// operator, who reads every Thread. Open is as in the listings.
	Reader   string
	Projects []string
	Open     OpenProjects
	// Limit is the most Threads of a group, and FinishedLimit that of the finished ones.
	Limit, FinishedLimit int
}

// ThreadWorkGroup are the first Threads of a group. More says that the reader may open others.
type ThreadWorkGroup struct {
	Threads []ThreadSummary
	More    bool
}

// ThreadWork is what one user works on, has next, waits with and finished. A Thread is in one group at most. One whose
// latest run failed or was stopped waits too: a person decides what happens to it.
type ThreadWork struct{ Working, Next, Waiting, Finished ThreadWorkGroup }

// workGroup is one group: the display states it holds, and how the stores find and order its Threads.
type workGroup struct {
	states []ThreadState
	// where is true for every Thread of the group, and for few others. The states decide.
	where string
	order string
	first func(a, b *threadRecord) int
}

// threadLatestSQL is true when the latest run of a line of work meets the condition. The run is latest with its
// verification evidence. Any line can speak for the ticket, so this finds more Threads than the group has.
func threadLatestSQL(condition string) string {
	return `EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs latest ON latest.id=m.job_id
		LEFT JOIN factory_job_verification_evidence evidence ON evidence.job_id=latest.id WHERE m.thread_id=t.id AND ` + newestInLineSQL + ` AND ` + condition + `)`
}

var (
	higherFirst = func(a, b *threadRecord) int {
		return cmp.Or(cmp.Compare(b.position, a.position), cmp.Compare(a.id, b.id))
	}
	workingThreads = workGroup{
		states: []ThreadState{ThreadStateQueued, ThreadStateWorking},
		// The second part is a question, which a teammate reads as work; see TeammateThreadStatus.
		where: `t.completed_at IS NULL AND (t.started_at IS NOT NULL OR EXISTS (SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs run ON run.id=m.job_id WHERE m.thread_id=t.id AND run.status IN ('queued','running'))
			OR ` + threadLatestSQL(`latest.status='succeeded' AND evidence.evidence_json LIKE '%"awaiting_answer"%'`) + `)`,
		order: `t.position DESC,t.id`, first: higherFirst,
	}
	nextThreads = workGroup{
		states: []ThreadState{ThreadStateTodo},
		where:  `t.completed_at IS NULL AND NOT t.backlog AND t.started_at IS NULL`,
		order:  `COALESCE(t.due_date,'')='',t.due_date,t.position DESC,t.id`,
		first: func(a, b *threadRecord) int {
			return cmp.Or(cmp.Compare(cmp.Or(a.dueDate, "~"), cmp.Or(b.dueDate, "~")), higherFirst(a, b))
		},
	}
	waitingThreads = workGroup{
		states: []ThreadState{ThreadStateNeedsYou, ThreadStateReview, ThreadStateFailed, ThreadStateStopped},
		where:  `t.completed_at IS NULL AND ` + threadLatestSQL(`latest.status IN ('succeeded','failed','canceled','running')`),
		order:  `t.position DESC,t.id`, first: higherFirst,
	}
	finishedThreads = workGroup{
		states: []ThreadState{ThreadStateDone},
		where:  `t.completed_at IS NOT NULL`,
		order:  `t.completed_at DESC,t.position DESC,t.id`,
		first: func(a, b *threadRecord) int {
			return cmp.Or(b.completedAt.Compare(*a.completedAt), higherFirst(a, b))
		},
	}
)

// TeammateThreadStatus is the Thread status a teammate sees who does not hold it. needs_answer means the owner's
// agent is waiting on the owner, so a teammate sees the request as still in progress.
// need_attention and the terminal statuses pass through unchanged.
func TeammateThreadStatus(status ThreadStatus) ThreadStatus {
	if status == ThreadStatusNeedsAnswer {
		return ThreadStatusInProgress
	}
	return status
}

func (q ThreadWorkQuery) check(ctx context.Context) error {
	if ctx == nil || (q.Person == "") == (q.Agent == "") || q.Limit < 1 || q.Limit > MaxThreadListLimit || q.FinishedLimit < 1 || q.FinishedLimit > MaxThreadListLimit {
		return ErrInvalidInput
	}
	return ctx.Err()
}

// showsMaker reports whether the reader may know which Threads the person made. Teammates are never told.
func (q ThreadWorkQuery) showsMaker() bool { return q.Reader == "" || q.Reader == q.Person }

// has reports whether a Thread the reader may open is the user's and in the group.
func (q ThreadWorkQuery) has(group workGroup, thread ThreadSummary) bool {
	if q.Reader != "" && !HoldsThread(q.Reader, thread.Submitter, thread.Owner) {
		thread.Status = TeammateThreadStatus(thread.Status)
	}
	state := DeriveThreadState(thread)
	if thread.Backlog || !slices.Contains(group.states, state) {
		return false
	}
	if q.Agent != "" {
		// A person works on a started ticket, also when it names an agent for later.
		return thread.StartedAt == nil && (q.Agent == thread.Agent || q.Agent == thread.LatestAgent)
	}
	if q.Person == thread.Owner {
		return true
	}
	// A question waits for everyone who holds the Thread, and the rest for its owner, or for its maker without one.
	return q.showsMaker() && q.Person == thread.Submitter && (state == ThreadStateNeedsYou || slices.Contains(waitingThreads.states, state) && thread.Owner == "")
}

// list reads every group with read. Waiting comes before working: a run that is cut off in between moves the other way,
// so no Thread is in both.
func (q ThreadWorkQuery) list(read func(group workGroup, limit int) (ThreadWorkGroup, error)) (work ThreadWork, err error) {
	for _, one := range []struct {
		into  *ThreadWorkGroup
		group workGroup
		limit int
	}{{&work.Waiting, waitingThreads, q.Limit}, {&work.Working, workingThreads, q.Limit}, {&work.Next, nextThreads, q.Limit}, {&work.Finished, finishedThreads, q.FinishedLimit}} {
		if *one.into, err = read(one.group, one.limit); err != nil {
			return ThreadWork{}, err
		}
	}
	return work, nil
}

// add takes one more Thread, and reports false when the group is full.
func (g *ThreadWorkGroup) add(thread ThreadSummary, limit int) bool {
	if len(g.Threads) == limit {
		g.More = true
		return false
	}
	g.Threads = append(g.Threads, thread)
	return true
}

// ListThreadWork lists what one user works on, as far as the reader may open it.
func (m *LocalManager) ListThreadWork(ctx context.Context, query ThreadWorkQuery) (ThreadWork, error) {
	if err := query.check(ctx); err != nil {
		return ThreadWork{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	filter := threadFilter{projects: projectSet(query.Projects)}
	var threads []*threadRecord
	for _, thread := range m.threads {
		_, repository, ok := m.threadOrderLocked(thread)
		if ok && (query.Reader == "" || HoldsThread(query.Reader, thread.submitter, thread.owner) || filter.matchesProject(repository)) && m.threadOpenLocked(thread, query.Open) {
			threads = append(threads, thread)
		}
	}
	return query.list(func(group workGroup, limit int) (ThreadWorkGroup, error) {
		done := slices.Contains(group.states, ThreadStateDone)
		found := slices.DeleteFunc(slices.Clone(threads), func(thread *threadRecord) bool { return (thread.completedAt != nil) != done })
		slices.SortFunc(found, group.first)
		var result ThreadWorkGroup
		for _, thread := range found {
			if summary := threadSummary(m.threadSnapshotLocked(thread)); query.has(group, summary) && !result.add(summary, limit) {
				break
			}
		}
		return result, nil
	})
}

func (s *SQLiteStore) ListThreadWork(ctx context.Context, query ThreadWorkQuery) (ThreadWork, error) {
	return listThreadWork(ctx, s.db, s.checkOpen, sql.TxOptions{ReadOnly: true}, sqliteWorkSQL, query, s.threadSnapshotTx)
}

func (s *PostgresStore) ListThreadWork(ctx context.Context, query ThreadWorkQuery) (ThreadWork, error) {
	return listThreadWork(ctx, s.db, s.checkOpen, sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, postgresWorkSQL, query, s.threadSnapshotTx)
}

// workSQL is what differs between the databases.
type workSQL struct {
	project projectSQL
	// agent is true when $1 is the agent of a latest run; see ThreadSummary.LatestAgent.
	agent string
	// ran narrows the finished Threads down to those the agent $1 has to do with, before the latest run of each is looked
	// up. IS TRUE makes PostgreSQL collect them once and still take the Threads in order, so it stops at the limit.
	// SQLite does without.
	ran string
	// time makes a stored time sort as the time it is.
	time string
}

var (
	sqliteWorkSQL = workSQL{project: sqliteProjectSQL, agent: threadLatestSQL(`json_extract(latest.request_json,'$.agent')=$1`),
		time: `RTRIM(t.completed_at,'Z')`} // A text without the zeros at the end of its fraction.
	postgresWorkSQL = workSQL{project: postgresProjectSQL, time: `t.completed_at`,
		agent: threadLatestSQL(`COALESCE(NULLIF((SELECT c.harness_json::jsonb->>'agent' FROM factory_rest_remote_claims c WHERE c.job_id=latest.id ORDER BY c.generation DESC LIMIT 1),''),latest.request_json::jsonb->>'agent')=$1`),
		ran: `(t.id IN (SELECT id FROM factory_threads WHERE agent=$1
			UNION ALL SELECT m.thread_id FROM factory_jobs asked JOIN factory_thread_jobs m ON m.job_id=asked.id WHERE asked.request_json::jsonb->>'agent'=$1
			UNION ALL SELECT m.thread_id FROM factory_rest_remote_claims took JOIN factory_thread_jobs m ON m.job_id=took.job_id WHERE took.harness_json::jsonb->>'agent'=$1)) IS TRUE`}
)

// query selects the IDs of the Threads that can be in the group, in its order.
func (s workSQL) query(q ThreadWorkQuery, group workGroup, limit, offset int) (string, []any, error) {
	// SQLite numbers parameters by first appearance, so args follow the query text.
	args := []any{cmp.Or(q.Person, q.Agent)}
	query := `SELECT t.id FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE ` + group.where
	if slices.Contains(group.states, ThreadStateTodo) {
		query += ` AND (t.initial_job_id IS NULL OR ` + personalStepSQL(s.project == postgresProjectSQL) + `)`
	}
	switch {
	case q.Agent != "":
		if s.ran != "" && slices.Contains(group.states, ThreadStateDone) {
			query += ` AND ` + s.ran
		}
		query += ` AND t.started_at IS NULL AND (t.agent=$1 OR ` + s.agent + `)`
	case q.showsMaker() && slices.Contains(group.states, ThreadStateNeedsYou):
		query += ` AND ` + holdsThreadSQL("t", "$1")
	default:
		query += ` AND t.owner=$1`
	}
	if q.Reader != "" {
		args = append(args, q.Reader)
		holds := holdsThreadSQL("t", "$"+fmt.Sprint(len(args)))
		var in string
		in, args = s.project.threadIn(projectSet(q.Projects), args)
		query += ` AND (` + holds + ` OR ` + in + `)`
	}
	if !q.Open.All {
		open, err := q.Open.param()
		if err != nil {
			return "", nil, err
		}
		args = append(args, open)
		query += ` AND ` + s.project.threadOpen("$"+fmt.Sprint(len(args)))
	}
	args = append(args, limit, offset)
	return query + ` ORDER BY ` + strings.Replace(group.order, `t.completed_at`, s.time, 1) + fmt.Sprintf(` LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args, nil
}

func listThreadWork(ctx context.Context, db *sql.DB, checkOpen func() error, options sql.TxOptions, dialect workSQL, query ThreadWorkQuery, snapshot func(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error)) (ThreadWork, error) {
	if err := query.check(ctx); err != nil {
		return ThreadWork{}, err
	}
	if err := checkOpen(); err != nil {
		return ThreadWork{}, err
	}
	tx, err := db.BeginTx(ctx, &options)
	if err != nil {
		return ThreadWork{}, errors.New("begin Thread work listing")
	}
	defer tx.Rollback()
	return query.list(func(group workGroup, limit int) (ThreadWorkGroup, error) {
		var result ThreadWorkGroup
		// Nearly every Thread found is in the group, so the first round is mostly the last.
		for offset := 0; ; offset += limit + 1 {
			ids, err := dialect.ids(ctx, tx, query, group, limit+1, offset)
			if err != nil {
				return ThreadWorkGroup{}, err
			}
			for _, id := range ids {
				thread, err := snapshot(ctx, tx, id, "")
				if err != nil {
					return ThreadWorkGroup{}, err
				}
				if summary := threadSummary(thread); query.has(group, summary) && !result.add(summary, limit) {
					return result, nil
				}
			}
			if len(ids) <= limit {
				return result, nil
			}
		}
	})
}

func (s workSQL) ids(ctx context.Context, tx *sql.Tx, query ThreadWorkQuery, group workGroup, limit, offset int) ([]string, error) {
	text, args, err := s.query(query, group, limit, offset)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, errors.New("read Thread work listing")
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, errors.New("decode Thread work listing")
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		return nil, errors.New("read Thread work listing")
	}
	return ids, nil
}
