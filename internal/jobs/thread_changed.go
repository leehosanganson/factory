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
	if at.After(c.at) || at.Equal(c.at) && c.by.Kind == "" {
		c.at, c.by = at, by
	}
}

func (c *threadChange) noteMicros(at int64, by Changer) {
	if at > 0 {
		c.note(time.UnixMicro(at).UTC(), by)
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
	c.note(t.CreatedAt, Changer{})
	if t.OwnerChangedAt != nil {
		c.note(*t.OwnerChangedAt, Changer{})
	}
	if t.StartedAt != nil {
		c.note(*t.StartedAt, Changer{})
	}
	if t.CompletedAt != nil {
		by := Changer{}
		if t.CompletedBy != "" {
			by = Changer{ChangerPerson, t.CompletedBy}
		}
		c.note(*t.CompletedAt, by)
	}
	for _, job := range jobs {
		if job.Status == StatusQueued && job.ID == commentJob {
			continue
		}
		by := Changer{}
		if agent := cmp.Or(job.ClaimedAgent, job.Request.Agent); job.Status == StatusSucceeded && agent != "" {
			by = Changer{ChangerAgent, agent}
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

// lastThreadChange sets when the Thread last changed and who did it: a comment, an answer of a mentioned agent, a
// criterion, a field, or a run that starts, stops or ends. Its place on the board does not count, because placing one
// ticket can move others, and neither does reading.
func lastThreadChange(ctx context.Context, tx *sql.Tx, thread *Thread, jobs []Snapshot) error {
	failed := errors.New("read last Thread change")
	var c threadChange
	var at int64
	var by Changer
	if err := tx.QueryRowContext(ctx, `SELECT changed_at,changed_by,changed_by_kind FROM factory_threads WHERE id=$1`, thread.ID).Scan(&at, &by.ID, &by.Kind); err != nil {
		return failed
	}
	c.noteMicros(at, by)

	var written, author, kind, via, job string
	err := tx.QueryRowContext(ctx, `SELECT created_at,author,author_kind,via,COALESCE(job_id,'') FROM factory_thread_entries WHERE thread_id=$1 ORDER BY seq DESC LIMIT 1`, thread.ID).Scan(&written, &author, &kind, &via, &job)
	if err == nil {
		stamp, parseErr := time.Parse(time.RFC3339Nano, written)
		if parseErr != nil {
			return failed
		}
		by := Changer{kind, author}
		if kind == ChangerPerson {
			by = personOrVia(author, via)
		}
		c.note(stamp, by)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return failed
	}

	var line Criterion
	err = tx.QueryRowContext(ctx, `SELECT checked,COALESCE(checked_by,''),COALESCE(checked_by_kind,''),checked_at,created_by,created_by_kind,created_at,updated_at FROM factory_thread_criteria WHERE thread_id=$1 ORDER BY updated_at DESC,position LIMIT 1`, thread.ID).
		Scan(&line.Checked, &line.CheckedBy, &line.CheckedByKind, microsColumn{&line.CheckedAt}, &line.createdBy, &line.createdByKind, microsColumn{&line.createdAt}, microsColumn{&line.updatedAt})
	if err == nil {
		c.noteCriterion(line)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return failed
	}

	var agent string
	err = tx.QueryRowContext(ctx, `SELECT r.agent,j.status_changed_at FROM factory_agent_replies r JOIN factory_jobs j ON j.id=r.job_id WHERE r.thread_id=$1 AND j.status='succeeded' AND j.status_changed_at IS NOT NULL ORDER BY j.status_changed_at DESC LIMIT 1`, thread.ID).Scan(&agent, &at)
	if err == nil {
		c.noteMicros(at, Changer{ChangerAgent, agent})
	} else if !errors.Is(err, sql.ErrNoRows) {
		return failed
	}
	c.noteThread(*thread, jobs, job)
	c.apply(thread)
	return nil
}

// mark is markThreadChanged of the memory store.
func (t *threadRecord) mark(by Changer) {
	t.changed.note(time.Now().UTC(), by)
}

func (m *LocalManager) lastThreadChangeLocked(record *threadRecord, thread *Thread, jobs []Snapshot) {
	c := record.changed
	job := ""
	for _, comment := range m.comments {
		if comment.threadID != record.id {
			continue
		}
		e := comment.entry
		by := Changer{e.AuthorKind, e.Author}
		if e.AuthorKind == ChangerPerson {
			by = personOrVia(e.Author, e.Via)
		}
		c.note(e.CreatedAt, by)
		job = e.JobID
	}
	for _, line := range record.criteria {
		c.noteCriterion(line)
	}
	for id, reply := range m.replies {
		if entry := m.jobs[id]; reply.ThreadID == record.id && entry != nil && entry.snapshot.Status == StatusSucceeded {
			c.note(entry.snapshot.statusAt(), Changer{ChangerAgent, reply.Agent})
		}
	}
	c.noteThread(*thread, jobs, job)
	c.apply(thread)
}
