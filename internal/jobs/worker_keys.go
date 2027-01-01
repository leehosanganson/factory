package restjobs

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	// ErrWorkerCodesFull means too many codes wait for a computer.
	ErrWorkerCodesFull = errors.New("too many codes wait for a computer")
	// ErrWorkerCodeRefused means the code is wrong, used or too old. Nobody is told which of them.
	ErrWorkerCodeRefused = errors.New("the code is wrong, used or too old")
	// ErrWorkerCodeLimited means there were too many wrong codes.
	ErrWorkerCodeLimited = errors.New("too many wrong codes")

	errWorkerKeysUnavailable = errors.New("worker keys are unavailable")
)

const (
	// WorkerCodeLifetime is how long a code can be used.
	WorkerCodeLifetime = 15 * time.Minute
	// maxWaitingWorkerCodes is how many codes can wait for their computers at the same time.
	maxWaitingWorkerCodes = 20
	// keptWorkerCodes is how long a page can still ask what became of a code.
	keptWorkerCodes = "24 hours"

	workerKeyTimeout = 5 * time.Second

	// Wrong codes within joinTriesWindow. At its own limit an address gets no more answers, not even with a good code. At the
	// limit over all a good code still works, so strangers cannot lock out a person with a new code. maxWrongPerCode ends a
	// code that many addresses guess at.
	joinTriesWindow     = "15 minutes"
	maxWrongPerAddress  = 10
	maxWrongOverAll     = 200
	maxWrongPerCode     = 100
	allAddresses        = "all"
	maxWorkerNameSuffix = 1000
)

// WorkerCode is a code with which one computer can join. The code itself is never kept.
type WorkerCode struct {
	ID string
	// Prefix is the first group of the code. It finds the row and is not secret.
	Prefix string
	// Hash is the whole code's hash under a key that is not in the database.
	Hash      string
	CreatedBy string
	ExpiresAt time.Time
	Expired   bool
	// WorkerID is the computer that used the code, or empty.
	WorkerID string
}

// WorkerJoin is a computer that wants to trade a code for its own key.
type WorkerJoin struct {
	Prefix, CodeHash, KeyHash string
	// Name is the name the computer would like. It must already be clean.
	Name string
	// Taken are more names that are in use, in lower case.
	Taken map[string]bool
	// Address is whom to count a wrong code for.
	Address string
}

// JoinedWorker is a computer with a key of its own.
type JoinedWorker struct {
	ID       string
	JoinedAt time.Time
}

// WorkerKeyStore keeps the keys of computers. Only PostgreSQL has it, like all that a remote Worker needs.
type WorkerKeyStore interface {
	// CreateWorkerCode keeps a new code and returns when it ends, or ErrWorkerCodesFull. ErrNotFound means that the first
	// group is in use: make another code.
	CreateWorkerCode(ctx context.Context, code WorkerCode) (time.Time, error)
	WorkerCode(ctx context.Context, id string) (WorkerCode, error)
	// JoinWorker uses a code up and returns the computer's ID. The same code with the same key gives the same answer again.
	JoinWorker(ctx context.Context, join WorkerJoin) (string, error)
	// WorkerKeyOwner returns the computer with this key, or ErrNotFound, also after it was removed.
	WorkerKeyOwner(ctx context.Context, keyHash string) (string, error)
	// NameSharedWorker keeps the IDs for a Worker with the shared secret, so that no computer that joins gets them. It
	// returns false when one of them belongs to a computer with its own key, or did.
	NameSharedWorker(ctx context.Context, ids []string) (bool, error)
	JoinedWorkers(ctx context.Context) ([]JoinedWorker, error)
	RemoveJoinedWorker(ctx context.Context, id string) error
	// JobsOfWorker returns those of the jobs that the computer ran.
	JobsOfWorker(ctx context.Context, id string, jobs []string) ([]string, error)
}

var _ WorkerKeyStore = (*PostgresStore)(nil)

var workerNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// workerKeysTx runs change in one transaction. Its known errors are returned as they are; any other one says only that the
// store is not available, so nothing of a code or a key can be in it.
func (s *PostgresStore) workerKeysTx(ctx context.Context, change func(context.Context, *sql.Tx) error) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, workerKeyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errWorkerKeysUnavailable
	}
	defer tx.Rollback()
	result := change(ctx, tx)
	// A refused code is counted, so its transaction is kept.
	if result != nil && !errors.Is(result, ErrWorkerCodeRefused) && !errors.Is(result, ErrWorkerCodeLimited) {
		for _, known := range []error{ErrWorkerCodesFull, ErrInvalidInput, ErrNotFound} {
			if errors.Is(result, known) {
				return known
			}
		}
		return errWorkerKeysUnavailable
	}
	if tx.Commit() != nil {
		return errWorkerKeysUnavailable
	}
	return result
}

func (s *PostgresStore) CreateWorkerCode(ctx context.Context, code WorkerCode) (ends time.Time, err error) {
	if code.ID == "" || code.Prefix == "" || len(code.Hash) != 64 || code.CreatedBy == "" {
		return ends, ErrInvalidInput
	}
	err = s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_worker_codes IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_worker_codes WHERE expires_at<clock_timestamp()-interval '`+keptWorkerCodes+`'`); err != nil {
			return err
		}
		var waiting int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM factory_worker_codes WHERE used_at IS NULL AND expires_at>clock_timestamp()`).Scan(&waiting); err != nil {
			return err
		}
		if waiting >= maxWaitingWorkerCodes {
			return ErrWorkerCodesFull
		}
		return noRow(tx.QueryRowContext(ctx, `INSERT INTO factory_worker_codes(id,prefix,code_hash,created_by,expires_at) VALUES($1,$2,$3,$4,clock_timestamp()+$5*interval '1 second') ON CONFLICT(prefix) DO NOTHING RETURNING expires_at`,
			code.ID, code.Prefix, code.Hash, code.CreatedBy, int(WorkerCodeLifetime.Seconds())).Scan(&ends))
	})
	return ends.UTC(), err
}

func (s *PostgresStore) WorkerCode(ctx context.Context, id string) (WorkerCode, error) {
	code := WorkerCode{ID: id}
	err := s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return noRow(tx.QueryRowContext(ctx, `SELECT created_by,expires_at,expires_at<=clock_timestamp(),coalesce(worker_id,'') FROM factory_worker_codes WHERE id=$1`, id).
			Scan(&code.CreatedBy, &code.ExpiresAt, &code.Expired, &code.WorkerID))
	})
	code.ExpiresAt = code.ExpiresAt.UTC()
	return code, err
}

func noRow(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *PostgresStore) JoinWorker(ctx context.Context, join WorkerJoin) (id string, err error) {
	if join.Prefix == "" || len(join.CodeHash) != 64 || len(join.KeyHash) != 64 || !workerNamePattern.MatchString(join.Name) || join.Address == "" {
		return "", ErrInvalidInput
	}
	err = s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		// Before anybody looks for the code, so that the answer says nothing about it.
		if limited, err := addressLimited(ctx, tx, join.Address); err != nil {
			return err
		} else if limited {
			return ErrWorkerCodeLimited
		}
		var codeID, hash, used, maker string
		var wrong int
		var open bool
		// The lock lets one of two computers with the same code go first.
		err := tx.QueryRowContext(ctx, `SELECT id,code_hash,coalesce(worker_id,''),created_by,wrong,expires_at>clock_timestamp() FROM factory_worker_codes WHERE prefix=$1 FOR UPDATE`, join.Prefix).
			Scan(&codeID, &hash, &used, &maker, &wrong, &open)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || wrong >= maxWrongPerCode {
			return countWrongCode(ctx, tx, join.Address, "")
		}
		if subtle.ConstantTimeCompare([]byte(hash), []byte(join.CodeHash)) != 1 {
			return countWrongCode(ctx, tx, join.Address, codeID)
		}
		if used != "" {
			// The computer asks again because the answer did not arrive.
			var same bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_worker_keys WHERE worker_id=$1 AND key_hash=$2 AND removed_at IS NULL)`, used, join.KeyHash).Scan(&same); err != nil {
				return err
			}
			if !same || !open {
				return countWrongCode(ctx, tx, join.Address, codeID)
			}
			id = used
			return nil
		}
		if !open {
			return countWrongCode(ctx, tx, join.Address, codeID)
		}
		if id, err = freeWorkerName(ctx, tx, join); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_worker_keys(worker_id,key_hash,created_by) VALUES($1,$2,$3)`, id, join.KeyHash, maker); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE factory_worker_codes SET used_at=clock_timestamp(),worker_id=$2 WHERE id=$1`, codeID, id)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// addressLimited reports whether an address sent too many wrong codes.
func addressLimited(ctx context.Context, tx *sql.Tx, address string) (limited bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_worker_join_tries WHERE scope=$1 AND wrong>=$2 AND started_at>=clock_timestamp()-interval '`+joinTriesWindow+`')`,
		"address "+address, maxWrongPerAddress).Scan(&limited)
	return limited, err
}

// countWrongCode counts a code that does not work, for its sender, for all, and for the waiting code codeID that it began
// like, if there is one. What it answers does not depend on codeID, so nobody learns whether such a code exists.
func countWrongCode(ctx context.Context, tx *sql.Tx, address, codeID string) error {
	// One lock for all makes the count exact, and keeps two senders from waiting for each other.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('factory_worker_join_tries'))`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_worker_join_tries WHERE started_at<clock_timestamp()-interval '`+joinTriesWindow+`'`); err != nil {
		return err
	}
	if limited, err := addressLimited(ctx, tx, address); err != nil {
		return err
	} else if limited {
		return ErrWorkerCodeLimited
	}
	var full bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_worker_join_tries WHERE scope=$1 AND wrong>=$2)`, allAddresses, maxWrongOverAll).Scan(&full); err != nil {
		return err
	}
	if full && codeID == "" {
		// Without a new row, so that many senders cannot fill the table. So from here on an address can send more than
		// maxWrongPerAddress wrong codes, and each gets this same answer.
		return ErrWorkerCodeLimited
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_worker_join_tries(scope,started_at,wrong) VALUES($1,clock_timestamp(),1),($2,clock_timestamp(),1)
 ON CONFLICT(scope) DO UPDATE SET wrong=factory_worker_join_tries.wrong+1`, "address "+address, allAddresses); err != nil {
		return err
	}
	if codeID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_worker_codes SET wrong=wrong+1 WHERE id=$1`, codeID); err != nil {
			return err
		}
	}
	if full {
		return ErrWorkerCodeLimited
	}
	return ErrWorkerCodeRefused
}

// freeWorkerName gives the first computer with a name that name, and the next ones a number. A name that a Worker with the
// shared secret used is taken too: see NameSharedWorker, which takes the same lock.
func freeWorkerName(ctx context.Context, tx *sql.Tx, join WorkerJoin) (string, error) {
	if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_worker_keys IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return "", err
	}
	rows, err := tx.QueryContext(ctx, `SELECT name FROM (
 SELECT lower(worker_id) AS name FROM factory_worker_keys
 UNION SELECT name FROM factory_shared_workers
 UNION SELECT lower(worker_id) FROM factory_rest_attempt_history
 UNION SELECT lower(worker_id) FROM factory_deliveries
 UNION SELECT lower(worker_id) FROM factory_project_check_problems) used
 WHERE name=$1 OR starts_with(name,$1||'-')`, join.Name)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	used := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return "", err
		}
		used[name] = true
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	for i := 1; i <= maxWorkerNameSuffix; i++ {
		name := join.Name
		if i > 1 {
			name = fmt.Sprintf("%s-%d", join.Name, i)
		}
		if !used[name] && !join.Taken[name] {
			return name, nil
		}
	}
	return "", ErrInvalidInput
}

func (s *PostgresStore) WorkerKeyOwner(ctx context.Context, keyHash string) (string, error) {
	var id, stored string
	err := s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return noRow(tx.QueryRowContext(ctx, `SELECT worker_id,key_hash FROM factory_worker_keys WHERE key_hash=$1 AND removed_at IS NULL`, keyHash).Scan(&id, &stored))
	})
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(stored), []byte(keyHash)) != 1 {
		return "", ErrNotFound
	}
	return id, nil
}

func (s *PostgresStore) NameSharedWorker(ctx context.Context, ids []string) (free bool, err error) {
	if len(ids) == 0 {
		return true, nil
	}
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = strings.ToLower(id)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	err = s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		joined := func() (joined bool, err error) {
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_worker_keys WHERE lower(worker_id)=ANY($1))`, names).Scan(&joined)
			return joined, err
		}
		taken, err := joined()
		if err != nil || taken {
			return err
		}
		var known int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM factory_shared_workers WHERE name=ANY($1)`, names).Scan(&known); err != nil {
			return err
		}
		if known < len(names) {
			// Only the first time. A computer that joins chooses its name under this lock, so one of the two is first.
			if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_worker_keys IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return err
			}
			if taken, err = joined(); err != nil || taken {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO factory_shared_workers(name) SELECT unnest($1::text[]) ON CONFLICT DO NOTHING`, names); err != nil {
				return err
			}
		}
		free = true
		return nil
	})
	return free && err == nil, err
}

func (s *PostgresStore) JoinedWorkers(ctx context.Context) ([]JoinedWorker, error) {
	workers := []JoinedWorker{}
	err := s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT worker_id,joined_at FROM factory_worker_keys WHERE removed_at IS NULL ORDER BY worker_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var worker JoinedWorker
			if err := rows.Scan(&worker.ID, &worker.JoinedAt); err != nil {
				return err
			}
			worker.JoinedAt = worker.JoinedAt.UTC()
			workers = append(workers, worker)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return workers, nil
}

func (s *PostgresStore) RemoveJoinedWorker(ctx context.Context, id string) error {
	return s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var removed string
		return noRow(tx.QueryRowContext(ctx, `UPDATE factory_worker_keys SET removed_at=clock_timestamp() WHERE worker_id=$1 AND removed_at IS NULL RETURNING worker_id`, id).Scan(&removed))
	})
}

func (s *PostgresStore) JobsOfWorker(ctx context.Context, id string, jobs []string) ([]string, error) {
	ran := []string{}
	if len(jobs) == 0 {
		return ran, nil
	}
	err := s.workerKeysTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT job_id FROM factory_rest_attempt_history WHERE worker_id=$1 AND job_id=ANY($2)`, id, slices.Clone(jobs))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var job string
			if err := rows.Scan(&job); err != nil {
				return err
			}
			ran = append(ran, job)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return ran, nil
}
