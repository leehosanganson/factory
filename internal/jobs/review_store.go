package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ReviewStore interface {
	SavedReview(ctx context.Context, jobID string, number int) (ReviewRecord, error)
	SaveReview(ctx context.Context, jobID string, number int, record ReviewRecord) error
}

type ReviewRecord struct {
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
	entry := m.jobs[jobID]
	if entry == nil {
		return ErrNotFound
	}
	if entry.reviews == nil {
		entry.reviews = make(map[int]ReviewRecord)
	}
	if saved := entry.reviews[number]; saved.State == "merged" {
		if saved.Head == "" && record.State == "merged" && record.Head != "" {
			saved.Head = record.Head
			entry.reviews[number] = saved
		}
		return nil
	}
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
	err := db.QueryRowContext(ctx, `SELECT state, head, reviewer, base, reviewed_at FROM factory_job_reviews
		WHERE job_id=$1 AND number=$2`, jobID, number).Scan(&record.State, &record.Head, &record.By, &record.Base, &at)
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

func saveReview(ctx context.Context, db *sql.DB, jobID string, number int, record ReviewRecord) error {
	var at string
	if record.At != nil {
		at = record.At.Format(time.RFC3339Nano)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO factory_job_reviews(job_id, number, state, head, reviewer, base, reviewed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT(job_id, number) DO UPDATE SET state=excluded.state, head=excluded.head,
			reviewer=CASE WHEN factory_job_reviews.state='merged' THEN factory_job_reviews.reviewer ELSE excluded.reviewer END,
			base=CASE WHEN factory_job_reviews.state='merged' THEN factory_job_reviews.base ELSE excluded.base END,
			reviewed_at=CASE WHEN factory_job_reviews.state='merged' THEN factory_job_reviews.reviewed_at ELSE excluded.reviewed_at END
		WHERE factory_job_reviews.state <> 'merged'
			OR (factory_job_reviews.head='' AND excluded.state='merged' AND excluded.head<>'')`,
		jobID, number, record.State, record.Head, record.By, record.Base, at)
	return err
}
