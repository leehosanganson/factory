package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// A lookup reads this many texts that may hold a link, the first of each ticket before the second of any.
const (
	maxTicketLinkTexts = 100
	maxLinkTexts       = 5000
)

// ThreadLinkQuery limits the source tickets before reading their discussions.
// Target zero asks for the canvas. Holder restricts a member's API token to held tickets.
// Reader decides which texts count: a text they may not open never reaches a limit.
type ThreadLinkQuery struct {
	Reader  string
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

// ThreadLinkSource lists linked asset numbers in ascending order. After checking access across
// all runs, keep only the first (title), latest (question), most recently updated (time)
// and highest-priority unfinished run (status).
type ThreadLinkSource struct {
	ThreadSnapshot
	Links []int64
}

func (s *ThreadLinkSource) read(body string, target int64) {
	if target != 0 && len(s.Links) > 0 {
		return
	}
	VisitAssetLinks(body, func(n int64) bool {
		if target != 0 && n != target {
			return true
		}
		if !slices.Contains(s.Links, n) {
			s.Links = append(s.Links, n)
		}
		return target == 0
	})
}

// linkedSources drops the tickets without the target, in board order. More says that a text left unread may hold a link.
func linkedSources(sources []*ThreadLinkSource, unread func(*ThreadLinkSource) bool, target int64) (linked []ThreadLinkSource, more bool) {
	slices.SortFunc(sources, func(a, b *ThreadLinkSource) int {
		return cmp.Or(cmp.Compare(b.Thread.Position, a.Thread.Position), cmp.Compare(a.Thread.ID, b.Thread.ID))
	})
	for _, s := range sources {
		more = more || unread(s) && (target == 0 || len(s.Links) == 0)
		if target == 0 || len(s.Links) > 0 {
			slices.Sort(s.Links)
			s.Links = slices.Compact(s.Links)
			linked = append(linked, *s)
		}
	}
	return linked, more
}

// ThreadLinks follows the discussion's own rules for a text and its reader, see timeline in the API. So does the
// query of the SQL stores.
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
	literal := q.literal()
	texts, found := map[string][]string{}, map[string]int{}
	add := func(id, body string) {
		if strings.Contains(body, literal) {
			if found[id]++; found[id] <= maxTicketLinkTexts {
				texts[id] = append(texts[id], body)
			}
		}
	}
	listed := map[string]bool{}
	for _, t := range records {
		listed[t.id] = true
		if HoldsThread(q.Reader, t.submitter, t.owner) {
			add(t.id, t.task)
		}
	}
	commented := map[string]bool{}
	for _, c := range m.comments {
		if listed[c.threadID] {
			commented[c.entry.JobID] = true
			add(c.threadID, c.entry.Body)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(m.replies)) {
		thread, job := m.replies[id].ThreadID, m.jobs[id]
		if listed[thread] && job != nil && job.snapshot.Status == StatusSucceeded && job.snapshot.Verification != nil {
			add(thread, job.snapshot.Verification.Reply)
		}
	}
	sources := make([]*ThreadLinkSource, len(records))
	for i, t := range records {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		s := &ThreadLinkSource{ThreadSnapshot: ThreadSnapshot{Thread: Thread{ID: t.id, Position: t.position}}}
		sources[i] = s
		for _, a := range t.assets {
			if !a.removed && a.Origin == ThreadAssetPerson && (q.Target == 0 || q.Target == a.Number) {
				s.Links = append(s.Links, a.Number)
			}
		}
		for at, id := range t.jobIDs {
			j := &m.jobs[id].snapshot
			if (at > 0 || HoldsThread(q.Reader, t.submitter, t.owner)) && !commented[j.ID] {
				add(t.id, j.Request.Task)
			}
			if j.Verification != nil && (j.Status == StatusSucceeded || j.Status == StatusFailed && ReadsThreadJob(q.Reader, t.submitter, t.owner, j.Submitter)) {
				add(t.id, j.Verification.Reply)
			}
			if j.AwaitingAnswer() {
				add(t.id, j.Verification.AwaitingAnswer.Question)
			}
		}
	}
	read := map[string]int{}
	left := maxLinkTexts
	for n := range maxTicketLinkTexts {
		for _, s := range sources {
			if id := s.Thread.ID; n < len(texts[id]) && left > 0 {
				left--
				read[id]++
				s.read(texts[id][n], q.Target)
			}
		}
	}
	linked, unread := linkedSources(sources, func(s *ThreadLinkSource) bool { return read[s.Thread.ID] < found[s.Thread.ID] }, q.Target)
	for i := range linked {
		linked[i].ThreadSnapshot = m.linkSnapshotLocked(m.threads[linked[i].Thread.ID])
	}
	return linked, more || unread, nil
}

// linkSnapshotLocked has the runs that ThreadLinkSource names, each without its result.
func (m *LocalManager) linkSnapshotLocked(t *threadRecord) ThreadSnapshot {
	var changed, unsettled *Snapshot
	for _, id := range t.jobIDs {
		j := &m.jobs[id].snapshot
		if changed == nil || j.UpdatedAt.After(changed.UpdatedAt) {
			changed = j
		}
		if j.Status != StatusSucceeded && j.Status != StatusFailed && j.Status != StatusCanceled &&
			(unsettled == nil || unsettled.Status == StatusQueued || unsettled.Status == StatusRunning) {
			unsettled = j
		}
	}
	s := ThreadSnapshot{Thread: Thread{ID: t.id, Submitter: t.submitter, Owner: t.owner, Repository: t.repository, Task: t.task, Position: t.position, UpdatedAt: t.createdAt}}
	newest := map[string]int{}
	for at, id := range t.jobIDs {
		newest[m.jobs[id].snapshot.Line] = at
	}
	for at, id := range t.jobIDs {
		j := &m.jobs[id].snapshot
		if at > 0 && newest[j.Line] != at && j != changed && j != unsettled {
			continue
		}
		one := Snapshot{ID: id, Line: j.Line, Submitter: j.Submitter, Status: j.Status, UpdatedAt: j.UpdatedAt, Request: Request{Repository: j.Request.Repository}}
		if at == 0 {
			one.Request.Task = j.Request.Task
		}
		if j.AwaitingAnswer() {
			one.Verification = &VerificationEvidence{AwaitingAnswer: &AwaitingAnswer{}}
		}
		s.Jobs = append(s.Jobs, one)
	}
	if changed != nil && changed.UpdatedAt.After(s.Thread.UpdatedAt) {
		s.Thread.UpdatedAt = changed.UpdatedAt
	}
	s.settle(nil)
	return s
}

func (s sqlAssetIDs) ThreadLinks(ctx context.Context, q ThreadLinkQuery) ([]ThreadLinkSource, bool, error) {
	return readThreadLinks(ctx, s.db, s.postgres, q)
}

// One query reads the listing's tickets, then only the texts their reader may open. It ranks those without their
// bodies, so the limits hold before a body is read, and each body is dropped once its links are known.
func readThreadLinks(ctx context.Context, db replyReader, postgres bool, q ThreadLinkQuery) ([]ThreadLinkSource, bool, error) {
	project, request, evidence, at, holdsText := sqliteProjectSQL, "j.request_json", "v.evidence_json", "julianday(j.updated_at) DESC, RTRIM(j.updated_at,'Z')", "instr"
	if postgres {
		project, request, evidence, at, holdsText = postgresProjectSQL, request+"::jsonb", evidence+"::jsonb", "j.updated_at", "strpos"
	}
	scope, args, err := threadListQuery(project, q.filter(), 0, math.MaxInt64, q.Limit)
	if err != nil {
		return nil, false, err
	}
	// SQLite numbers parameters by first appearance, so these follow the query text too.
	args = append(args, q.Reader, q.literal(), q.Target)
	reader, literal, target := fmt.Sprintf("$%d", len(args)-2), fmt.Sprintf("$%d", len(args)-1), fmt.Sprintf("$%d", len(args))
	task, reply, question := request+`->>'task'`, evidence+`->>'reply'`, evidence+`->'awaiting_answer'->>'question'`
	holds := `(` + reader + `<>'' AND ` + holdsThreadSQL("t", reader) + `)`
	// LIKE ignores case in SQLite.
	links := func(text string) string { return holdsText + `(` + text + `,` + literal + `)>0` }
	const first = `NOT EXISTS (SELECT 1 FROM factory_thread_jobs p WHERE p.thread_id=m.thread_id AND p.position<m.position)`
	const runs = ` FROM tickets s JOIN factory_threads t ON t.id=s.id JOIN factory_thread_jobs m ON m.thread_id=t.id JOIN factory_jobs j ON j.id=m.job_id `
	const proof = `JOIN factory_job_verification_evidence v ON v.job_id=j.id `
	query := `WITH scope AS (` + scope + `), tickets AS (SELECT * FROM scope ORDER BY position DESC LIMIT ` + fmt.Sprint(q.Limit) + `),
 texts AS (
 SELECT t.id AS thread_id,'task' AS source,0 AS kind,0 AS number,'' AS ref FROM tickets s JOIN factory_threads t ON t.id=s.id WHERE ` + holds + ` AND ` + links("t.task") + `
 UNION ALL SELECT c.thread_id,'comment',1,c.seq,c.id FROM factory_thread_entries c JOIN tickets s ON s.id=c.thread_id WHERE ` + links("c.body") + `
 UNION ALL SELECT a.thread_id,'reply',2,0,a.job_id FROM factory_agent_replies a JOIN tickets s ON s.id=a.thread_id JOIN factory_jobs j ON j.id=a.job_id ` + proof + `
 WHERE j.status='succeeded' AND ` + links(reply) + `
 UNION ALL SELECT t.id,'request',3,m.position,j.id` + runs + `WHERE (` + holds + ` OR NOT ` + first + `)
 AND j.id NOT IN (SELECT job_id FROM factory_ticket_task_runs)
 AND j.id NOT IN (SELECT c.job_id FROM factory_thread_entries c JOIN tickets s ON s.id=c.thread_id WHERE c.job_id IS NOT NULL) AND ` + links(task) + `
 UNION ALL SELECT t.id,'reply',4,m.position,j.id` + runs + proof + `WHERE (j.status='succeeded' OR j.status='failed' AND ` + holds + ` AND ` + reader + ` IN (t.submitter,j.submitter))
 AND ` + links(reply) + `
 UNION ALL SELECT t.id,'question',5,m.position,j.id` + runs + proof + `WHERE j.status='succeeded' AND ` + links(question) + `),
 ranked AS (SELECT texts.*,row_number() OVER (PARTITION BY thread_id ORDER BY CASE WHEN kind<3 THEN kind ELSE 3 END,number,kind,ref) AS n,count(*) OVER (PARTITION BY thread_id) AS found FROM texts),
 picked AS (SELECT ranked.* FROM ranked JOIN tickets s ON s.id=thread_id WHERE n<=` + fmt.Sprint(maxTicketLinkTexts) + ` ORDER BY n,s.position DESC LIMIT ` + fmt.Sprint(maxLinkTexts) + `),
 manual AS (SELECT a.thread_id,a.asset_number FROM factory_thread_assets a JOIN tickets s ON s.id=a.thread_id
 WHERE a.origin='person' AND a.removed_at IS NULL AND (a.asset_number=` + target + ` OR ` + target + `=0)),
 runs AS (SELECT s.id,m.position,m.job_id,row_number() OVER (PARTITION BY s.id ORDER BY m.position) AS oldest,
 row_number() OVER (PARTITION BY s.id,m.line ORDER BY m.position DESC) AS latest,row_number() OVER (PARTITION BY s.id ORDER BY ` + at + ` DESC) AS changed,
 row_number() OVER (PARTITION BY s.id ORDER BY CASE WHEN j.status IN ('succeeded','failed','canceled') THEN 2 WHEN j.status IN ('queued','running') THEN 1 ELSE 0 END) AS unsettled
 FROM tickets s LEFT JOIN factory_thread_jobs m ON m.thread_id=s.id LEFT JOIN factory_jobs j ON j.id=m.job_id
 WHERE ` + target + `=0 OR s.id IN (SELECT thread_id FROM picked) OR s.id IN (SELECT thread_id FROM manual)),
 items AS (
 SELECT id,'run' AS source,COALESCE(position,0) AS number,job_id AS ref FROM runs WHERE 1 IN (oldest,latest,changed,unsettled)
 UNION ALL SELECT thread_id,source,found,ref FROM picked
 UNION ALL SELECT thread_id,'asset',asset_number,'' FROM manual)
 SELECT totals.n,COALESCE(i.id,''),COALESCE(i.source,''),COALESCE(i.number,0),
 COALESCE(CASE i.source WHEN 'task' THEN t.task WHEN 'comment' THEN c.body WHEN 'request' THEN ` + task + ` WHEN 'reply' THEN ` + reply + ` WHEN 'question' THEN ` + question + `
 WHEN 'run' THEN CASE WHEN m.job_id IS NULL THEN t.task WHEN ` + first + ` THEN ` + task + ` END END,''),
 COALESCE(t.submitter,''),COALESCE(t.owner,''),COALESCE(t.repository,''),t.created_at,COALESCE(t.position,0),
 COALESCE(j.id,''),COALESCE(j.submitter,''),COALESCE(j.status,''),j.updated_at,COALESCE(` + project.runProject("j") + `,''),i.source='run' AND ` + question + ` IS NOT NULL,COALESCE(` + personalStepSQL(postgres) + `,false),COALESCE(m.line,'')
 FROM (SELECT count(*) AS n FROM scope) totals LEFT JOIN items i ON true LEFT JOIN factory_threads t ON t.id=i.id
 LEFT JOIN factory_thread_entries c ON i.source='comment' AND c.id=i.ref LEFT JOIN factory_jobs j ON i.source<>'comment' AND j.id=i.ref
 LEFT JOIN factory_thread_jobs m ON i.source='run' AND m.job_id=j.id LEFT JOIN factory_job_verification_evidence v ON v.job_id=j.id`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	type run struct {
		at int64
		Snapshot
	}
	byID, runsOf := map[string]*ThreadLinkSource{}, map[string][]run{}
	read, found := map[string]int64{}, map[string]int64{}
	var count int
	for rows.Next() {
		var id, source, body, creator, owner, repo, job, author, status, folder, line string
		var created, updated sql.NullString
		var number, position int64
		var asked, personal bool
		if err := rows.Scan(&count, &id, &source, &number, &body, &creator, &owner, &repo, &created, &position, &job, &author, &status, &updated, &folder, &asked, &personal, &line); err != nil {
			return nil, false, err
		}
		if id == "" {
			continue
		}
		s := byID[id]
		if s == nil {
			at, err := time.Parse(time.RFC3339Nano, created.String)
			if err != nil {
				return nil, false, err
			}
			s = &ThreadLinkSource{ThreadSnapshot: ThreadSnapshot{Thread: Thread{ID: id, Submitter: creator, Owner: owner, Repository: repo, Position: position, UpdatedAt: at}}}
			if personal {
				s.Thread.Status = ThreadStatusTodo
			}
			byID[id] = s
		}
		switch {
		case source == "asset":
			s.Links = append(s.Links, number)
		case source != "run":
			read[id]++
			found[id] = number
			s.read(body, q.Target)
		case job == "":
			s.Thread.Task = body
		default:
			at, err := time.Parse(time.RFC3339Nano, updated.String)
			if err != nil {
				return nil, false, err
			}
			if at.After(s.Thread.UpdatedAt) {
				s.Thread.UpdatedAt = at
			}
			j := Snapshot{ID: job, Line: line, Submitter: author, Status: Status(status), Request: Request{Repository: folder, Task: body}}
			if asked {
				j.Verification = &VerificationEvidence{AwaitingAnswer: &AwaitingAnswer{}}
			}
			runsOf[id] = append(runsOf[id], run{number, j})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	for id, s := range byID {
		slices.SortFunc(runsOf[id], func(a, b run) int { return cmp.Compare(a.at, b.at) })
		for _, r := range runsOf[id] {
			s.Jobs = append(s.Jobs, r.Snapshot)
		}
		if s.Thread.Status == "" {
			s.settle(nil)
		}
	}
	linked, unread := linkedSources(slices.Collect(maps.Values(byID)), func(s *ThreadLinkSource) bool { return read[s.Thread.ID] < found[s.Thread.ID] }, q.Target)
	return linked, count > q.Limit || unread, nil
}
