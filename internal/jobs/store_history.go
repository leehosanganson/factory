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

// checkQueueCapacityTx refuses new work only while too much is queued or running.
// Finished Jobs never count: a durable store keeps its history on disk, so history
// alone must not stop new work. Both SQL stores answer this from the status index.
func checkQueueCapacityTx(ctx context.Context, tx *sql.Tx, config Config) error {
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_jobs WHERE status IN ('queued','running')`).Scan(&active); err != nil {
		return errors.New("check job queue capacity")
	}
	if active >= config.QueueCapacity+config.MaxConcurrentJobs {
		return ErrQueueFull
	}
	return nil
}

// RecentJobs returns the newest limit Jobs, oldest of them first, and says whether
// older ones exist. Unlike paging with ListJobs, its cost does not grow with history.
func (m *LocalManager) RecentJobs(ctx context.Context, limit int) (JobPage, error) {
	if err := validateJobPageRequest(ctx, 0, 0, limit); err != nil {
		return JobPage{}, err
	}
	m.mu.Lock()
	var newest []uint64
	for _, entry := range m.jobs {
		if entry.snapshot.Request.Reply == nil {
			newest = append(newest, entry.sequence)
		}
	}
	m.mu.Unlock()
	slices.Sort(newest)
	slices.Reverse(newest)
	return recentJobPage(ctx, newest, limit, m.ListJobs)
}

func (s *SQLiteStore) RecentJobs(ctx context.Context, limit int) (JobPage, error) {
	return recentJobs(ctx, s.db, s.checkOpen, limit, `SELECT queue_sequence FROM factory_jobs WHERE request_json->>'reply' IS NULL ORDER BY queue_sequence DESC LIMIT ?`, s.ListJobs)
}

func (s *PostgresStore) RecentJobs(ctx context.Context, limit int) (JobPage, error) {
	return recentJobs(ctx, s.db, s.checkOpen, limit, `SELECT queue_sequence FROM factory_jobs WHERE request_json::jsonb->>'reply' IS NULL ORDER BY queue_sequence DESC LIMIT $1`, s.ListJobs)
}

type jobLister func(ctx context.Context, after, snapshot uint64, limit int) (JobPage, error)

func recentJobs(ctx context.Context, db *sql.DB, checkOpen func() error, limit int, query string, list jobLister) (JobPage, error) {
	if err := validateJobPageRequest(ctx, 0, 0, limit); err != nil {
		return JobPage{}, err
	}
	if err := checkOpen(); err != nil {
		return JobPage{}, err
	}
	newest, err := jobPositions(ctx, db, query, limit+1)
	if err != nil {
		return JobPage{}, errors.New("read recent jobs")
	}
	return recentJobPage(ctx, newest, limit, list)
}

// jobPositions closes its rows before returning, because SQLite has one connection.
func jobPositions(ctx context.Context, db *sql.DB, query string, args ...any) ([]uint64, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var positions []uint64
	for rows.Next() {
		var position uint64
		if err := rows.Scan(&position); err != nil {
			return nil, err
		}
		positions = append(positions, position)
	}
	return positions, rows.Err()
}

// recentJobPage lists the first limit positions of newest, which is in descending order.
func recentJobPage(ctx context.Context, newest []uint64, limit int, list jobLister) (JobPage, error) {
	if len(newest) == 0 {
		return JobPage{Jobs: []JobSummary{}}, nil
	}
	older := len(newest) > limit
	if older {
		newest = newest[:limit]
	}
	page, err := list(ctx, newest[len(newest)-1]-1, newest[0], limit)
	page.HasMore = older
	return page, err
}

// UnfinishedJobs returns every queued or running Job in queue order. The queue and
// concurrency limits bound the result, so callers need not walk finished history.
func (m *LocalManager) UnfinishedJobs(ctx context.Context) ([]Snapshot, error) {
	if ctx == nil {
		return nil, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var active []*job
	for _, entry := range m.jobs {
		if !entry.snapshot.Status.Terminal() {
			active = append(active, entry)
		}
	}
	slices.SortFunc(active, func(a, b *job) int { return cmp.Compare(a.sequence, b.sequence) })
	jobs := make([]Snapshot, len(active))
	for i, entry := range active {
		jobs[i] = cloneSnapshot(entry.snapshot)
	}
	return jobs, nil
}

func (s *SQLiteStore) UnfinishedJobs(ctx context.Context) ([]Snapshot, error) {
	return unfinishedJobs(ctx, s.db, s.checkOpen, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j `, scanSnapshot)
}

func (s *PostgresStore) UnfinishedJobs(ctx context.Context) ([]Snapshot, error) {
	return unfinishedJobs(ctx, s.db, s.checkOpen, pgSnapshotQuery(), scanPostgresSnapshot)
}

func unfinishedJobs(ctx context.Context, db *sql.DB, checkOpen func() error, query string, scan func(interface{ Scan(...any) error }) (Snapshot, error)) ([]Snapshot, error) {
	if ctx == nil {
		return nil, ErrInvalidInput
	}
	if err := checkOpen(); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, query+`WHERE j.status IN ('queued','running') ORDER BY j.queue_sequence`)
	if err != nil {
		return nil, errors.New("read unfinished jobs")
	}
	defer rows.Close()
	jobs := []Snapshot{}
	for rows.Next() {
		job, err := scan(rows)
		if err != nil {
			return nil, errors.New("decode unfinished job")
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read unfinished jobs")
	}
	return jobs, nil
}

// CombineRuns counts a notebook's combine Jobs admitted for one original result.
func (m *LocalManager) CombineRuns(ctx context.Context, repository, original string) (int, error) {
	if ctx == nil {
		return 0, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	runs := 0
	for _, entry := range m.jobs {
		if combine := entry.snapshot.Request.Combine; combine != nil && combine.Original == original && entry.snapshot.Request.Repository == repository {
			runs++
		}
	}
	return runs, nil
}

func (s *SQLiteStore) CombineRuns(ctx context.Context, repository, original string) (int, error) {
	return combineRuns(ctx, s.db, s.checkOpen, `SELECT COUNT(*) FROM factory_jobs WHERE json_extract(request_json,'$.combine.original')=? AND json_extract(request_json,'$.repository')=?`, repository, original)
}

func (s *PostgresStore) CombineRuns(ctx context.Context, repository, original string) (int, error) {
	return combineRuns(ctx, s.db, s.checkOpen, `SELECT COUNT(*) FROM factory_jobs WHERE request_json::jsonb#>>'{combine,original}'=$1 AND request_json::jsonb->>'repository'=$2`, repository, original)
}

func combineRuns(ctx context.Context, db *sql.DB, checkOpen func() error, query, repository, original string) (int, error) {
	if ctx == nil {
		return 0, ErrInvalidInput
	}
	if err := checkOpen(); err != nil {
		return 0, err
	}
	var runs int
	if err := db.QueryRowContext(ctx, query, original, repository).Scan(&runs); err != nil {
		return 0, errors.New("count combine jobs")
	}
	return runs, nil
}

// threadListQuery selects one page of Thread IDs, by board position from the top.
// The position index serves the order, so a page does not sort every Thread. The
// admission position, which a Thread created without a run keeps itself and any
// other Thread takes from its first Job, only decides what the snapshot includes.
func threadListQuery(project projectSQL, filter threadFilter, before, snapshotSequence uint64, limit int) (string, []any, error) {
	// SQLite numbers parameters by first appearance, so args follow the query text.
	query := `SELECT t.id,t.position FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE COALESCE(t.list_sequence,j.queue_sequence)<=$1`
	args := []any{snapshotSequence}
	if before != 0 {
		args = append(args, before)
		query += ` AND t.position<$` + fmt.Sprint(len(args))
	}
	if filter.dates != nil {
		args = append(args, filter.dates.To, filter.dates.From)
		query += fmt.Sprintf(` AND COALESCE(NULLIF(t.start_date,''),NULLIF(t.due_date,''))<$%d AND COALESCE(NULLIF(t.due_date,''),NULLIF(t.start_date,''))>=$%d`, len(args)-1, len(args))
	}
	var scopes []string
	if filter.holder != "" {
		args = append(args, filter.holder)
		scopes = append(scopes, holdsThreadSQL("t", "$"+fmt.Sprint(len(args))))
	}
	if filter.projects != nil && (filter.dates == nil || filter.holder != "") {
		if len(filter.projects) == 0 {
			scopes = append(scopes, `1=0`)
		} else {
			marks := make([]string, 0, len(filter.projects))
			for alias := range filter.projects {
				args = append(args, alias)
				marks = append(marks, "$"+fmt.Sprint(len(args)))
			}
			scopes = append(scopes, `COALESCE(`+project.runProject("j")+`,NULLIF(t.repository,'')) IN (`+strings.Join(marks, ",")+`)`)
		}
	}
	if len(scopes) > 0 {
		join := ` AND `
		if filter.dates != nil {
			join = ` OR `
		}
		query += ` AND (` + strings.Join(scopes, join) + `)`
	}
	if !filter.open.All {
		open, err := filter.open.param()
		if err != nil {
			return "", nil, err
		}
		args = append(args, open)
		query += ` AND ` + project.threadOpen("$"+fmt.Sprint(len(args)))
	}
	args = append(args, limit+1)
	return query + ` ORDER BY t.position DESC LIMIT $` + fmt.Sprint(len(args)), args, nil
}
