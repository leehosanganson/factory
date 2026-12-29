package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// ThreadLinkQuery limits the source tickets before reading their discussions.
// Target zero asks for the canvas. Holder restricts a member's API token to held tickets.
type ThreadLinkQuery struct {
	Folders []string
	Open    OpenProjects
	Holder  string
	Limit   int
	Target  int64
}

func (q ThreadLinkQuery) filter() threadFilter {
	return threadFilter{projects: projectSet(q.Folders), open: q.Open, holder: q.Holder}
}

func (q ThreadLinkQuery) literal() string {
	if q.Target == 0 {
		return "](#asset/A-"
	}
	return fmt.Sprintf("](#asset/A-%d)", q.Target)
}

// ThreadLinkSource supplies just the inputs for the discussion's visibility rules.
// Entries are matching comments and successful agent replies. An empty comment
// with a JobID suppresses its run request even if the comment did not match.
type ThreadLinkSource struct {
	ThreadSnapshot
	Entries []ThreadEntry
	Manual  []int64
}

func (m *LocalManager) ThreadLinks(ctx context.Context, q ThreadLinkQuery) ([]ThreadLinkSource, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	filter := q.filter()
	var records []*threadRecord
	for _, t := range m.threads {
		_, repo, ok := m.threadOrderLocked(t)
		if ok && filter.matches(t, repo) && m.threadOpenLocked(t, q.Open) {
			records = append(records, t)
		}
	}
	slices.SortFunc(records, func(a, b *threadRecord) int { return cmp.Compare(b.position, a.position) })
	more := len(records) > q.Limit
	records = records[:min(q.Limit, len(records))]
	byID := map[string]*ThreadLinkSource{}
	sources := make([]ThreadLinkSource, len(records))
	for i, t := range records {
		s := &sources[i]
		byID[t.id] = s
		for _, a := range t.assets {
			if !a.removed && a.Origin == ThreadAssetPerson && (q.Target == 0 || q.Target == a.Number) {
				s.Manual = append(s.Manual, a.Number)
			}
		}
		slices.Sort(s.Manual)
	}
	literal := q.literal()
	for _, c := range m.comments {
		s := byID[c.threadID]
		if s == nil {
			continue
		}
		if strings.Contains(c.entry.Body, literal) {
			s.Entries = append(s.Entries, ThreadEntry{Body: c.entry.Body, JobID: c.entry.JobID})
		} else if job := m.jobs[c.entry.JobID]; job != nil && strings.Contains(job.snapshot.Request.Task, literal) {
			s.Entries = append(s.Entries, ThreadEntry{JobID: c.entry.JobID})
		}
	}
	for id, ref := range m.replies {
		if s := byID[ref.ThreadID]; s != nil {
			j := m.jobs[id].snapshot
			if j.Status == StatusSucceeded && j.Verification != nil && strings.Contains(j.Verification.Reply, literal) {
				s.Entries = append(s.Entries, ThreadEntry{Body: j.Verification.Reply})
			}
		}
	}
	matches := sources[:0]
	for i, t := range records {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		s := sources[i]
		if q.Target != 0 && len(s.Manual) == 0 && len(s.Entries) == 0 && !m.threadContainsLocked(t, literal) {
			continue
		}
		s.ThreadSnapshot = m.threadSnapshotLocked(t)
		matches = append(matches, s)
	}
	return matches, more, nil
}

func (m *LocalManager) threadContainsLocked(t *threadRecord, literal string) bool {
	if strings.Contains(t.task, literal) {
		return true
	}
	for _, id := range t.jobIDs {
		j := m.jobs[id].snapshot
		if strings.Contains(j.Request.Task, literal) {
			return true
		}
		if j.Verification != nil && (strings.Contains(j.Verification.Reply, literal) || j.AwaitingAnswer() && strings.Contains(j.Verification.AwaitingAnswer.Question, literal)) {
			return true
		}
	}
	return false
}

func (s sqlAssetIDs) ThreadLinks(ctx context.Context, q ThreadLinkQuery) ([]ThreadLinkSource, bool, error) {
	return readThreadLinks(ctx, s.db, s.postgres, q)
}

// Keep the listing's access predicate and limit, but not its per-ticket snapshot
// reads. Only matching comments cross the database boundary. For hits we need the
// runs in order: the first request and failed replies have different readers.
func readThreadLinks(ctx context.Context, db replyReader, postgres bool, q ThreadLinkQuery) ([]ThreadLinkSource, bool, error) {
	project, request, evidence := sqliteProjectSQL, "j.request_json", "v.evidence_json"
	if postgres {
		project, request, evidence = postgresProjectSQL, request+"::jsonb", evidence+"::jsonb"
	}
	scope, args, err := threadListQuery(project, q.filter(), 0, math.MaxInt64, q.Limit)
	if err != nil {
		return nil, false, err
	}
	args = append(args, "%"+q.literal()+"%", q.Target)
	pattern, target := fmt.Sprintf("$%d", len(args)-1), fmt.Sprintf("$%d", len(args))
	task, reply, question := request+`->>'task'`, evidence+`->>'reply'`, evidence+`->'awaiting_answer'->>'question'`
	query := `WITH scope AS (` + scope + `), tickets AS (SELECT * FROM scope ORDER BY position DESC LIMIT ` + fmt.Sprint(q.Limit) + `),
 hits AS (
 SELECT c.thread_id,c.body,0 AS number FROM factory_thread_entries c JOIN tickets t ON t.id=c.thread_id WHERE c.body LIKE ` + pattern + `
 UNION ALL SELECT a.thread_id,` + reply + `,0 FROM factory_agent_replies a JOIN tickets t ON t.id=a.thread_id
 JOIN factory_jobs j ON j.id=a.job_id JOIN factory_job_verification_evidence v ON v.job_id=j.id
 WHERE j.status='succeeded' AND ` + reply + ` LIKE ` + pattern + `
 UNION ALL SELECT a.thread_id,'',a.asset_number FROM factory_thread_assets a JOIN tickets t ON t.id=a.thread_id
 WHERE a.origin='person' AND a.removed_at IS NULL AND (a.asset_number=` + target + ` OR ` + target + `=0)),
 selected AS (
 SELECT t.id FROM tickets s JOIN factory_threads t ON t.id=s.id WHERE ` + target + `=0 OR t.task LIKE ` + pattern + ` OR t.id IN (SELECT thread_id FROM hits)
 OR EXISTS (SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id LEFT JOIN factory_job_verification_evidence v ON v.job_id=j.id
 WHERE m.thread_id=t.id AND (` + task + ` LIKE ` + pattern + ` OR ` + reply + ` LIKE ` + pattern + ` OR ` + question + ` LIKE ` + pattern + `))),
 items AS (
 SELECT s.id,m.job_id,COALESCE(m.position,0) AS pos,'' AS body,0 AS number FROM selected s LEFT JOIN factory_thread_jobs m ON m.thread_id=s.id
 UNION ALL SELECT thread_id,NULL,NULL,body,number FROM hits)
 SELECT totals.n,COALESCE(i.id,''),COALESCE(i.body,''),COALESCE(i.number,0),
 COALESCE(t.submitter,''),COALESCE(t.owner,''),COALESCE(t.repository,''),COALESCE(t.task,''),t.created_at,
 COALESCE(j.id,''),COALESCE(j.submitter,''),COALESCE(j.status,''),j.updated_at,
 COALESCE(` + project.runProject("j") + `,''),COALESCE(` + task + `,''),COALESCE(` + reply + `,''),COALESCE(` + question + `,''),
 EXISTS(SELECT 1 FROM factory_thread_entries c WHERE c.thread_id=t.id AND c.job_id=j.id)
 FROM (SELECT count(*) AS n FROM scope) totals LEFT JOIN items i ON true LEFT JOIN factory_threads t ON t.id=i.id AND i.pos IS NOT NULL
 LEFT JOIN factory_jobs j ON j.id=i.job_id LEFT JOIN factory_job_verification_evidence v ON v.job_id=j.id
 ORDER BY i.id,i.pos NULLS LAST,i.number,i.body`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var sources []ThreadLinkSource
	var count int
	for rows.Next() {
		var id, body, creator, owner, repo, description, job, author, status, folder, task, reply, question string
		var created, updated sql.NullString
		var number int64
		var linked bool
		if err := rows.Scan(&count, &id, &body, &number, &creator, &owner, &repo, &description, &created, &job, &author, &status, &updated, &folder, &task, &reply, &question, &linked); err != nil {
			return nil, false, err
		}
		if id == "" {
			continue
		}
		if len(sources) == 0 || sources[len(sources)-1].Thread.ID != id {
			at, err := time.Parse(time.RFC3339Nano, created.String)
			if err != nil {
				return nil, false, err
			}
			sources = append(sources, ThreadLinkSource{ThreadSnapshot: ThreadSnapshot{Thread: Thread{ID: id, Submitter: creator, Owner: owner, Repository: repo, Task: description, UpdatedAt: at}}})
		}
		s := &sources[len(sources)-1]
		if number != 0 {
			s.Manual = append(s.Manual, number)
		} else if body != "" {
			s.Entries = append(s.Entries, ThreadEntry{Body: body})
		}
		if job == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, updated.String)
		if err != nil {
			return nil, false, err
		}
		if at.After(s.Thread.UpdatedAt) {
			s.Thread.UpdatedAt = at
		}
		j := Snapshot{ID: job, Submitter: author, Status: Status(status), Request: Request{Repository: folder, Task: task}}
		if reply != "" || question != "" {
			j.Verification = &VerificationEvidence{Reply: reply}
			if question != "" {
				j.Verification.AwaitingAnswer = &AwaitingAnswer{Question: question}
			}
		}
		if linked {
			s.Entries = append(s.Entries, ThreadEntry{JobID: job})
		}
		s.Jobs = append(s.Jobs, j)
	}
	for i := range sources {
		sources[i].Thread.Status = DeriveThreadStatus(sources[i].Jobs, nil)
	}
	return sources, count > q.Limit, rows.Err()
}
