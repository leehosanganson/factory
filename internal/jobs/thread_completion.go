package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// NoRun is the latest run of a Thread that has none.
const NoRun = "none"

func completionPrincipal(principalID string, merged bool) (string, error) {
	if merged {
		return "", nil
	}
	return normalizePrincipalID(principalID)
}

func readyForMerge(snapshot ThreadSnapshot, jobID string) bool {
	summary := SummarizeThread(snapshot)
	return summary.ActiveStep == "" && (summary.CriteriaSummary == nil || summary.CriteriaSummary.Open == 0) && jobID != "" && summary.LatestJob == jobID && summary.LatestStatus == StatusSucceeded && DeriveThreadState(summary) == ThreadStateReview
}

func (s *SQLiteStore) CompleteThreadAs(id, principalID string, operator bool) (ThreadSnapshot, error) {
	return s.CompleteLatestThreadAs(id, principalID, operator, "")
}

func (s *SQLiteStore) CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (ThreadSnapshot, error) {
	return s.completeThread(id, principalID, operator, jobID, "", false, nil, issueVersion...)
}

func (s *SQLiteStore) CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval ApprovedReview) (ThreadSnapshot, error) {
	return s.completeThread(id, principalID, operator, jobID, "", false, &approval, approval.IssueVersion)
}

func (s *SQLiteStore) CompleteMergedThread(id, jobID string) (ThreadSnapshot, error) {
	return s.completeThread(id, "", true, jobID, "", true, nil)
}

func (s *SQLiteStore) FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (ThreadSnapshot, error) {
	return s.completeThread(id, principalID, operator, latestID, keptID, false, nil)
}

func (s *SQLiteStore) ReopenKeptThreadAs(id, principalID string, operator bool, keptID string) (ThreadSnapshot, error) {
	return s.changeThreadAs(id, principalID, operator, reopenKeptThread(principalID, keptID, false))
}

func (s *SQLiteStore) completeThread(id, principalID string, operator bool, jobID, keptID string, merged bool, approval *ApprovedReview, issueVersion ...string) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	principalID, err := completionPrincipal(principalID, merged)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_at=completed_at WHERE id=?`, id); err != nil {
		return ThreadSnapshot{}, errors.New("lock SQLite Thread completion")
	} else if count, _ := result.RowsAffected(); count == 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	var submitter, owner string
	var completedAt sql.NullString
	var hasCompletionHistory bool
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at,completed_by IS NOT NULL FROM factory_threads WHERE id=?`, id).Scan(&submitter, &owner, &completedAt, &hasCompletionHistory); errors.Is(err, sql.ErrNoRows) || err == nil && !threadOwnerMayChange(principalID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("read SQLite Thread completion")
	}
	if merged {
		if completedAt.Valid || hasCompletionHistory {
			return ThreadSnapshot{}, ErrNotFound
		}
		current, err := s.threadSnapshotTx(ctx, tx, id, "")
		if err != nil {
			return ThreadSnapshot{}, err
		}
		if !readyForMerge(current, jobID) {
			return ThreadSnapshot{}, ErrNotFound
		}
	}
	if !completedAt.Valid {
		if err := checkStart(ctx, tx, id); err != nil {
			return ThreadSnapshot{}, err
		}
		if err := checkTasks(ctx, tx, id, merged); err != nil {
			return ThreadSnapshot{}, err
		}
		stamp := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL,completed_at=?,completed_by=?,kept_job_id=? WHERE id=?`, stamp, principalID, keptID, id); err != nil {
			return ThreadSnapshot{}, errors.New("persist SQLite Thread completion")
		}
	}
	if !completedAt.Valid {
		if err := reviewIssueTx(ctx, tx, id, issueVersion); err != nil {
			return ThreadSnapshot{}, err
		}
		if err := releaseDependents(ctx, tx, id, sqliteProjectSQL); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	latest := NoRun
	if len(snapshot.Jobs) > 0 {
		latest = snapshot.Jobs[len(snapshot.Jobs)-1].ID
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM factory_thread_criteria WHERE thread_id=$1 AND NOT checked`, id).Scan(&snapshot.OpenCriteria); err != nil {
		return ThreadSnapshot{}, errCriteria
	}
	if snapshot.Thread.GitHub != nil {
		snapshot.OpenCriteria = snapshot.Thread.GitHub.openCriteria()
	}
	if jobID != "" && jobID != latest || merged && snapshot.OpenCriteria != 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	if approval != nil {
		if err := saveReview(ctx, tx, approval.JobID, approval.Number, approval.Record); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit SQLite Thread completion")
	}
	return snapshot, nil
}

func (s *PostgresStore) CompleteThreadAs(id, principalID string, operator bool) (ThreadSnapshot, error) {
	return s.CompleteLatestThreadAs(id, principalID, operator, "")
}

func (s *PostgresStore) CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (ThreadSnapshot, error) {
	return s.completeThread(id, principalID, operator, jobID, "", false, nil, issueVersion...)
}

func (s *PostgresStore) CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval ApprovedReview) (ThreadSnapshot, error) {
	return s.completeThread(id, principalID, operator, jobID, "", false, &approval, approval.IssueVersion)
}

func (s *PostgresStore) CompleteMergedThread(id, jobID string) (ThreadSnapshot, error) {
	return s.completeThread(id, "", true, jobID, "", true, nil)
}

func (s *PostgresStore) FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (ThreadSnapshot, error) {
	return s.completeThread(id, principalID, operator, latestID, keptID, false, nil)
}

func (s *PostgresStore) ReopenKeptThreadAs(id, principalID string, operator bool, keptID string) (ThreadSnapshot, error) {
	// The admission lock decides whether a waiting ticket starts first or is held again.
	return s.changeThreadAs(id, principalID, operator, true, reopenKeptThread(principalID, keptID, true))
}

func (s *PostgresStore) completeThread(id, principalID string, operator bool, jobID, keptID string, merged bool, approval *ApprovedReview, issueVersion ...string) (ThreadSnapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, err
	}
	principalID, err := completionPrincipal(principalID, merged)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return ThreadSnapshot{}, err
	}
	var submitter, owner string
	var completedAt sql.NullTime
	var hasCompletionHistory bool
	if err := tx.QueryRowContext(ctx, `SELECT submitter,COALESCE(owner,''),completed_at,completed_by IS NOT NULL FROM factory_threads WHERE id=$1 FOR UPDATE`, id).Scan(&submitter, &owner, &completedAt, &hasCompletionHistory); errors.Is(err, sql.ErrNoRows) || err == nil && !threadOwnerMayChange(principalID, operator, submitter, owner) {
		return ThreadSnapshot{}, ErrNotFound
	} else if err != nil {
		return ThreadSnapshot{}, errors.New("lock PostgreSQL Thread completion")
	}
	if keptID != "" {
		// A retry may finish an interrupted keep, but not work that followed it. Folder results have no database receipt.
		var changed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_note_snapshots WHERE job_id=$2 AND decision IS NOT NULL
 AND decision::json->>'ticket' IS DISTINCT FROM (`+decisionTicket+`))`, id, keptID).Scan(&changed); err != nil {
			return ThreadSnapshot{}, err
		}
		if changed {
			return ThreadSnapshot{}, ErrNotFound
		}
	}
	if merged {
		if completedAt.Valid || hasCompletionHistory {
			return ThreadSnapshot{}, ErrNotFound
		}
		current, err := s.threadSnapshotTx(ctx, tx, id, "")
		if err != nil {
			return ThreadSnapshot{}, err
		}
		if !readyForMerge(current, jobID) {
			return ThreadSnapshot{}, ErrNotFound
		}
	}
	if err := cancelQueuedDelivery(ctx, tx, id); err != nil {
		return ThreadSnapshot{}, err
	}
	if !completedAt.Valid {
		if err := checkStart(ctx, tx, id); err != nil {
			return ThreadSnapshot{}, err
		}
		if err := checkTasks(ctx, tx, id, merged); err != nil {
			return ThreadSnapshot{}, err
		}
		if !merged {
			if err := s.cancelQueuedStep(ctx, tx, id); err != nil {
				return ThreadSnapshot{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET backlog=false,started_at=NULL,completed_at=clock_timestamp(),completed_by=$1,kept_job_id=$2 WHERE id=$3`, principalID, keptID, id); err != nil {
			return ThreadSnapshot{}, errors.New("persist PostgreSQL Thread completion")
		}
	}
	if !completedAt.Valid {
		if err := reviewIssueTx(ctx, tx, id, issueVersion); err != nil {
			return ThreadSnapshot{}, err
		}
		if err := releaseDependents(ctx, tx, id, postgresProjectSQL); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, "")
	if err != nil {
		return ThreadSnapshot{}, err
	}
	latest := NoRun
	if len(snapshot.Jobs) > 0 {
		latest = snapshot.Jobs[len(snapshot.Jobs)-1].ID
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM factory_thread_criteria WHERE thread_id=$1 AND NOT checked`, id).Scan(&snapshot.OpenCriteria); err != nil {
		return ThreadSnapshot{}, errCriteria
	}
	if snapshot.Thread.GitHub != nil {
		snapshot.OpenCriteria = snapshot.Thread.GitHub.openCriteria()
	}
	if jobID != "" && jobID != latest || merged && snapshot.OpenCriteria != 0 {
		return ThreadSnapshot{}, ErrNotFound
	}
	if approval != nil {
		if err := saveReview(ctx, tx, approval.JobID, approval.Number, approval.Record); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("commit PostgreSQL Thread completion")
	}
	return snapshot, nil
}

// reopenKeptThread opens a Thread that keeping this Job's pages finished, and leaves every other Thread as it is.
func reopenKeptThread(actorID, keptID string, postgres bool) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		goal, err := readPlan(tx.QueryRowContext(ctx, planningGoalSQL+` AND kept_job_id=$2 AND kept_job_id<>''`, id, keptID))
		if err != nil {
			return err
		}
		if goal != "" {
			// Serialize with plan creation. SQLite already holds the write lock.
			if postgres {
				if _, err := lockGoalRow(ctx, tx, goal); err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
			}
			current, err := readPlan(tx.QueryRowContext(ctx, openPlanSQL, goal))
			if err != nil {
				return err
			}
			if current != "" {
				return ErrPlanRunning
			}
		}
		// On open threads, an empty actor distinguishes a deliberate reopen from a never-completed thread (NULL).
		result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET completed_at=NULL,completed_by='',kept_job_id='' WHERE id=$1 AND kept_job_id=$2 AND kept_job_id<>''`, id, keptID)
		if err != nil {
			return errors.New("reopen Thread")
		}
		if reopened, err := result.RowsAffected(); err != nil || reopened == 0 {
			return err
		}
		if err := markThreadChanged(ctx, tx, id, Changer{ChangerPerson, actorID}); err != nil {
			return err
		}
		dialect := sqliteProjectSQL
		if postgres {
			dialect = postgresProjectSQL
		}
		return recordDependents(ctx, tx, id, BlockerReopened, dialect)
	}
}
