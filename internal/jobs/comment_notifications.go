package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

const NotificationComment = "comment"

func commentRecipients(thread Thread, entry ThreadEntry) []string {
	author := entry.Author
	var recipients []string
	if thread.Submitter != author {
		recipients = append(recipients, thread.Submitter)
	}
	// Owner is a person ID; a ticket's agent is a separate field.
	if thread.Owner != "" && thread.Owner != author && thread.Owner != thread.Submitter {
		recipients = append(recipients, thread.Owner)
	}
	for _, m := range entry.Mentions {
		if m.Kind == "person" && m.ID != author && !slices.Contains(recipients, m.ID) {
			recipients = append(recipients, m.ID)
		}
	}
	return recipients
}

// Replace the grouped row with a fresh inbox cursor so it moves to the top
// and becomes unread. Remember its first cursor to avoid repeat alerts.
func commentNotice(id string, now time.Time, prior ThreadNotification) ThreadNotification {
	n := ThreadNotification{ThreadID: id, Status: NotificationComment, CreatedAt: now, Count: 1}
	if prior.ID != 0 && now.Sub(prior.CreatedAt) < 5*time.Minute {
		n.Count += prior.Count
		n.FirstID = prior.FirstID
		if n.FirstID == 0 {
			n.FirstID = prior.ID
		}
	}
	return n
}

func (m *LocalManager) notifyCommentLocked(thread Thread, entry ThreadEntry) {
	for _, owner := range commentRecipients(thread, entry) {
		var prior ThreadNotification
		i := len(m.notifications) - 1
		for ; i >= 0; i-- {
			item := m.notifications[i]
			if item.owner == owner && item.ThreadID == thread.ID && item.Status == NotificationComment {
				prior = item.ThreadNotification
				break
			}
		}
		n := commentNotice(thread.ID, entry.CreatedAt, prior)
		if n.FirstID != 0 {
			m.notifications = slices.Delete(m.notifications, i, i+1)
		}
		m.appendNotificationLocked(owner, n)
	}
}

// insertComment already holds the Thread's write lock for this transaction.
func notifyCommentTx(ctx context.Context, tx *sql.Tx, thread Thread, entry ThreadEntry, postgres bool) error {
	recipients := commentRecipients(thread, entry)
	if len(recipients) == 0 {
		return nil
	}
	for _, owner := range recipients {
		var prior ThreadNotification
		var stamp string
		err := tx.QueryRowContext(ctx, `SELECT id,count,first_id,created_at FROM factory_thread_notifications WHERE thread_id=$1 AND owner=$2 AND status='comment' ORDER BY id DESC LIMIT 1`, thread.ID, owner).Scan(&prior.ID, &prior.Count, &prior.FirstID, &stamp)
		if err == nil {
			prior.CreatedAt, err = time.Parse(time.RFC3339Nano, stamp)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		n := commentNotice(thread.ID, entry.CreatedAt, prior)
		if n.FirstID != 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_notifications WHERE id=$1`, prior.ID); err != nil {
				return err
			}
		}
		var created any = entry.CreatedAt.Format(time.RFC3339Nano)
		if postgres {
			created = entry.CreatedAt
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_notifications(thread_id,owner,status,count,first_id,created_at) VALUES($1,$2,'comment',$3,$4,$5)`, thread.ID, owner, n.Count, n.FirstID, created); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_notifications WHERE id NOT IN (SELECT id FROM factory_thread_notifications ORDER BY id DESC LIMIT $1)`, maxRecordsLimit)
	return err
}
