package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// An agent can leave tasks, notes and tickets for its project in a hand-in folder. The Worker sends the files with the
// result of the run, and the Controller makes the assets. The limits are for one run, and the Controller decides them.
const (
	HandInNote     = "note"
	HandInTicket   = "ticket"
	HandInTasks    = "tasks"
	MaxHandInTasks = 10

	MaxHandInNotes   = 5
	MaxHandInTickets = 10
	// MaxHandInBytes is for the text of all files together.
	MaxHandInBytes = 512 << 10
	// MaxHandInFiles is how many files the Worker names, with those it refused. HandIn.More counts the rest.
	MaxHandInFiles     = 40
	MaxHandInNameBytes = 255
)

// HandInRefusal is why the Worker did not read a file. The Controller has the words for each.
type HandInRefusal string

const (
	HandInLink       HandInRefusal = "link"
	HandInNotFile    HandInRefusal = "not_file"
	HandInMisplaced  HandInRefusal = "misplaced"
	HandInTooMany    HandInRefusal = "too_many"
	HandInTooLarge   HandInRefusal = "too_large"
	HandInNotText    HandInRefusal = "not_text"
	HandInUnreadable HandInRefusal = "unreadable"
)

// HandInFile is one file of the folder. Kind is empty for a file that is in neither subfolder.
type HandInFile struct {
	Kind    string        `json:"kind,omitempty"`
	Name    string        `json:"name"`
	Text    string        `json:"text,omitempty"`
	Refused HandInRefusal `json:"refused,omitempty"`
}

// HandIn is what a run left. The files are in a fixed order, so a repeated request names the same ones.
type HandIn struct {
	Files []HandInFile `json:"files"`
	More  int          `json:"more,omitempty"`
}

// HandInState is how far a hand-in is: one result per file, empty while it is not decided, and how long ago it began.
type HandInState struct {
	Results []string
	Age     time.Duration
}

// BeginHandIn accepts the result of a run that left files, before anything is made of them. From here on a cancellation
// comes too late, as it does after the finish, and the lease is renewed so that the finish has the time to follow. It
// makes nothing for a run that was canceled or taken over. A repeated call answers with the results so far.
func (s *PostgresStore) BeginHandIn(a AttemptHandle, files int) (HandInState, error) {
	if !validAttemptHandle(a) || files < 1 || files > MaxHandInFiles+1 {
		return HandInState{}, ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return HandInState{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return HandInState{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	// finishRemoteAttempt takes the same locks in the same order.
	var status Status
	var canceled, leased bool
	err = tx.QueryRowContext(ctx, `SELECT j.status,j.cancellation_requested,o.lease_until>clock_timestamp() AND NOT EXISTS(SELECT 1 FROM factory_ticket_steps WHERE job_id=j.id AND kind='check') FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5 FOR UPDATE OF j,o`, a.JobID, a.Generation, a.OwnerToken, a.WorkerID, a.BootID).Scan(&status, &canceled, &leased)
	if errors.Is(err, sql.ErrNoRows) {
		return HandInState{}, ErrStaleAttempt
	}
	if err != nil {
		return HandInState{}, errors.New("lock PostgreSQL hand-in ownership")
	}
	var state HandInState
	rows, err := tx.QueryContext(ctx, `SELECT result,(EXTRACT(EPOCH FROM clock_timestamp()-created_at)*1000)::bigint FROM factory_rest_hand_ins WHERE job_id=$1 ORDER BY position`, a.JobID)
	if err != nil {
		return HandInState{}, errors.New("read PostgreSQL hand-in")
	}
	defer rows.Close()
	for rows.Next() {
		var result string
		var age int64
		if err := rows.Scan(&result, &age); err != nil {
			return HandInState{}, errors.New("read PostgreSQL hand-in")
		}
		state.Results, state.Age = append(state.Results, result), time.Duration(age)*time.Millisecond
	}
	if rows.Err() != nil {
		return HandInState{}, errors.New("read PostgreSQL hand-in")
	}
	rows.Close()
	began := len(state.Results) > 0
	if began && len(state.Results) != files {
		return HandInState{}, ErrInvalidTransition
	}
	if began && status.Terminal() && !slices.Contains(state.Results, "") {
		return state, nil // The finish was recorded, and only its answer was lost.
	}
	// A run that ended before its files were decided, as interrupted for example, makes no more of them.
	if status != StatusRunning || !leased {
		return HandInState{}, ErrStaleAttempt
	}
	if !began {
		if canceled {
			// Stop and send also accepts a result that won the race with the stop, as the finish does.
			var redirect bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_thread_entries WHERE steer_job_id=$1 AND delivery='pending')`, a.JobID).Scan(&redirect); err != nil {
				return HandInState{}, errors.New("read PostgreSQL hand-in cancellation")
			}
			if !redirect {
				return HandInState{}, ErrCancellationPending
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_rest_hand_ins(job_id,position) SELECT $1,generate_series(0,$2::integer-1)`, a.JobID, files); err != nil {
			return HandInState{}, errors.New("begin PostgreSQL hand-in")
		}
		state.Results = make([]string, files)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()+interval '1 minute' WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation); err != nil {
		return HandInState{}, errors.New("renew PostgreSQL hand-in lease")
	}
	if tx.Commit() != nil {
		return HandInState{}, errors.New("commit PostgreSQL hand-in")
	}
	return state, nil
}

const handInOwner = `EXISTS(SELECT 1 FROM factory_rest_worker_ownership o WHERE o.job_id=$1 AND o.generation=$4 AND o.owner_token=$5 AND o.worker_id=$6 AND o.boot_id=$7)`

// PlaceHandIn records the notebook that one note goes to and returns the recorded one. The first one stands, so a
// repeated request looks for the note where an earlier one may have made it.
func (s *PostgresStore) PlaceHandIn(a AttemptHandle, position int, notebook string) (string, error) {
	return s.recordHandIn(a, position, notebook, `UPDATE factory_rest_hand_ins SET notebook=CASE WHEN notebook='' THEN $3 ELSE notebook END WHERE job_id=$1 AND position=$2 AND `+handInOwner+` RETURNING notebook`)
}

// SettleHandIn records what became of one file and returns the recorded result. The first one stands, so requests that
// overlap answer with the same words.
func (s *PostgresStore) SettleHandIn(a AttemptHandle, position int, result string) (string, error) {
	return s.recordHandIn(a, position, result, `UPDATE factory_rest_hand_ins SET result=CASE WHEN result='' THEN $3 ELSE result END WHERE job_id=$1 AND position=$2 AND `+handInOwner+` RETURNING result`)
}

func (s *PostgresStore) recordHandIn(a AttemptHandle, position int, value, update string) (string, error) {
	if !validAttemptHandle(a) || !validText(value, 1, 4096, false) {
		return "", ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var recorded string
	if err := s.db.QueryRowContext(ctx, update, a.JobID, position, value, a.Generation, a.OwnerToken, a.WorkerID, a.BootID).Scan(&recorded); err != nil {
		return "", errors.New("record PostgreSQL hand-in")
	}
	return recorded, nil
}
