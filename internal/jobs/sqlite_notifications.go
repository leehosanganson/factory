package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var _ NotificationStore = (*LocalManager)(nil)
var _ NotificationStore = (*SQLiteStore)(nil)

func (s *SQLiteStore) ListNotificationsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before int64, limit int) (NotificationPage, error) {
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
	query, args, err := notificationListQuery(sqliteProjectSQL, principalID, open, before, limit)
	if err != nil {
		return NotificationPage{}, err
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return NotificationPage{}, errors.New("read SQLite notification inbox")
	}
	defer rows.Close()
	page := NotificationPage{Notifications: make([]ThreadNotification, 0, limit)}
	for rows.Next() {
		var item ThreadNotification
		var created string
		if err := rows.Scan(&item.ID, &item.ThreadID, &item.Status, &item.Count, &item.FirstID, &created); err != nil {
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
		item.decode()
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

func (s *SQLiteStore) insertThreadNotification(ctx context.Context, tx *sql.Tx, threadID string, status ThreadStatus, now time.Time) error {
	var submitter, owner string
	var closed sql.NullString
	var cycle int64
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at,done_cycle FROM factory_threads WHERE id=?`, threadID).Scan(&submitter, &owner, &closed, &cycle); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return errors.New("read SQLite Thread notification owner")
	}
	if closed.Valid {
		return nil
	}
	holders, err := s.noticeReaders(ctx, tx, threadID, threadHolders(submitter, owner), false)
	if err != nil {
		return errors.New("read who may open the SQLite Thread")
	}
	for _, holder := range holders {
		cycle++
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_notifications(thread_id,done_cycle,owner,status,created_at) VALUES(?,?,?,?,?)`, threadID, cycle, holder, string(status), now.UTC().Format(time.RFC3339Nano)); err != nil {
			return errors.New("persist SQLite Thread notification")
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET done_cycle=? WHERE id=?`, cycle, threadID); err != nil {
		return errors.New("advance SQLite Thread Done cycle")
	}
	return nil
}

// SQLite knows an interrupted run by the JSON array of Job IDs the store found running when it opened, ?2; such a Job
// still running is interrupted. An interrupted latest Job of a line of work needs attention, and an interrupted earlier
// Job is ignored, so the status follows the attempt the owner started after it. Build and check steps are PostgreSQL only.
var (
	sqliteLineStatusSQL = lineStatusSQL{
		interrupted: `j.id IN (SELECT value FROM json_each(?2))`,
		asked:       `json_extract(e.evidence_json,'$.awaiting_answer.question')`,
		gate:        `NULL`,
		personal:    `false`,
	}
	sqliteThreadStatusSQL = strings.ReplaceAll(sqliteLineStatusSQL.threadStatusSQL(), "$1", "?1")
	sqliteMomentSQL       = strings.ReplaceAll(sqliteLineStatusSQL.momentSQL("?3"), "$1", "?1")
)

// sqliteLineMoment is the ticket as it is in this transaction, for one of its lines of work.
func (s *SQLiteStore) sqliteLineMoment(ctx context.Context, tx *sql.Tx, threadID, line string) (lineMoment, error) {
	moment := lineMoment{line: line}
	return moment, moment.scan(tx.QueryRowContext(ctx, sqliteMomentSQL, threadID, s.interruptedAtOpen, line))
}

// sqliteThreadDoneTransition returns the Thread of jobID and its status before
// the caller changes the Job. An empty thread ID means the Job is not in a Thread.
func (s *SQLiteStore) sqliteThreadDoneTransition(ctx context.Context, tx *sql.Tx, jobID string) (string, lineMoment, error) {
	var threadID, line string
	err := tx.QueryRowContext(ctx, `SELECT thread_id,line FROM factory_thread_jobs WHERE job_id=?`, jobID).Scan(&threadID, &line)
	if errors.Is(err, sql.ErrNoRows) {
		return "", lineMoment{}, nil
	}
	if err != nil {
		return "", lineMoment{}, errors.New("read SQLite Thread membership for completion")
	}
	before, err := s.sqliteLineMoment(ctx, tx, threadID, line)
	if err != nil {
		return "", lineMoment{}, errors.New("read prior SQLite Thread status")
	}
	return threadID, before, nil
}

// recordSQLiteDoneTransition notifies the owner when the change of the
// Job is one to tell; see lineMoment.notice. A finished agent
// reply, which is not a Thread member, notifies its asker instead.
func (s *SQLiteStore) recordSQLiteDoneTransition(ctx context.Context, tx *sql.Tx, jobID, threadID string, before lineMoment, now time.Time) error {
	if threadID == "" {
		if err := s.notifyReplyTx(ctx, tx, jobID, false); err != nil {
			return errors.New("persist SQLite agent reply notification")
		}
		return nil
	}
	if err := startStoppedTx(ctx, tx, s, s.config, threadID, jobID); err != nil {
		return err
	}
	after, err := s.sqliteLineMoment(ctx, tx, threadID, before.line)
	if err != nil {
		return errors.New("read updated SQLite Thread status")
	}
	status := before.notice(after)
	if status == "" {
		return nil
	}
	return s.insertThreadNotification(ctx, tx, threadID, status, now)
}
