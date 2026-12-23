package restjobs

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

// NotificationAssigned tells a person that a Thread was assigned to them.
const NotificationAssigned = "assigned"

// assignedMarker is the first_id of an assignment notice. The table accepts only the older statuses, so the
// row is stored as a comment notice with a cursor no real group can have, and decode gives it its own status.
const assignedMarker = -1

func (n *ThreadNotification) decode() {
	if n.Status == NotificationComment && n.FirstID == assignedMarker {
		n.Status, n.Count, n.FirstID = NotificationAssigned, 0, 0
	}
	n.NeedsAnswer = n.Status == ThreadStatusNeedsAnswer
}

// notifyAssignedLocked replaces the Thread's assignment notice with one for its new owner. Nobody is told
// about a Thread they took or cleared themselves.
func (m *LocalManager) notifyAssignedLocked(threadID, actorID, owner string, now time.Time) {
	m.notifications = slices.DeleteFunc(m.notifications, func(item memoryNotification) bool {
		return item.ThreadID == threadID && item.Status == NotificationAssigned
	})
	if owner != "" && owner != actorID {
		m.appendNotificationLocked(owner, ThreadNotification{ThreadID: threadID, Status: NotificationAssigned, CreatedAt: now})
	}
}

// notifyAssignedTx is notifyAssignedLocked for a caller that holds the Thread's write lock.
func (p *projectAdmin) notifyAssignedTx(ctx context.Context, tx *sql.Tx, threadID, actorID, owner string, postgres bool) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_notifications WHERE thread_id=$1 AND first_id=$2`, threadID, assignedMarker); err != nil {
		return err
	}
	if owner == "" || owner == actorID {
		return nil
	}
	told, err := p.noticeReaders(ctx, tx, threadID, []string{owner}, postgres)
	if err != nil || len(told) == 0 {
		return err
	}
	now := time.Now().UTC()
	var created any = now.Format(time.RFC3339Nano)
	if postgres {
		created = now
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_notifications(thread_id,owner,status,count,first_id,created_at) VALUES($1,$2,'comment',1,$3,$4)`, threadID, owner, assignedMarker, created); err != nil {
		return err
	}
	return nil
}
