package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"
)

const ReviewSweep = "sweep"

type ReviewStore interface {
	LatestCodeMerges(ctx context.Context) (map[string]CodeMerge, error)
	ListPendingReviews(ctx context.Context, before, sequence uint64) (ThreadPage, error)
	ClaimReview(ctx context.Context, provider, link string, now, until time.Time) (bool, error)
	MarkReviewChecked(ctx context.Context, jobID string, number int, now time.Time) error
	SavedReview(ctx context.Context, jobID string, number int) (ReviewRecord, error)
	SaveReview(ctx context.Context, jobID string, number int, record ReviewRecord) error
}

func (s *LocalManager) ListPendingReviews(ctx context.Context, before, sequence uint64) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{pendingReview: true, open: OpenProjects{All: true}}, before, sequence, MaxThreadListLimit)
}

func (s *SQLiteStore) ListPendingReviews(ctx context.Context, before, sequence uint64) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{pendingReview: true, open: OpenProjects{All: true}}, before, sequence, MaxThreadListLimit)
}

func (s *PostgresStore) ListPendingReviews(ctx context.Context, before, sequence uint64) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{pendingReview: true, open: OpenProjects{All: true}}, before, sequence, MaxThreadListLimit)
}

// ClaimReview reserves one request across Controllers. An empty link extends
// the provider-wide pause after a rate limit response.
func (m *LocalManager) ClaimReview(ctx context.Context, provider, link string, now, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if m.reviewClaims == nil {
		m.reviewClaims = make(map[string]time.Time)
	}
	if link == "" {
		if until.After(m.reviewClaims[provider]) {
			m.reviewClaims[provider] = until
		}
		return true, nil
	}
	if now.Before(m.reviewClaims[provider]) || now.Before(m.reviewClaims[link]) {
		return false, nil
	}
	if link == ReviewSweep {
		for k, deadline := range m.reviewClaims {
			if !now.Before(deadline) {
				delete(m.reviewClaims, k)
			}
		}
	}
	m.reviewClaims[link] = until
	return true, nil
}

func (s *SQLiteStore) ClaimReview(ctx context.Context, provider, link string, now, until time.Time) (bool, error) {
	return claimReview(ctx, s.db, provider, link, now, until)
}

func (s *PostgresStore) ClaimReview(ctx context.Context, provider, link string, now, until time.Time) (bool, error) {
	return claimReview(ctx, s.db, provider, link, now, until)
}

func claimReview(ctx context.Context, db *sql.DB, provider, link string, now, until time.Time) (bool, error) {
	if link == "" {
		_, err := db.ExecContext(ctx, `INSERT INTO factory_review_claims(scope,until_ms) VALUES ($1,$2)
			ON CONFLICT(scope) DO UPDATE SET until_ms=excluded.until_ms WHERE factory_review_claims.until_ms<excluded.until_ms`, provider, until.UnixMilli())
		return err == nil, err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO factory_review_claims(scope,until_ms)
		SELECT $1,$2 WHERE NOT EXISTS(SELECT 1 FROM factory_review_claims WHERE scope=$3 AND until_ms>$4)
		ON CONFLICT(scope) DO UPDATE SET until_ms=excluded.until_ms WHERE factory_review_claims.until_ms<=$4`, link, until.UnixMilli(), provider, now.UnixMilli())
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 1 && link == ReviewSweep {
		_, err = db.ExecContext(ctx, `DELETE FROM factory_review_claims WHERE until_ms<=$1`, now.UnixMilli())
	}
	return count == 1, err
}

// MarkReviewChecked records even unsuccessful polls without changing the last
// confirmed host state. Claim expiry must not erase the polling order.
func (m *LocalManager) MarkReviewChecked(ctx context.Context, jobID string, number int, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[jobID]
	if entry == nil {
		return ErrNotFound
	}
	if entry.reviews == nil {
		entry.reviews = make(map[int]ReviewRecord)
	}
	record := entry.reviews[number]
	record.CheckedMS = max(record.CheckedMS, now.UnixMilli())
	entry.reviews[number] = record
	return nil
}

func (s *SQLiteStore) MarkReviewChecked(ctx context.Context, jobID string, number int, now time.Time) error {
	return markReviewChecked(ctx, s.db, jobID, number, now)
}

func (s *PostgresStore) MarkReviewChecked(ctx context.Context, jobID string, number int, now time.Time) error {
	return markReviewChecked(ctx, s.db, jobID, number, now)
}

func markReviewChecked(ctx context.Context, db *sql.DB, jobID string, number int, now time.Time) error {
	_, err := db.ExecContext(ctx, `INSERT INTO factory_job_reviews(job_id,number,state,head,reviewer,base,reviewed_at,checked_ms)
		VALUES ($1,$2,'','','','','',$3)
		ON CONFLICT(job_id,number) DO UPDATE SET checked_ms=excluded.checked_ms
		WHERE factory_job_reviews.checked_ms<excluded.checked_ms`, jobID, number, now.UnixMilli())
	return err
}

// ApprovedReview may refer to an earlier run when a follow-up failed.
type ApprovedReview struct {
	IssueVersion string
	JobID        string
	Number       int
	Record       ReviewRecord
}

type ReviewRecord struct {
	CheckedMS             int64
	State, Head, By, Base string
	At                    *time.Time
}

func (record ReviewRecord) clone() ReviewRecord {
	if record.At != nil {
		at := *record.At
		record.At = &at
	}
	return record
}

func (m *LocalManager) SavedReview(ctx context.Context, jobID string, number int) (ReviewRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return ReviewRecord{}, err
	}
	entry := m.jobs[jobID]
	if entry == nil {
		return ReviewRecord{}, nil
	}
	return entry.reviews[number].clone(), nil
}

func (m *LocalManager) SaveReview(ctx context.Context, jobID string, number int, record ReviewRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.saveReviewLocked(jobID, number, record)
}

func (m *LocalManager) saveReviewLocked(jobID string, number int, record ReviewRecord) error {
	entry := m.jobs[jobID]
	if entry == nil {
		return ErrNotFound
	}
	if entry.reviews == nil {
		entry.reviews = make(map[int]ReviewRecord)
	}
	if saved := entry.reviews[number]; saved.State == "merged" {
		if record.State == "merged" {
			saved.Head = cmp.Or(saved.Head, record.Head)
			saved.By = cmp.Or(saved.By, record.By)
			saved.Base = cmp.Or(saved.Base, record.Base)
			saved.At = cmp.Or(saved.At, record.At)
			entry.reviews[number] = saved.clone()
		}
		return nil
	}
	record.CheckedMS = entry.reviews[number].CheckedMS
	entry.reviews[number] = record.clone()
	return nil
}

func (s *SQLiteStore) SavedReview(ctx context.Context, jobID string, number int) (ReviewRecord, error) {
	return savedReview(ctx, s.db, jobID, number)
}

func (s *PostgresStore) SavedReview(ctx context.Context, jobID string, number int) (ReviewRecord, error) {
	return savedReview(ctx, s.db, jobID, number)
}

func savedReview(ctx context.Context, db *sql.DB, jobID string, number int) (ReviewRecord, error) {
	var record ReviewRecord
	var at string
	err := db.QueryRowContext(ctx, `SELECT state, head, reviewer, base, reviewed_at, checked_ms FROM factory_job_reviews
		WHERE job_id=$1 AND number=$2`, jobID, number).Scan(&record.State, &record.Head, &record.By, &record.Base, &at, &record.CheckedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return ReviewRecord{}, nil
	}
	if err != nil {
		return ReviewRecord{}, err
	}
	if at != "" {
		parsed, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return ReviewRecord{}, err
		}
		record.At = &parsed
	}
	return record, nil
}

func (s *SQLiteStore) SaveReview(ctx context.Context, jobID string, number int, record ReviewRecord) error {
	return saveReview(ctx, s.db, jobID, number, record)
}

func (s *PostgresStore) SaveReview(ctx context.Context, jobID string, number int, record ReviewRecord) error {
	return saveReview(ctx, s.db, jobID, number, record)
}

type reviewWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func saveReview(ctx context.Context, db reviewWriter, jobID string, number int, record ReviewRecord) error {
	var at string
	if record.At != nil {
		at = record.At.Format(time.RFC3339Nano)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO factory_job_reviews(job_id, number, state, head, reviewer, base, reviewed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT(job_id, number) DO UPDATE SET state=excluded.state,
			head=CASE WHEN factory_job_reviews.state='merged' AND factory_job_reviews.head<>'' THEN factory_job_reviews.head ELSE excluded.head END,
			reviewer=CASE WHEN factory_job_reviews.state='merged' AND factory_job_reviews.reviewer<>'' THEN factory_job_reviews.reviewer ELSE excluded.reviewer END,
			base=CASE WHEN factory_job_reviews.state='merged' AND factory_job_reviews.base<>'' THEN factory_job_reviews.base ELSE excluded.base END,
			reviewed_at=CASE WHEN factory_job_reviews.state='merged' AND factory_job_reviews.reviewed_at<>'' THEN factory_job_reviews.reviewed_at ELSE excluded.reviewed_at END
		WHERE factory_job_reviews.state <> 'merged' OR excluded.state='merged'`,
		jobID, number, record.State, record.Head, record.By, record.Base, at)
	return err
}

type CodeMerge struct {
	At           time.Time
	ThreadID, By string
	Number       int
}

func (m *LocalManager) LatestCodeMerges(ctx context.Context) (map[string]CodeMerge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	latest := make(map[string]CodeMerge)
	for _, entry := range m.jobs {
		alias := entry.snapshot.Request.Repository
		for number, review := range entry.reviews {
			if review.State == "merged" && review.At != nil && review.At.After(latest[alias].At) {
				latest[alias] = CodeMerge{At: *review.At, ThreadID: entry.threadID, By: review.By, Number: number}
			}
		}
	}
	return latest, ctx.Err()
}

func (s *SQLiteStore) LatestCodeMerges(ctx context.Context) (map[string]CodeMerge, error) {
	return latestCodeMerges(ctx, s.db, sqliteProjectSQL)
}

func (s *PostgresStore) LatestCodeMerges(ctx context.Context) (map[string]CodeMerge, error) {
	return latestCodeMerges(ctx, s.db, postgresProjectSQL)
}

func latestCodeMerges(ctx context.Context, db *sql.DB, project projectSQL) (map[string]CodeMerge, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+project.runProject("j")+`, r.reviewed_at, r.reviewer, r.number, COALESCE(run.thread_id,'') FROM factory_job_reviews r
		LEFT JOIN factory_thread_jobs run ON run.job_id=r.job_id
		JOIN factory_jobs j ON j.id=r.job_id WHERE r.state='merged' AND r.reviewed_at<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latest := make(map[string]CodeMerge)
	for rows.Next() {
		var alias, stamp string
		var merge CodeMerge
		if err := rows.Scan(&alias, &stamp, &merge.By, &merge.Number, &merge.ThreadID); err != nil {
			return nil, err
		}
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil && at.After(latest[alias].At) {
			merge.At = at
			latest[alias] = merge
		}
	}
	return latest, rows.Err()
}
