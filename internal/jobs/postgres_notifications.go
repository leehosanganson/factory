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

// PostgreSQL knows an interrupted run by its Worker lease, as in recoveryNeededWithQuery. An interrupted latest Job of a
// line of work needs attention, and an interrupted earlier Job is ignored, so the status follows the attempt the owner
// started after it.
var (
	postgresLineStatusSQL = lineStatusSQL{
		interrupted: `NOT EXISTS(SELECT 1 FROM factory_rest_worker_ownership o WHERE o.job_id=j.id AND o.lease_until>clock_timestamp())`,
		asked:       `CASE WHEN ` + taskQuestionSQL + ` IS NOT FALSE THEN e.evidence_json::jsonb #>> '{awaiting_answer,question}' END`,
		gate:        `CASE WHEN ticket.completed_at IS NULL THEN s.github_checks->>'state' END`,
		steps:       `LEFT JOIN factory_ticket_steps s ON s.job_id=m.job_id`,
		personal:    `ticket.personal_step`,
	}
	postgresThreadStatusSQL = postgresLineStatusSQL.threadStatusSQL()
	postgresMomentSQL       = postgresLineStatusSQL.momentSQL("$2")
)

// postgresLineMoment is the ticket as it is in this transaction, for one of its lines of work.
func postgresLineMoment(ctx context.Context, tx *sql.Tx, threadID, line string) (lineMoment, error) {
	moment := lineMoment{line: line}
	return moment, moment.scan(tx.QueryRowContext(ctx, postgresMomentSQL, threadID, line))
}

// postgresThreadDoneTransition returns the Thread of jobID, locked for the
// transaction, and its status before the caller changes the Job.
func postgresThreadDoneTransition(ctx context.Context, tx *sql.Tx, jobID string) (string, lineMoment, error) {
	var threadID, line string
	err := tx.QueryRowContext(ctx, `SELECT thread_id,line FROM factory_thread_jobs WHERE job_id=$1`, jobID).Scan(&threadID, &line)
	if errors.Is(err, sql.ErrNoRows) {
		return "", lineMoment{}, nil
	}
	if err != nil {
		return "", lineMoment{}, errors.New("read PostgreSQL Thread membership for completion")
	}
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM factory_threads WHERE id=$1 FOR UPDATE`, threadID).Scan(&locked); err != nil {
		return "", lineMoment{}, errors.New("lock PostgreSQL Thread completion")
	}
	before, err := postgresLineMoment(ctx, tx, threadID, line)
	if err != nil {
		return "", lineMoment{}, errors.New("read prior PostgreSQL Thread status")
	}
	return threadID, before, nil
}

// recordPostgresDoneTransition notifies the owner when the change of the
// Job is one to tell; see lineMoment.notice. A finished agent
// reply, which is not a Thread member, notifies its asker instead.
func (s *PostgresStore) recordPostgresDoneTransition(ctx context.Context, tx *sql.Tx, jobID, threadID string, before lineMoment) error {
	if threadID == "" {
		if err := s.notifyReplyTx(ctx, tx, jobID, true); err != nil {
			return errors.New("persist PostgreSQL agent reply notification")
		}
		return nil
	}
	if err := startStoppedTx(ctx, tx, s, s.config, threadID, jobID); err != nil {
		return err
	}
	after, err := postgresLineMoment(ctx, tx, threadID, before.line)
	if err != nil {
		return errors.New("read updated PostgreSQL Thread status")
	}
	status := before.notice(after)
	if status == "" {
		return nil
	}
	return s.insertThreadNotification(ctx, tx, threadID, status)
}
