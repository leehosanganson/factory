package restjobs

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// ThreadChangeStore reports which Threads change, for the board event stream. A change is a new Thread, or a
// change to a field, the order, a comment, a reply, the Goal, or the state or recorded result of a Job.
// Changes made by any process that uses the same database are reported.
type ThreadChangeStore interface {
	// WatchThreadChanges calls ready once when it will see every later change, then report with the IDs
	// of the Threads that changed. It keeps no record of earlier changes. It returns when ctx ends, when
	// report fails, or when the store can no longer watch.
	WatchThreadChanges(ctx context.Context, ready func(), report func(ids []string) error) error
	// ThreadReaders returns what decides who may read each Thread. Missing Threads are left out.
	ThreadReaders(ctx context.Context, ids []string) (map[string]ThreadReaders, error)
}

// ThreadReaders holds the parts of a Thread that decide who may read it.
type ThreadReaders struct {
	Submitter  string
	Owner      string
	Repository string
	// JobRepositories are the projects of its Jobs, in order. A follow-up may name another project.
	JobRepositories []string
}

var (
	_ ThreadChangeStore = (*LocalManager)(nil)
	_ ThreadChangeStore = (*SQLiteStore)(nil)
	_ ThreadChangeStore = (*PostgresStore)(nil)
)

// threadWatcher collects the changed Threads one memory watch has not reported yet. The manager's lock guards ids.
type threadWatcher struct {
	ids    map[string]struct{}
	signal chan struct{}
}

func (m *LocalManager) touchThreadLocked(id string) {
	for watcher := range m.threadWatchers {
		watcher.ids[id] = struct{}{}
		select {
		case watcher.signal <- struct{}{}:
		default:
		}
	}
}

// touchJobLocked reports the Thread a Job belongs to, as a member or as an agent reply.
func (m *LocalManager) touchJobLocked(entry *job) {
	if entry.threadID != "" {
		m.touchThreadLocked(entry.threadID)
	} else if reply, ok := m.replies[entry.snapshot.ID]; ok {
		m.touchThreadLocked(reply.ThreadID)
	}
}

func (m *LocalManager) WatchThreadChanges(ctx context.Context, ready func(), report func(ids []string) error) error {
	watcher := &threadWatcher{ids: map[string]struct{}{}, signal: make(chan struct{}, 1)}
	m.mu.Lock()
	if m.threadWatchers == nil {
		m.threadWatchers = map[*threadWatcher]struct{}{}
	}
	m.threadWatchers[watcher] = struct{}{}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.threadWatchers, watcher)
		m.mu.Unlock()
	}()
	ready()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-watcher.signal:
		}
		m.mu.Lock()
		ids := make([]string, 0, len(watcher.ids))
		for id := range watcher.ids {
			ids = append(ids, id)
		}
		clear(watcher.ids)
		m.mu.Unlock()
		if err := report(ids); err != nil {
			return err
		}
	}
}

func (m *LocalManager) ThreadReaders(ctx context.Context, ids []string) (map[string]ThreadReaders, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	readers := make(map[string]ThreadReaders, len(ids))
	for _, id := range ids {
		if thread := m.threads[id]; thread != nil {
			if _, repository, ok := m.threadOrderLocked(thread); ok {
				reader := ThreadReaders{Submitter: thread.submitter, Owner: thread.owner, Repository: repository}
				for _, jobID := range thread.jobIDs {
					if entry := m.jobs[jobID]; entry != nil {
						reader.JobRepositories = append(reader.JobRepositories, entry.snapshot.Request.Repository)
					}
				}
				readers[id] = reader
			}
		}
	}
	return readers, ctx.Err()
}

// threadChangePoll is how often one process reads the SQLite change table while anyone watches. SQLite has
// no way to tell another process about a write, and the read is one lookup by primary key.
const threadChangePoll = time.Second

// watchStopped names the end of the watch itself when that is what broke off a read or a connection.
func watchStopped(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (s *SQLiteStore) WatchThreadChanges(ctx context.Context, ready func(), report func(ids []string) error) (err error) {
	defer func() { err = watchStopped(ctx, err) }()
	if err := s.checkOpen(); err != nil {
		return err
	}
	var seen int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM factory_thread_changes`).Scan(&seen); err != nil {
		return errors.New("read SQLite Thread changes")
	}
	ready()
	ticker := time.NewTicker(threadChangePoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		ids, last, err := s.threadChangesAfter(ctx, seen)
		if err != nil {
			return err
		}
		seen = last
		if len(ids) == 0 {
			continue
		}
		if err := report(ids); err != nil {
			return err
		}
	}
}

func (s *SQLiteStore) threadChangesAfter(ctx context.Context, seen int64) ([]string, int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq,thread_id FROM factory_thread_changes WHERE seq>? ORDER BY seq`, seen)
	if err != nil {
		return nil, 0, errors.New("read SQLite Thread changes")
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&seen, &id); err != nil {
			return nil, 0, errors.New("read SQLite Thread changes")
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		return nil, 0, errors.New("read SQLite Thread changes")
	}
	return ids, seen, nil
}

func (s *SQLiteStore) ThreadReaders(ctx context.Context, ids []string) (map[string]ThreadReaders, error) {
	return threadReaders(ctx, s.db, sqliteProjectSQL, ids)
}

const (
	// postgresListenCheck is how long the listening connection stays quiet before it is tested.
	postgresListenCheck = 15 * time.Second
	// postgresListenGather is how long one report waits for the rest of a burst, such as a respaced board.
	postgresListenGather = 50 * time.Millisecond
	maxThreadChangeBatch = 1000
)

// WatchThreadChanges listens on one connection taken from the pool for as long as it runs. The triggers of
// migration 0041 notify on commit. LISTEN needs a session, so a proxy that pools per transaction in front of
// PostgreSQL does not carry it.
func (s *PostgresStore) WatchThreadChanges(ctx context.Context, ready func(), report func(ids []string) error) (err error) {
	defer func() { err = watchStopped(ctx, err) }()
	if err := s.checkOpen(); err != nil {
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return errors.New("PostgreSQL job store unavailable")
	}
	defer conn.Close()
	watchErr := errors.New("PostgreSQL connection cannot listen")
	_ = conn.Raw(func(raw any) error {
		if raw, ok := raw.(*stdlib.Conn); ok {
			watchErr = listenThreadChanges(ctx, raw, ready, report)
		}
		// The connection still listens, so it must not go back to the pool.
		return driver.ErrBadConn
	})
	return watchErr
}

func listenThreadChanges(ctx context.Context, raw *stdlib.Conn, ready func(), report func(ids []string) error) error {
	conn := raw.Conn()
	if _, err := conn.Exec(ctx, `LISTEN factory_thread_changes`); err != nil {
		return errors.New("listen for PostgreSQL Thread changes")
	}
	ready()
	wait := func(limit time.Duration) (string, error) {
		waitCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		notification, err := conn.WaitForNotification(waitCtx)
		if err != nil {
			return "", err
		}
		return notification.Payload, nil
	}
	for {
		id, err := wait(postgresListenCheck)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if !pgconn.Timeout(err) {
				return errors.New("PostgreSQL Thread change connection ended")
			}
			pingCtx, cancel := context.WithTimeout(ctx, postgresListenCheck)
			_, err = conn.Exec(pingCtx, `SELECT 1`)
			cancel()
			if err != nil {
				return errors.New("PostgreSQL Thread change connection ended")
			}
			continue
		}
		changed := map[string]struct{}{id: {}}
		for until := time.Now().Add(postgresListenGather); len(changed) < maxThreadChangeBatch; {
			id, err := wait(time.Until(until))
			if err != nil {
				// A quiet connection ends the burst. A broken one shows in the next wait.
				break
			}
			changed[id] = struct{}{}
		}
		ids := make([]string, 0, len(changed))
		for id := range changed {
			ids = append(ids, id)
		}
		if err := report(ids); err != nil {
			return err
		}
	}
}

func (s *PostgresStore) ThreadReaders(ctx context.Context, ids []string) (map[string]ThreadReaders, error) {
	return threadReaders(ctx, s.db, postgresProjectSQL, ids)
}

func threadReaders(ctx context.Context, db replyReader, project projectSQL, ids []string) (map[string]ThreadReaders, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, ErrInvalidInput
	}
	among := ` IN ` + fmt.Sprintf(project.list, "$1")
	// One row for each Job, or one row for a Thread with none.
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.submitter,COALESCE(t.owner,''),COALESCE(`+project.runProject("j")+`,t.repository),`+project.runProject("named")+`
		FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id
		LEFT JOIN factory_thread_jobs run ON run.thread_id=t.id LEFT JOIN factory_jobs named ON named.id=run.job_id
		WHERE t.id`+among+` ORDER BY t.id,run.position`, string(encoded))
	if err != nil {
		return nil, errors.New("read Thread readers")
	}
	defer rows.Close()
	readers := make(map[string]ThreadReaders, len(ids))
	for rows.Next() {
		var id string
		var reader ThreadReaders
		var named sql.NullString
		if err := rows.Scan(&id, &reader.Submitter, &reader.Owner, &reader.Repository, &named); err != nil {
			return nil, errors.New("read Thread readers")
		}
		if named.Valid {
			reader.JobRepositories = append(readers[id].JobRepositories, named.String)
		}
		readers[id] = reader
	}
	if rows.Err() != nil {
		return nil, errors.New("read Thread readers")
	}
	return readers, nil
}
