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

func (p *projectAdmin) takeLiveNotesTx(ctx context.Context, tx *sql.Tx, attempt AttemptHandle, final, postgres bool) (LiveNoteBatch, error) {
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
	if waiting, err = p.openLiveNotes(ctx, tx, jobID, waiting, postgres); err != nil {
		return LiveNoteBatch{}, err
	}
	if len(waiting.Notes) == 0 {
		return LiveNoteBatch{}, nil
	}
	if !final && !liveSettled(noteTimes(waiting.Notes), liveNow()) {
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

// openLiveNotes takes out the notes of people who may not open the ticket any more. They stop waiting for this run, and a
// later claim leaves them out for the same reason.
func (p *projectAdmin) openLiveNotes(ctx context.Context, tx *sql.Tx, jobID string, waiting liveNoteSet, postgres bool) (liveNoteSet, error) {
	var threadID string
	if err := tx.QueryRowContext(ctx, `SELECT thread_id FROM factory_thread_jobs WHERE job_id=$1`, jobID).Scan(&threadID); err != nil {
		return liveNoteSet{}, errors.New("read live note thread")
	}
	_, mayOpen, err := p.threadReader(ctx, tx, threadID, postgres)
	if err != nil {
		return liveNoteSet{}, err
	}
	var open liveNoteSet
	for i, note := range waiting.Notes {
		if mayOpen(note.Author) {
			open.Notes, open.IDs = append(open.Notes, note), append(open.IDs, waiting.IDs[i])
		} else if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state=NULL WHERE id=$1`, waiting.IDs[i]); err != nil {
			return liveNoteSet{}, errors.New("end live waiting")
		}
	}
	return open, nil
}

func noteTimes(notes []PromptComment) []time.Time {
	times := make([]time.Time, len(notes))
	for i, note := range notes {
		times[i] = note.At
	}
	return times
}

func ackLiveNotesTx(ctx context.Context, tx *sql.Tx, attempt AttemptHandle, batch int64, delivered bool) error {
	if batch < 1 {
		return ErrInvalidInput
	}
	// A batch that is neither sending nor live is refused: it was settled uncertain, or fell back.
	// A repeated acknowledgement of a live batch is a harmless no-op.
	var held int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_thread_entries WHERE steer_job_id=$1 AND live_batch=$2 AND live_generation=$3 AND live_state IN ('sending','live')`, attempt.JobID, batch, attempt.Generation).Scan(&held); err != nil {
		return errors.New("read live note batch")
	}
	if held == 0 {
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

// liveReadStateSQL derives a steer note's stored live state at read time, so reading the timeline
// writes nothing. A sending batch whose attempt is gone (its generation changed, its lease expired,
// or its Job is not running) reads as uncertain. A waiting note whose Job has no live lease reads as an
// ordinary note. Writes that already run a transaction store the same change: take, claim and finish.
func liveReadStateSQL(postgres bool) string {
	ownership, leaseLive := "factory_worker_ownership", "julianday(o.lease_until)>julianday('now')"
	if postgres {
		ownership, leaseLive = "factory_rest_worker_ownership", "o.lease_until>clock_timestamp()"
	}
	sending := fmt.Sprintf(`EXISTS (SELECT 1 FROM %s o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=factory_thread_entries.steer_job_id AND j.status='running' AND o.generation=factory_thread_entries.live_generation AND %s)`, ownership, leaseLive)
	waiting := fmt.Sprintf(`EXISTS (SELECT 1 FROM %s o JOIN factory_jobs j ON j.id=o.job_id WHERE o.job_id=factory_thread_entries.steer_job_id AND j.status='running' AND %s)`, ownership, leaseLive)
	return fmt.Sprintf(`COALESCE(CASE WHEN live_state='sending' AND NOT %s THEN 'uncertain' WHEN live_state='waiting' AND NOT %s THEN NULL ELSE live_state END,'')`, sending, waiting)
}

// settleSendingTx stores uncertain for a Job's sending batches. It runs in a transaction that is
// already writing, such as a finish, so reads never need it.
func settleSendingTx(ctx context.Context, tx *sql.Tx, jobID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_entries SET live_state='uncertain' WHERE steer_job_id=$1 AND live_state='sending'`, jobID); err != nil {
		return errors.New("settle live note batches")
	}
	return nil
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

func (s *SQLiteStore) TakeLiveNotes(attempt AttemptHandle, final bool) (LiveNoteBatch, error) {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	defer cancel()
	defer tx.Rollback()
	batch, err := s.takeLiveNotesTx(ctx, tx, attempt, final, false)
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

func (s *PostgresStore) TakeLiveNotes(attempt AttemptHandle, final bool) (LiveNoteBatch, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginLiveAttempt(ctx, attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	defer tx.Rollback()
	batch, err := s.takeLiveNotesTx(ctx, tx, attempt, final, true)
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
