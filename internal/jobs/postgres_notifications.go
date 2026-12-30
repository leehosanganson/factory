package restjobs

import (
	"context"
	"database/sql"
	"errors"
)

var _ NotificationStore = (*PostgresStore)(nil)

func (s *PostgresStore) ListNotificationsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before int64, limit int) (NotificationPage, error) {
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
	query, args, err := notificationListQuery(postgresProjectSQL, principalID, open, before, limit)
	if err != nil {
		return NotificationPage{}, err
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return NotificationPage{}, errors.New("read PostgreSQL notification inbox")
	}
	defer rows.Close()
	page := NotificationPage{Notifications: make([]ThreadNotification, 0, limit)}
	for rows.Next() {
		var item ThreadNotification
		if err := rows.Scan(&item.ID, &item.ThreadID, &item.Status, &item.Count, &item.FirstID, &item.CreatedAt); err != nil {
			return NotificationPage{}, errors.New("read PostgreSQL notification inbox")
		}
		if len(page.Notifications) == limit {
			page.HasMore = true
			break
		}
		item.decode()
		page.Notifications = append(page.Notifications, item)
	}
	if err := rows.Err(); err != nil {
		return NotificationPage{}, errors.New("read PostgreSQL notification inbox")
	}
	if page.HasMore && len(page.Notifications) > 0 {
		page.NextCursor = page.Notifications[len(page.Notifications)-1].ID
	}
	return page, nil
}

func (s *PostgresStore) insertThreadNotification(ctx context.Context, tx *sql.Tx, threadID string, status ThreadStatus) error {
	var submitter, owner string
	var closed sql.NullTime
	var cycle int64
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at,done_cycle FROM factory_threads WHERE id=$1 FOR UPDATE`, threadID).Scan(&submitter, &owner, &closed, &cycle); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return errors.New("read PostgreSQL Thread notification owner")
	}
	if closed.Valid {
		return nil
	}
	holders, err := s.noticeReaders(ctx, tx, threadID, threadHolders(submitter, owner), true)
	if err != nil {
		return errors.New("read who may open the PostgreSQL Thread")
	}
	for _, holder := range holders {
		cycle++
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_notifications(thread_id,done_cycle,owner,status) VALUES($1,$2,$3,$4)`, threadID, cycle, holder, string(status)); err != nil {
			return errors.New("persist PostgreSQL Thread notification")
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET done_cycle=$2 WHERE id=$1`, threadID, cycle); err != nil {
		return errors.New("advance PostgreSQL Thread Done cycle")
	}
	return nil
}

// postgresThreadStatusSQL derives a Thread status with the precedence of
// ThreadSnapshot.threadStatus. $1 is the Thread ID. A running Job with no live Worker
// lease is interrupted, as in recoveryNeededWithQuery: an interrupted latest Job
// needs attention, and an interrupted earlier Job is ignored, so the status
// follows the attempt the owner started after it.
const postgresThreadStatusSQL = `SELECT CASE
		WHEN personal_step OR NOT EXISTS(SELECT 1 FROM factory_thread_jobs WHERE thread_id=$1) THEN 'todo'
 WHEN gate.state IN ('waiting','offline') THEN 'in_progress'
 WHEN gate.state IN ('failed','stale','stopped') THEN 'needs_answer'
 WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=$1 AND m.position=(SELECT MAX(position) FROM factory_thread_jobs WHERE thread_id=$1) AND j.status='running' AND NOT EXISTS(SELECT 1 FROM factory_rest_worker_ownership o WHERE o.job_id=j.id AND o.lease_until>clock_timestamp())) THEN 'need_attention'
		WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=$1 AND (j.status='queued' OR (j.status='running' AND EXISTS(SELECT 1 FROM factory_rest_worker_ownership o WHERE o.job_id=j.id AND o.lease_until>clock_timestamp())))) THEN 'in_progress'
		WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=$1 AND j.status NOT IN ('queued','running','succeeded','failed','canceled')) THEN 'need_attention'
		WHEN EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id JOIN factory_job_verification_evidence e ON e.job_id=j.id WHERE m.thread_id=$1 AND m.position=(SELECT MAX(position) FROM factory_thread_jobs WHERE thread_id=$1) AND j.status='succeeded' AND (e.evidence_json::jsonb #>> '{awaiting_answer,question}') IS NOT NULL) THEN 'needs_answer'
		ELSE 'done' END FROM factory_threads LEFT JOIN LATERAL (
 SELECT s.github_checks->>'state' AS state FROM factory_thread_jobs m LEFT JOIN factory_ticket_steps s ON s.job_id=m.job_id WHERE m.thread_id=$1 ORDER BY m.position DESC LIMIT 1
 ) gate ON completed_at IS NULL WHERE id=$1`

func postgresThreadStatus(ctx context.Context, tx *sql.Tx, threadID string) (ThreadStatus, error) {
	var status string
	if err := tx.QueryRowContext(ctx, postgresThreadStatusSQL, threadID).Scan(&status); err != nil {
		return "", err
	}
	return ThreadStatus(status), nil
}

// postgresThreadDoneTransition returns the Thread of jobID, locked for the
// transaction, and its status before the caller changes the Job.
func postgresThreadDoneTransition(ctx context.Context, tx *sql.Tx, jobID string) (string, ThreadStatus, error) {
	var threadID string
	err := tx.QueryRowContext(ctx, `SELECT thread_id FROM factory_thread_jobs WHERE job_id=$1`, jobID).Scan(&threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", errors.New("read PostgreSQL Thread membership for completion")
	}
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM factory_threads WHERE id=$1 FOR UPDATE`, threadID).Scan(&locked); err != nil {
		return "", "", errors.New("lock PostgreSQL Thread completion")
	}
	before, err := postgresThreadStatus(ctx, tx, threadID)
	if err != nil {
		return "", "", errors.New("read prior PostgreSQL Thread status")
	}
	return threadID, before, nil
}

// recordPostgresDoneTransition notifies the owner when the Thread enters a
// notifiable status it did not have before the Job changed. A finished agent
// reply, which is not a Thread member, notifies its asker instead.
func (s *PostgresStore) recordPostgresDoneTransition(ctx context.Context, tx *sql.Tx, jobID, threadID string, before ThreadStatus) error {
	if threadID == "" {
		if err := s.notifyReplyTx(ctx, tx, jobID, true); err != nil {
			return errors.New("persist PostgreSQL agent reply notification")
		}
		return nil
	}
	if err := startStoppedTx(ctx, tx, s, s.config, threadID, jobID); err != nil {
		return err
	}
	after, err := postgresThreadStatus(ctx, tx, threadID)
	if err != nil {
		return errors.New("read updated PostgreSQL Thread status")
	}
	if after == before || !threadNotifies(after) {
		return nil
	}
	return s.insertThreadNotification(ctx, tx, threadID, after)
}
