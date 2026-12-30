package restjobs

import (
	"context"
	"database/sql"
	"errors"
)

func (s *SQLiteStore) ListThreads(ctx context.Context, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{open: OpenProjects{All: true}}, before, snapshotSequence, limit)
}

func (s *SQLiteStore) ListThreadsForPrincipal(ctx context.Context, principalID string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadPage{}, err
	}
	return s.listThreads(ctx, threadFilter{holder: principalID, open: open}, before, snapshotSequence, limit)
}

// ListThreadsForRepositories filters Threads to the given project aliases, and to open, before paging.
func (s *SQLiteStore) ListThreadsForRepositories(ctx context.Context, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, threadFilter{projects: projectSet(repositories), open: open}, before, snapshotSequence, limit)
}

func (s *SQLiteStore) ListDatedThreads(ctx context.Context, dates ThreadDates, principalID string, repositories []string, open OpenProjects, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	return s.listThreads(ctx, datedThreadFilter(dates, principalID, repositories, open), before, snapshotSequence, limit)
}

// GetThreadForRepositories returns a Thread only when its first Job names one of
// the project aliases; anything else is the same not-found result.
func (s *SQLiteStore) GetThreadForRepositories(id string, repositories []string) (ThreadSnapshot, error) {
	if err := s.checkOpen(); err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread")
	}
	defer tx.Rollback()
	var alias sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(j.request_json,'$.repository'),NULLIF(t.repository,'')) FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id WHERE t.id=?`, id).Scan(&alias)
	if errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread project")
	}
	if !alias.Valid || !(threadFilter{projects: projectSet(repositories)}).matchesProject(alias.String) {
		return ThreadSnapshot{}, ErrNotFound
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("finish SQLite Thread read")
	}
	return snapshot, nil
}

func (s *SQLiteStore) listThreads(ctx context.Context, filter threadFilter, before, snapshotSequence uint64, limit int) (ThreadPage, error) {
	if err := validateThreadPageRequest(ctx, before, snapshotSequence, limit); err != nil {
		return ThreadPage{}, err
	}
	if err := s.checkOpen(); err != nil {
		return ThreadPage{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ThreadPage{}, errors.New("begin SQLite Thread listing")
	}
	defer tx.Rollback()
	if snapshotSequence == 0 {
		if err := tx.QueryRowContext(ctx, `SELECT MAX(COALESCE((SELECT MAX(queue_sequence) FROM factory_jobs),0),COALESCE((SELECT MAX(list_sequence) FROM factory_threads),0))`).Scan(&snapshotSequence); err != nil {
			return ThreadPage{}, errors.New("read SQLite Thread listing snapshot")
		}
	}
	query, args, err := threadListQuery(sqliteProjectSQL, filter, before, snapshotSequence, limit)
	if err != nil {
		return ThreadPage{}, err
	}
	page, err := readThreadPage(ctx, tx, query, args, snapshotSequence, limit, nil, s.RecoveryNeeded)
	if err != nil {
		return ThreadPage{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadPage{}, errors.New("finish SQLite Thread listing")
	}
	return page, nil
}

func (s *SQLiteStore) AdmitThreadJobAs(threadID, key, principalID string, request Request) (ThreadSnapshot, Snapshot, bool, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, Snapshot{}, false, err
	}
	return addThreadJobSQLite(context.Background(), s.db, s.config, threadID, key, principalID, request)
}

func (s *SQLiteStore) threadSnapshotTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	snapshot, err := s.threadMembersTx(ctx, tx, id, principalID)
	if err == nil {
		snapshot.Thread.Status = DeriveThreadStatus(snapshot.Jobs, s.RecoveryNeeded)
	}
	return snapshot, err
}

func (s *SQLiteStore) threadMembersTx(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error) {
	return threadMembers(ctx, tx, id, principalID, false)
}
