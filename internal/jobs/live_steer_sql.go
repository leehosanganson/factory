package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The SQLite and PostgreSQL stores share these transactions. The caller has
// already checked the attempt fence, and PostgreSQL has locked the Job.

func liveAnnouncedTx(ctx context.Context, tx *sql.Tx, ownership, jobID string) (bool, error) {
	var announced bool
	err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT EXISTS(SELECT 1 FROM %s o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=$1 AND j.status='running' AND o.generation>0 AND o.live_notes_generation=o.generation)`, ownership), jobID).Scan(&announced)
	return announced, err
}

func announceLiveTx(ctx context.Context, tx *sql.Tx, ownership string, attempt AttemptHandle) error {
	result, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET live_notes_generation=generation WHERE job_id=$1 AND generation=$2 AND owner_token=$3`, ownership), attempt.JobID, attempt.Generation, attempt.OwnerToken)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrStaleAttempt
	}
	return nil
}

func takeLiveNotesTx(ctx context.Context, tx *sql.Tx, attempt AttemptHandle) (LiveNoteBatch, error) {
	jobID := attempt.JobID
	var cancelRequested bool
	if err := tx.QueryRowContext(ctx, `SELECT cancellation_requested FROM factory_jobs WHERE id=$1`, jobID).Scan(&cancelRequested); err != nil {
		return LiveNoteBatch{}, errors.New("read live note cancellation")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state='uncertain' WHERE steer_job_id=$1 AND live_state='sending' AND live_generation<>$2`, jobID, attempt.Generation); err != nil {
		return LiveNoteBatch{}, errors.New("settle live note batches")
	}
	role, err := liveNoteRoleReader(ctx, tx, jobID)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	replay, err := liveNotesWhereTx(ctx, tx, role, `steer_job_id=$1 AND live_state='sending' AND live_generation=$2`, jobID, attempt.Generation)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	if len(replay.Notes) > 0 {
		return replay.LiveNoteBatch, nil
	}
	var highest int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(live_batch),0) FROM factory_thread_entries WHERE steer_job_id=$1`, jobID).Scan(&highest); err != nil {
		return LiveNoteBatch{}, errors.New("read live note batches")
	}
	if cancelRequested || highest >= MaxLiveSteerBatches {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state=NULL WHERE steer_job_id=$1 AND live_state='waiting'`, jobID); err != nil {
			return LiveNoteBatch{}, errors.New("end live waiting")
		}
		return LiveNoteBatch{}, nil
	}
	waiting, err := liveNotesWhereTx(ctx, tx, role, `steer_job_id=$1 AND live_state='waiting' AND delivery='next_run'`, jobID)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	if len(waiting.Notes) == 0 {
		return LiveNoteBatch{}, nil
	}
	batch := LiveNoteBatch{Batch: highest + 1}
	var bytes int
	for _, note := range waiting.Notes {
		if len(batch.Notes) == maxPromptComments || bytes+len(note.Body) > maxPromptCommentBytes {
			break
		}
		bytes += len(note.Body)
		batch.Notes = append(batch.Notes, note)
	}
	ids := waiting.IDs[:len(batch.Notes)]
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state='sending',live_generation=$1,live_batch=$2 WHERE id=$3`, attempt.Generation, batch.Batch, id); err != nil {
			return LiveNoteBatch{}, errors.New("mark live notes sending")
		}
	}
	return batch, nil
}

func ackLiveNotesTx(ctx context.Context, tx *sql.Tx, attempt AttemptHandle, batch int64, delivered bool) error {
	if batch < 1 {
		return ErrInvalidInput
	}
	var matched int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_thread_entries WHERE steer_job_id=$1 AND live_batch=$2 AND live_generation=$3`, attempt.JobID, batch, attempt.Generation).Scan(&matched); err != nil {
		return errors.New("read live note batch")
	}
	if matched == 0 {
		return ErrStaleAttempt
	}
	if !delivered {
		_, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state=NULL WHERE steer_job_id=$1 AND live_batch=$2 AND live_generation=$3 AND live_state='sending'`, attempt.JobID, batch, attempt.Generation)
		if err != nil {
			return errors.New("record live note fallback")
		}
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state='live',delivery='delivered',delivered_job_id=$1 WHERE steer_job_id=$1 AND live_batch=$2 AND live_generation=$3 AND live_state='sending'`, attempt.JobID, batch, attempt.Generation)
	if err != nil {
		return errors.New("record live note delivery")
	}
	return nil
}

// Settlement SQL marks a sending batch uncertain once its attempt can no longer
// acknowledge it: its Job stopped running, its generation changed, or its lease expired.
const settleLiveSQLite = `UPDATE factory_thread_entries SET live_state='uncertain' WHERE live_state='sending' AND NOT EXISTS (SELECT 1 FROM factory_worker_ownership o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=factory_thread_entries.steer_job_id AND j.status='running' AND o.generation=factory_thread_entries.live_generation AND julianday(o.lease_until)>julianday('now'))`

const settleLivePostgres = `UPDATE factory_thread_entries SET live_state='uncertain' WHERE live_state='sending' AND NOT EXISTS (SELECT 1 FROM factory_rest_worker_ownership o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=factory_thread_entries.steer_job_id AND j.status='running' AND o.generation=factory_thread_entries.live_generation AND o.lease_until>clock_timestamp())`

// readCommentsSettled settles dead batches and reads the thread in one transaction,
// so a timeline never shows a note as with the agent after its attempt is gone.
func readCommentsSettled(ctx context.Context, db *sql.DB, id, settle string) ([]ThreadEntry, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, settle); err != nil {
		return nil, errors.New("settle live steer notes")
	}
	entries, err := readComments(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return entries, tx.Commit()
}

// closeLiveNotesTx ends live waiting and withdraws the announcement, so a note
// written after the close is an ordinary next_run note, not one that waits for this attempt.
func closeLiveNotesTx(ctx context.Context, tx *sql.Tx, ownership string, attempt AttemptHandle) error {
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET live_notes_generation=0 WHERE job_id=$1 AND generation=$2 AND owner_token=$3`, ownership), attempt.JobID, attempt.Generation, attempt.OwnerToken); err != nil {
		return errors.New("withdraw live notes")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state=NULL WHERE steer_job_id=$1 AND live_state='waiting'`, attempt.JobID); err != nil {
		return errors.New("end live waiting")
	}
	return nil
}

// liveNoteRoleReaderFunc names the Thread role of a note's author, as the claim prompt does.
type liveNoteRoleReaderFunc func(author string) string

func liveNoteRoleReader(ctx context.Context, tx *sql.Tx, jobID string) (liveNoteRoleReaderFunc, error) {
	var submitter, owner string
	err := tx.QueryRowContext(ctx, `SELECT t.submitter,COALESCE(t.owner,'') FROM factory_thread_jobs j JOIN factory_threads t ON t.id=j.thread_id WHERE j.job_id=$1`, jobID).Scan(&submitter, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return func(string) string { return "teammate" }, nil
	}
	if err != nil {
		return nil, errors.New("read live note thread")
	}
	return func(author string) string {
		switch author {
		case submitter:
			return "submitter"
		case owner:
			return "owner"
		}
		return "teammate"
	}, nil
}

// liveNoteSet is a batch read from rows, with each note's row ID in IDs.
type liveNoteSet struct {
	LiveNoteBatch
	IDs []string
}

func liveNotesWhereTx(ctx context.Context, tx *sql.Tx, role liveNoteRoleReaderFunc, where string, args ...any) (liveNoteSet, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,author,body,created_at,live_batch FROM factory_thread_entries WHERE `+where+` ORDER BY seq`, args...)
	if err != nil {
		return liveNoteSet{}, errors.New("read live notes")
	}
	defer rows.Close()
	var set liveNoteSet
	for rows.Next() {
		var id, author, body, stamp string
		var batch int64
		if err := rows.Scan(&id, &author, &body, &stamp, &batch); err != nil {
			return liveNoteSet{}, errors.New("read live notes")
		}
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return liveNoteSet{}, errors.New("read live note time")
		}
		set.IDs = append(set.IDs, id)
		set.Notes = append(set.Notes, PromptComment{Author: author, Role: role(author), At: at, Body: body})
		set.Batch = batch
	}
	if err := rows.Err(); err != nil {
		return liveNoteSet{}, errors.New("read live notes")
	}
	return set, nil
}

func (s *SQLiteStore) AnnounceLiveNotes(attempt AttemptHandle) error {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := announceLiveTx(ctx, tx, "factory_worker_ownership", attempt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) TakeLiveNotes(attempt AttemptHandle) (LiveNoteBatch, error) {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	defer cancel()
	defer tx.Rollback()
	batch, err := takeLiveNotesTx(ctx, tx, attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	return batch, tx.Commit()
}

func (s *SQLiteStore) AckLiveNotes(attempt AttemptHandle, batch int64, delivered bool) error {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := ackLiveNotesTx(ctx, tx, attempt, batch, delivered); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) CloseLiveNotes(attempt AttemptHandle) error {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := closeLiveNotesTx(ctx, tx, "factory_worker_ownership", attempt); err != nil {
		return err
	}
	return tx.Commit()
}

// beginLiveAttempt fences the attempt and then locks its Job, the order Finish uses.
func (s *PostgresStore) beginLiveAttempt(ctx context.Context, attempt AttemptHandle) (*sql.Tx, error) {
	tx, err := s.beginAttempt(ctx, attempt)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT id FROM factory_jobs WHERE id=$1 FOR UPDATE`, attempt.JobID); err != nil {
		_ = tx.Rollback()
		return nil, errors.New("lock PostgreSQL job for live notes")
	}
	return tx, nil
}

func (s *PostgresStore) AnnounceLiveNotes(attempt AttemptHandle) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginLiveAttempt(ctx, attempt)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := announceLiveTx(ctx, tx, "factory_rest_worker_ownership", attempt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) TakeLiveNotes(attempt AttemptHandle) (LiveNoteBatch, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginLiveAttempt(ctx, attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	defer tx.Rollback()
	batch, err := takeLiveNotesTx(ctx, tx, attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	return batch, tx.Commit()
}

func (s *PostgresStore) AckLiveNotes(attempt AttemptHandle, batch int64, delivered bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginLiveAttempt(ctx, attempt)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ackLiveNotesTx(ctx, tx, attempt, batch, delivered); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) CloseLiveNotes(attempt AttemptHandle) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginLiveAttempt(ctx, attempt)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := closeLiveNotesTx(ctx, tx, "factory_rest_worker_ownership", attempt); err != nil {
		return err
	}
	return tx.Commit()
}
