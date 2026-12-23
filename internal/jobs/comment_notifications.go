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
		m.groupCommentNoticeLocked(owner, thread.ID, entry.CreatedAt)
	}
}

func (m *LocalManager) groupCommentNoticeLocked(owner, threadID string, at time.Time) {
	var prior ThreadNotification
	i := len(m.notifications) - 1
	for ; i >= 0; i-- {
		item := m.notifications[i]
		if item.owner == owner && item.ThreadID == threadID && item.Status == NotificationComment {
			prior = item.ThreadNotification
			break
		}
	}
	n := commentNotice(threadID, at, prior)
	if n.FirstID != 0 {
		m.notifications = slices.Delete(m.notifications, i, i+1)
	}
	m.appendNotificationLocked(owner, n)
}

// The asker hears when an agent reply finishes, grouped with comment notices.
// A reply's asker is the person who wrote the trigger comment, never the agent.
func (m *LocalManager) notifyReplyLocked(jobID string, at time.Time) {
	if ref, ok := m.replies[jobID]; ok && m.threads[ref.ThreadID] != nil {
		m.groupCommentNoticeLocked(ref.RequestedBy, ref.ThreadID, at)
	}
}

// noticeReaders returns those of people who may open the Thread at this moment: its own project and those of all its
// Jobs. Nobody else is told about it.
func (p *projectAdmin) noticeReaders(ctx context.Context, tx *sql.Tx, threadID string, people []string, postgres bool) ([]string, error) {
	if len(people) == 0 {
		return nil, nil
	}
	rule, err := p.readProjectRule(ctx, tx)
	if err != nil {
		return nil, err
	}
	// A separate Worker process does not know the admin. It keeps every notice, and reading or sending one asks again.
	if rule.access.AllOpen || rule.isAdmin == nil {
		return people, nil
	}
	project := sqliteProjectSQL
	if postgres {
		project = postgresProjectSQL
	}
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(repository,'') FROM factory_threads WHERE id=$1
		UNION SELECT COALESCE(`+project.runProject("j")+`,'') FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=$1`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var aliases []string
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			return nil, err
		}
		aliases = append(aliases, alias)
	}
	return slices.DeleteFunc(people, func(person string) bool { return !rule.mayOpen(person, aliases...) }), rows.Err()
}

// insertComment already holds the Thread's write lock for this transaction.
func (p *projectAdmin) notifyCommentTx(ctx context.Context, tx *sql.Tx, thread Thread, entry ThreadEntry, postgres bool) error {
	recipients, err := p.noticeReaders(ctx, tx, thread.ID, commentRecipients(thread, entry), postgres)
	if err != nil {
		return err
	}
	for _, owner := range recipients {
		if err := groupCommentNoticeTx(ctx, tx, owner, thread.ID, entry.CreatedAt, postgres); err != nil {
			return err
		}
	}
	return nil
}

// notifyReplyTx runs after a Job's terminal update and ignores other Jobs.
func (p *projectAdmin) notifyReplyTx(ctx context.Context, tx *sql.Tx, jobID string, postgres bool) error {
	var threadID, owner, stamp string
	err := tx.QueryRowContext(ctx, `SELECT r.thread_id,r.requested_by,j.updated_at FROM factory_agent_replies r JOIN factory_jobs j ON j.id=r.job_id WHERE r.job_id=$1 AND j.status IN ('succeeded','failed','canceled')`, jobID).Scan(&threadID, &owner, &stamp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return err
	}
	// Take the same Thread lock as a comment so the two cannot split a group.
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_at=completed_at WHERE id=$1`, threadID); err != nil {
		return err
	}
	asker, err := p.noticeReaders(ctx, tx, threadID, []string{owner}, postgres)
	if err != nil || len(asker) == 0 {
		return err
	}
	return groupCommentNoticeTx(ctx, tx, owner, threadID, at, postgres)
}

func groupCommentNoticeTx(ctx context.Context, tx *sql.Tx, owner, threadID string, at time.Time, postgres bool) error {
	var prior ThreadNotification
	var stamp string
	err := tx.QueryRowContext(ctx, `SELECT id,count,first_id,created_at FROM factory_thread_notifications WHERE thread_id=$1 AND owner=$2 AND status='comment' AND first_id>=0 ORDER BY id DESC LIMIT 1`, threadID, owner).Scan(&prior.ID, &prior.Count, &prior.FirstID, &stamp)
	if err == nil {
		prior.CreatedAt, err = time.Parse(time.RFC3339Nano, stamp)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	n := commentNotice(threadID, at, prior)
	if n.FirstID != 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_notifications WHERE id=$1`, prior.ID); err != nil {
			return err
		}
	}
	var created any = at.Format(time.RFC3339Nano)
	if postgres {
		created = at
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_thread_notifications(thread_id,owner,status,count,first_id,created_at) VALUES($1,$2,'comment',$3,$4,$5)`, threadID, owner, n.Count, n.FirstID, created)
	return err
}
