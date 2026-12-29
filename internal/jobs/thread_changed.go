package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"
)

// What Changer.ID names. An empty kind means Factory does not know who made the change.
const (
	ChangerPerson = "person"
	ChangerAgent  = "agent"
	// ChangerVia is the shown name of an agent that acted for a person, as Thread.Via is.
	ChangerVia = "via"
)

// Changer is who made the last change of a Thread. It is for people who hold the Thread: it can name an agent or a
// person that a redacted Thread does not show.
type Changer struct{ Kind, ID string }

func personOrVia(person, via string) Changer {
	if via != "" {
		return Changer{ChangerVia, via}
	}
	return Changer{ChangerPerson, person}
}

type threadChange struct {
	at time.Time
	by Changer
}

func (c *threadChange) note(at time.Time, by Changer) {
	// Within one microsecond, later evidence wins: criterion, field, comment, reply, then runs in order.
	// So a run wins over a field of the same microsecond, even when the field was written last.
	at = at.Truncate(time.Microsecond)
	if !at.IsZero() && !at.Before(c.at) {
		c.at, c.by = at, by
	}
}

func (c *threadChange) noteCriterion(line Criterion) {
	by := Changer{}
	switch {
	case line.Checked && line.CheckedAt.Equal(line.updatedAt):
		by = Changer{line.CheckedByKind, line.CheckedBy}
	case line.createdAt.Equal(line.updatedAt):
		by = Changer{line.createdByKind, line.createdBy}
	}
	c.note(line.updatedAt, by)
}

// noteThread counts what the Thread and its runs say themselves. A run counts when it starts, stops or ends; its
// progress, heartbeats and log lines do not change the ticket. The run of a comment came with that comment.
func (c *threadChange) noteThread(t Thread, jobs []Snapshot, commentJob string) {
	base := threadChange{}
	base.note(t.CreatedAt, Changer{})
	if t.OwnerChangedAt != nil {
		base.note(*t.OwnerChangedAt, Changer{})
	}
	if t.StartedAt != nil {
		base.note(*t.StartedAt, Changer{})
	}
	if t.CompletedAt != nil {
		by := Changer{}
		if t.CompletedBy != "" {
			by = Changer{ChangerPerson, t.CompletedBy}
		}
		base.note(*t.CompletedAt, by)
	}
	if base.at.After(c.at) {
		*c = base
	}
	for _, job := range jobs {
		if job.Status == StatusQueued && job.ID == commentJob {
			continue
		}
		by := Changer{}
		if agent := cmp.Or(job.ClaimedAgent, job.Request.Agent); job.Status == StatusSucceeded && agent != "" {
			by = Changer{ChangerAgent, agent}
		}
		if job.Status == StatusQueued && !job.statusAt().Truncate(time.Microsecond).After(c.at) {
			continue
		}
		c.note(job.statusAt(), by)
	}
}

// statusAt is when the run got its status. A run from before that was stored has the time of its last write when it
// ended, and its creation time when it had not.
func (s Snapshot) statusAt() time.Time {
	if !s.statusChangedAt.IsZero() {
		return s.statusChangedAt
	}
	if s.Status.Terminal() {
		return s.UpdatedAt
	}
	return s.CreatedAt
}

func (c threadChange) apply(t *Thread) {
	t.UpdatedAt, t.UpdatedBy = c.at.UTC(), c.by
}

// microsColumn reads UTC microseconds, or NULL as the zero time.
type microsColumn struct{ dest *time.Time }

func (c microsColumn) Scan(value any) error {
	var stamp sql.NullInt64
	if err := stamp.Scan(value); err != nil {
		return err
	}
	*c.dest = time.Time{}
	if stamp.Valid {
		*c.dest = time.UnixMicro(stamp.Int64).UTC()
	}
	return nil
}

// markThreadChanged records who changed a field of a Thread. Call it only when the field got another value.
func markThreadChanged(ctx context.Context, tx *sql.Tx, id string, by Changer) error {
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET changed_at=$1,changed_by=$2,changed_by_kind=$3 WHERE id=$4`, time.Now().UTC().UnixMicro(), by.ID, by.Kind, id); err != nil {
		return errors.New("persist Thread change")
	}
	return nil
}

// markGoalChanged comes before the write, so it can see which goal the Thread has now.
func markGoalChanged(ctx context.Context, tx *sql.Tx, id, goal, actor string) error {
	var current string
	if err := tx.QueryRowContext(ctx, `SELECT goal_id FROM factory_goal_threads WHERE thread_id=$1`, id).Scan(&current); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read request goal")
	}
	if current == goal {
		return nil
	}
	return markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actor})
}

// mark is markThreadChanged of the memory store.
func (t *threadRecord) mark(by Changer) {
	t.changed.note(time.Now().UTC(), by)
}

// Index comments and replies once for the requested set, not once per ticket.
func (m *LocalManager) threadChangesLocked(records []*threadRecord) map[string]*threadRow {
	changes := make(map[string]*threadRow, len(records))
	for _, record := range records {
		row := &threadRow{}
		for _, line := range record.criteria {
			row.change.noteCriterion(line)
		}
		row.change.note(record.changed.at, record.changed.by)
		changes[record.id] = row
	}
	for _, comment := range m.comments {
		row := changes[comment.threadID]
		if row == nil {
			continue
		}
		e := comment.entry
		by := Changer{e.AuthorKind, e.Author}
		if e.AuthorKind == ChangerPerson {
			by = personOrVia(e.Author, e.Via)
		}
		row.change.note(e.CreatedAt, by)
		row.commentJob = e.JobID
	}
	for id, reply := range m.replies {
		row := changes[reply.ThreadID]
		if row == nil {
			continue
		}
		if entry := m.jobs[id]; entry != nil && entry.snapshot.Status == StatusSucceeded {
			row.change.note(entry.snapshot.statusAt(), Changer{ChangerAgent, reply.Agent})
		}
	}
	return changes
}
