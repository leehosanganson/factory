package restjobs

import (
	"context"
	"fmt"
	"sort"
	"time"
)

const (
	DefaultNotificationListLimit = 50
	MaxNotificationListLimit     = 100
)

// ThreadNotification never carries a task, question, title or comment body.
// Status identifies the notice, not necessarily the Thread's current state.
type ThreadNotification struct {
	ID          int64        `json:"id"`
	ThreadID    string       `json:"thread_id"`
	Status      ThreadStatus `json:"status"`
	NeedsAnswer bool         `json:"needs_answer,omitempty"`
	Count       int          `json:"count,omitempty"`
	FirstID     int64        `json:"-"` // Original cursor of a grouped notice for push and phone delivery.
	CreatedAt   time.Time    `json:"created_at"`
}

// PendingAfter reports whether a subscription has not yet seen this group.
func (n ThreadNotification) PendingAfter(after int64) bool {
	return n.ID > after && (n.FirstID == 0 || n.FirstID > after)
}

// threadNotifies reports whether a Thread status starts a notification.
func threadNotifies(status ThreadStatus) bool {
	return status == ThreadStatusDone || status == ThreadStatusNeedsAnswer
}

// notificationFor builds the inbox entry for a notifiable Thread status.
func notificationFor(threadID string, status ThreadStatus, now time.Time) ThreadNotification {
	return ThreadNotification{ThreadID: threadID, Status: status, NeedsAnswer: status == ThreadStatusNeedsAnswer, CreatedAt: now}
}

// NotificationPage is ordered newest-first. NextCursor is supplied as the
// before query parameter for the next page when HasMore is true.
type NotificationPage struct {
	Notifications []ThreadNotification `json:"notifications"`
	HasMore       bool                 `json:"has_more"`
	NextCursor    int64                `json:"next_cursor,omitempty"`
}

// NotificationStore exposes only the authenticated principal's bounded inbox. A notice about a Thread that is not in
// open is left out before the page is cut, so it changes neither HasMore nor the cursor. It stays stored.
type NotificationStore interface {
	ListNotificationsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before int64, limit int) (NotificationPage, error)
}

type memoryNotification struct {
	owner string
	ThreadNotification
}

func validateNotificationPage(ctx context.Context, before int64, limit int) error {
	if ctx == nil || before < 0 || limit < 1 || limit > MaxNotificationListLimit {
		return ErrInvalidInput
	}
	return ctx.Err()
}

// notificationListQuery is one page of an inbox. SQLite numbers $n by first appearance, so args follow the query.
func notificationListQuery(project projectSQL, principalID string, open OpenProjects, before int64, limit int) (string, []any, error) {
	args := []any{principalID, before, limit + 1}
	threadOpen := ""
	if !open.All {
		param, err := open.param()
		if err != nil {
			return "", nil, err
		}
		args = []any{principalID, before, param, limit + 1}
		threadOpen = ` AND EXISTS (SELECT 1 FROM factory_threads t WHERE t.id=n.thread_id AND ` + project.threadOpen("$3") + `)`
	}
	return `SELECT id,thread_id,status,count,first_id,created_at FROM factory_thread_notifications n WHERE owner=$1 AND ($2=0 OR id<$2)` +
		threadOpen + fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args)), args, nil
}

func (m *LocalManager) ListNotificationsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before int64, limit int) (NotificationPage, error) {
	if ctx == nil {
		return NotificationPage{}, ErrInvalidInput
	}
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return NotificationPage{}, ErrInvalidInput
	}
	if err := validateNotificationPage(ctx, before, limit); err != nil {
		return NotificationPage{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return NotificationPage{}, err
	}
	items := make([]memoryNotification, 0, limit+1)
	for _, item := range m.notifications {
		if item.owner != principalID || (before != 0 && item.ID >= before) {
			continue
		}
		if thread := m.threads[item.ThreadID]; !open.All && (thread == nil || !m.threadOpenLocked(thread, open)) {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	page := NotificationPage{Notifications: make([]ThreadNotification, 0, limit), HasMore: len(items) > limit}
	if page.HasMore {
		items = items[:limit]
	}
	for _, item := range items {
		page.Notifications = append(page.Notifications, item.ThreadNotification)
	}
	if page.HasMore && len(items) > 0 {
		page.NextCursor = items[len(items)-1].ID
	}
	return page, nil
}

// threadHolders is everyone who holds a Thread; see HoldsThread.
func threadHolders(submitter, owner string) []string {
	if owner == "" || owner == submitter {
		return []string{submitter}
	}
	return []string{submitter, owner}
}

func (m *LocalManager) addThreadNotificationLocked(thread *threadRecord, status ThreadStatus, now time.Time) {
	if thread == nil || thread.completedAt != nil {
		return
	}
	for _, holder := range threadHolders(thread.submitter, thread.owner) {
		thread.doneCycle++
		m.appendNotificationLocked(holder, notificationFor(thread.id, status, now))
	}
}

func (m *LocalManager) appendNotificationLocked(owner string, notice ThreadNotification) {
	m.nextNotificationID++
	notice.ID = m.nextNotificationID
	m.notifications = append(m.notifications, memoryNotification{
		owner: owner, ThreadNotification: notice,
	})
	if len(m.notifications) > m.config.MaxRecords {
		copy(m.notifications, m.notifications[len(m.notifications)-m.config.MaxRecords:])
		m.notifications = m.notifications[:m.config.MaxRecords]
	}
}

func (m *LocalManager) finishThreadTransitionLocked(entry *job, status Status, now time.Time) {
	m.settleSendingLocked(entry.snapshot.ID)
	thread := m.threads[entry.threadID]
	line := entry.snapshot.Line
	var prior lineMoment
	if thread != nil {
		prior = m.threadSnapshotLocked(thread).moment(line)
	}
	entry.snapshot.Status = status
	entry.snapshot.CancellationRequested = false
	entry.snapshot.UpdatedAt = now
	entry.snapshot.statusChangedAt = now
	m.touchJobLocked(entry)
	m.notifyReplyLocked(entry.snapshot.ID, now)
	if thread == nil {
		return
	}
	m.startStoppedLocked(thread, entry.snapshot.ID)
	if thread.completedAt != nil {
		return
	}
	if status := prior.notice(m.threadSnapshotLocked(thread).moment(line)); status != "" {
		m.addThreadNotificationLocked(thread, status, now)
	}
}
