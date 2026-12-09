package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var _ NotificationStore = (*LocalManager)(nil)
var _ NotificationStore = (*SQLiteStore)(nil)

func (s *SQLiteStore) ListNotificationsForPrincipal(ctx context.Context, principalID string, before int64, limit int) (NotificationPage, error) {
	if ctx == nil {
		return NotificationPage{}, ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return NotificationPage{}, err
	}
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return NotificationPage{}, ErrInvalidInput
	}
	if err := validateNotificationPage(ctx, before, limit); err != nil {
		return NotificationPage{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,thread_id,status,created_at FROM factory_thread_notifications WHERE owner=? AND (?=0 OR id<?) ORDER BY id DESC LIMIT ?`, principalID, before, before, limit+1)
	if err != nil {
		return NotificationPage{}, errors.New("read SQLite notification inbox")
	}
	defer rows.Close()
	page := NotificationPage{Notifications: make([]ThreadNotification, 0, limit)}
	for rows.Next() {
		var item ThreadNotification
		var created string
		if err := rows.Scan(&item.ID, &item.ThreadID, &item.Status, &created); err != nil {
			return NotificationPage{}, errors.New("read SQLite notification inbox")
		}
		item.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
		if err != nil {
			return NotificationPage{}, errors.New("decode SQLite notification timestamp")
		}
		if len(page.Notifications) == limit {
			page.HasMore = true
			break
		}
		item.NeedsAnswer = item.Status == ThreadStatusNeedsAnswer
		page.Notifications = append(page.Notifications, item)
	}
	if err := rows.Err(); err != nil {
		return NotificationPage{}, errors.New("read SQLite notification inbox")
	}
	if page.HasMore && len(page.Notifications) > 0 {
		page.NextCursor = page.Notifications[len(page.Notifications)-1].ID
	}
	return page, nil
}

func insertSQLiteThreadNotification(ctx context.Context, tx *sql.Tx, threadID string, status ThreadStatus, now time.Time) error {
	var owner string
	var closed sql.NullString
	var cycle int64
	if err := tx.QueryRowContext(ctx, `SELECT submitter,completed_at,done_cycle FROM factory_threads WHERE id=?`, threadID).Scan(&owner, &closed, &cycle); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return errors.New("read SQLite Thread notification owner")
	}
	if closed.Valid {
		return nil
	}
	cycle++
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET done_cycle=? WHERE id=?`, cycle, threadID); err != nil {
		return errors.New("advance SQLite Thread Done cycle")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_notifications(thread_id,done_cycle,owner,status,created_at) VALUES(?,?,?,?,?)`, threadID, cycle, owner, string(status), now.UTC().Format(time.RFC3339Nano)); err != nil {
		return errors.New("persist SQLite Thread notification")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_notifications WHERE id NOT IN (SELECT id FROM factory_thread_notifications ORDER BY id DESC LIMIT ?)`, maxRecordsLimit); err != nil {
		return errors.New("bound SQLite Thread notification retention")
	}
	return nil
}

// sqliteThreadStatusSQL derives a Thread status with the precedence of
// DeriveThreadStatus. ?1 is the Thread ID.
const sqliteThreadStatusSQL = `SELECT CASE
		WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=?1 AND j.status IN ('queued','running')) THEN 'in_progress'
		WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=?1 AND j.status NOT IN ('succeeded','failed','canceled')) THEN 'need_attention'
		WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id JOIN factory_job_verification_evidence e ON e.job_id=j.id WHERE m.thread_id=?1 AND m.position=(SELECT MAX(position) FROM factory_thread_jobs WHERE thread_id=?1) AND j.status='succeeded' AND json_extract(e.evidence_json,'$.awaiting_answer.question') IS NOT NULL) THEN 'needs_answer'
		ELSE 'done' END FROM factory_threads WHERE id=?1`

func sqliteThreadStatus(ctx context.Context, tx *sql.Tx, threadID string) (ThreadStatus, error) {
	var status string
	if err := tx.QueryRowContext(ctx, sqliteThreadStatusSQL, threadID).Scan(&status); err != nil {
		return "", err
	}
	return ThreadStatus(status), nil
}

// sqliteThreadDoneTransition returns the Thread of jobID and its status before
// the caller changes the Job. An empty thread ID means the Job is not in a Thread.
func sqliteThreadDoneTransition(ctx context.Context, tx *sql.Tx, jobID string) (string, ThreadStatus, error) {
	var threadID string
	err := tx.QueryRowContext(ctx, `SELECT thread_id FROM factory_thread_jobs WHERE job_id=?`, jobID).Scan(&threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", errors.New("read SQLite Thread membership for completion")
	}
	before, err := sqliteThreadStatus(ctx, tx, threadID)
	if err != nil {
		return "", "", errors.New("read prior SQLite Thread status")
	}
	return threadID, before, nil
}

// recordSQLiteDoneTransition notifies the owner when the Thread enters a
// notifiable status it did not have before the Job changed.
func recordSQLiteDoneTransition(ctx context.Context, tx *sql.Tx, threadID string, before ThreadStatus, now time.Time) error {
	if threadID == "" {
		return nil
	}
	after, err := sqliteThreadStatus(ctx, tx, threadID)
	if err != nil {
		return errors.New("read updated SQLite Thread status")
	}
	if after == before || !threadNotifies(after) {
		return nil
	}
	return insertSQLiteThreadNotification(ctx, tx, threadID, after, now)
}
