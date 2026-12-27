package restjobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	sqlite "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const sqliteBusyTimeout = 5 * time.Second

// SQLiteStore persists REST jobs across process restarts. Interrupted running
// jobs remain running and require operator reconciliation; they are never
// blindly re-queued because external effects may already have happened.
type SQLiteStore struct {
	sqlFiles
	sqlAssetIDs
	scheduleDirectory
	projectAdmin
	stopPolicy
	db             *sql.DB
	dbPath         string
	config         Config
	mu             sync.Mutex
	recoveryMu     sync.RWMutex
	recoveryNeeded map[string]struct{}
	closed         bool
	dbClosed       bool
	closeCh        chan struct{}
	closeDone      chan struct{}
	closeOnce      sync.Once
	serverLocks    []*os.File

	// interruptedAtOpen is the JSON array of Job IDs found running when the
	// store opened. It never changes, so SQL can read it without recoveryMu;
	// such a Job still running is exactly one in recoveryNeeded.
	interruptedAtOpen string
}

var _ Store = (*SQLiteStore)(nil)
var _ ThreadStore = (*SQLiteStore)(nil)

// OpenSQLiteStore opens a file-backed SQLite database and applies embedded,
// forward-only migrations. The database parent directory must already exist.
func OpenSQLiteStore(path string, config Config) (*SQLiteStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("SQLite database path is empty")
	}
	config, err := validateStoreConfig(config)
	if err != nil {
		return nil, err
	}
	dsn, err := sqliteDSN(path)
	if err != nil {
		return nil, err
	}
	if path != ":memory:" {
		if err := ensurePrivateSQLiteFile(path); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errors.New("open SQLite job store")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &SQLiteStore{db: db, sqlFiles: sqlFiles{db: db, postgres: false}, sqlAssetIDs: sqlAssetIDs{db: db}, dbPath: filepath.Clean(path), config: config, closeCh: make(chan struct{}), closeDone: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, errors.New("SQLite job store is unavailable")
	}
	if err := store.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.backfillScheduleCursors(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := ensureProviderColumn(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	store.recoveryNeeded = make(map[string]struct{})
	recoveryRows, err := db.QueryContext(ctx, `SELECT id FROM factory_jobs WHERE status='running'`)
	if err != nil {
		_ = db.Close()
		return nil, errors.New("read SQLite recovery-needed jobs")
	}
	for recoveryRows.Next() {
		var id string
		if err := recoveryRows.Scan(&id); err != nil {
			_ = recoveryRows.Close()
			_ = db.Close()
			return nil, errors.New("read SQLite recovery-needed jobs")
		}
		store.recoveryNeeded[id] = struct{}{}
	}
	if err := recoveryRows.Err(); err != nil {
		_ = recoveryRows.Close()
		_ = db.Close()
		return nil, errors.New("read SQLite recovery-needed jobs")
	}
	_ = recoveryRows.Close()
	interrupted := make([]string, 0, len(store.recoveryNeeded))
	for id := range store.recoveryNeeded {
		interrupted = append(interrupted, id)
	}
	encoded, err := json.Marshal(interrupted)
	if err != nil {
		_ = db.Close()
		return nil, errors.New("record SQLite recovery-needed jobs")
	}
	store.interruptedAtOpen = string(encoded)
	return store, nil
}

// OpenSQLiteServerStore opens a SQLite store while holding exclusive locks keyed
// by the database file identity and configured path. Hard-link aliases therefore
// share ownership, and replacing the database at its configured path cannot
// bypass a live server's lock. Administrative store openings may continue to use
// OpenSQLiteStore without claiming server ownership.
func OpenSQLiteServerStore(path string, config Config) (*SQLiteStore, error) {
	if path == ":memory:" {
		return nil, errors.New("SQLite server database must be file-backed")
	}
	if _, err := sqliteDSN(path); err != nil {
		return nil, err
	}
	if err := ensurePrivateSQLiteFile(path); err != nil {
		return nil, err
	}
	lockPath, err := sqliteServerLockPath(path)
	if err != nil {
		return nil, errors.New("resolve SQLite server ownership lock")
	}
	pathLockPath, err := sqliteServerPathLockPath(path)
	if err != nil {
		return nil, errors.New("resolve SQLite server path ownership lock")
	}
	locks := make([]*os.File, 0, 2)
	for _, candidate := range []string{lockPath, pathLockPath} {
		if err := ensurePrivateSQLiteFile(candidate); err != nil {
			closeSQLiteServerLocks(locks)
			return nil, errors.New("prepare SQLite server ownership lock")
		}
		lock, err := os.OpenFile(candidate, os.O_RDWR, 0)
		if err != nil {
			closeSQLiteServerLocks(locks)
			return nil, errors.New("open SQLite server ownership lock")
		}
		if err := lockSQLiteServerFile(lock); err != nil {
			_ = lock.Close()
			closeSQLiteServerLocks(locks)
			return nil, errors.New("SQLite database is already owned by another server")
		}
		locks = append(locks, lock)
	}
	store, err := OpenSQLiteStore(path, config)
	if err != nil {
		closeSQLiteServerLocks(locks)
		return nil, err
	}
	store.serverLocks = locks
	return store, nil
}

func sqliteServerPathLockPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheDir) == "" {
		return "", errors.New("private cache directory is unavailable")
	}
	lockDir := filepath.Join(cacheDir, "factory", "sqlite-locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(lockDir, 0o700); err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(filepath.Clean(abs)))
	return filepath.Join(lockDir, "path-"+hex.EncodeToString(key[:])+".lock"), nil
}

func closeSQLiteServerLocks(locks []*os.File) {
	for _, lock := range locks {
		_ = unlockSQLiteServerFile(lock)
	}
}

func ensureProviderColumn(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS factory_job_provider_outcomes (
		job_id TEXT PRIMARY KEY NOT NULL REFERENCES factory_jobs(id),
		provider_json TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`)
	if err != nil {
		return errors.New("initialize SQLite provider outcome schema")
	}
	return nil
}

func sqliteDSN(path string) (string, error) {
	if path == ":memory:" {
		return "file:factory-memory?mode=memory&cache=shared&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate", nil
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("SQLite database path must be absolute")
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil || !info.IsDir() {
		return "", errors.New("SQLite database parent directory is unavailable")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("SQLite database parent directory must be private")
	}
	if existing, err := os.Lstat(path); err == nil {
		if !existing.Mode().IsRegular() || existing.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("SQLite database path must be a regular file")
		}
		if existing.Mode().Perm()&0o077 != 0 {
			return "", errors.New("SQLite database file must be private")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("SQLite database path is unavailable")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("resolve SQLite database path")
	}
	return "file:" + url.PathEscape(abs) + "?mode=rwc&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate", nil
}

func ensurePrivateSQLiteFile(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		if closeErr := file.Close(); closeErr != nil {
			return errors.New("close initialized SQLite database file")
		}
		return nil
	}
	if !errors.Is(err, os.ErrExist) {
		return errors.New("create private SQLite database file")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return errors.New("SQLite database file must be a private regular file")
	}
	return nil
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	files, err := MigrationNames()
	if err != nil || len(files) == 0 {
		return errors.New("SQLite job store migrations are unavailable")
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS factory_schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`); err != nil {
		return errors.New("initialize SQLite migration ledger")
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM factory_schema_migrations`).Scan(&current); err != nil {
		return errors.New("read SQLite migration version")
	}
	if current > len(files) {
		return errors.New("SQLite database schema version is newer than this binary")
	}
	for i, name := range files {
		version := i + 1
		if version <= current {
			var applied string
			if err := s.db.QueryRowContext(ctx, `SELECT name FROM factory_schema_migrations WHERE version=?`, version).Scan(&applied); err != nil || applied != filepath.Base(name) {
				return errors.New("SQLite migration ledger does not match embedded migrations")
			}
			continue
		}
		payload, err := migrationFiles.ReadFile(name)
		if err != nil {
			return errors.New("read SQLite migration")
		}
		if err := s.applyMigration(ctx, version, filepath.Base(name), string(payload)); err != nil {
			return err
		}
	}
	return nil
}

// sqliteForeignKeysOffMarker opens a migration that rebuilds a table. SQLite cannot change
// foreign key enforcement inside a transaction, and dropping a parent table with enforcement on
// cascades deletes into its children, so such a migration runs with enforcement off on its own
// connection and commits only when every foreign key still holds.
const sqliteForeignKeysOffMarker = "-- factory:foreign-keys-off"

func (s *SQLiteStore) applyMigration(ctx context.Context, version int, name, payload string) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return errors.New("begin SQLite migration")
	}
	defer conn.Close()
	rebuild := strings.HasPrefix(payload, sqliteForeignKeysOffMarker)
	if rebuild {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
			return errors.New("begin SQLite migration")
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`) }()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin SQLite migration")
	}
	if _, err := tx.ExecContext(ctx, payload); err != nil {
		_ = tx.Rollback()
		return errors.New("apply SQLite job store migration")
	}
	if rebuild {
		rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
		if err != nil {
			_ = tx.Rollback()
			return errors.New("check SQLite migration foreign keys")
		}
		violation := rows.Next()
		_ = rows.Close()
		if violation || rows.Err() != nil {
			_ = tx.Rollback()
			return errors.New("SQLite migration would break a foreign key")
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_schema_migrations(version,name,applied_at) VALUES(?,?,?)`, version, name, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		_ = tx.Rollback()
		return errors.New("record SQLite migration")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite migration")
	}
	return nil
}

func (s *SQLiteStore) Admit(key string, request Request) (Snapshot, bool, error) {
	return s.AdmitAs(key, legacySharedPrincipalID, request)
}

func (s *SQLiteStore) AdmitAs(key, principalID string, request Request) (Snapshot, bool, error) {
	key, normalized, err := normalizeAdmission(key, request, s.config.MaxTaskBytes)
	if err != nil {
		return Snapshot{}, false, err
	}
	if err := validatePublicAdmissionKey(key); err != nil {
		return Snapshot{}, false, err
	}
	principalID, err = normalizePrincipalID(principalID)
	if err != nil {
		return Snapshot{}, false, err
	}
	if err := s.checkAccepting(); err != nil {
		return Snapshot{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, false, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	var id, raw string
	if normalized.IssueProvenance != nil {
		provenance := normalized.IssueProvenance
		var existingPrincipal string
		err = tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.submitter FROM factory_job_issue_provenance p JOIN factory_jobs j ON j.id=p.job_id WHERE p.tracker=? AND p.source_repository=? AND p.issue_number=? AND p.version=?`, provenance.Tracker, provenance.SourceRepository, provenance.IssueNumber, provenance.Version).Scan(&id, &raw, &existingPrincipal)
		if err == nil && existingPrincipal != principalID {
			return Snapshot{}, false, ErrProvenanceConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Snapshot{}, false, errors.New("read SQLite issue provenance")
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT j.id,j.request_json FROM factory_job_idempotency i JOIN factory_jobs j ON j.id=i.job_id WHERE i.principal_id=? AND i.key=?`, principalID, key).Scan(&id, &raw)
	if err == nil {
		var existing Request
		if json.Unmarshal([]byte(raw), &existing) != nil {
			return Snapshot{}, false, errors.New("SQLite job record is invalid")
		}
		if !sameRequest(existing, normalized) {
			return Snapshot{}, false, ErrIdempotencyConflict
		}
		snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
		if err != nil {
			return Snapshot{}, false, errors.New("read SQLite job record")
		}
		if err := tx.Commit(); err != nil {
			return Snapshot{}, false, errors.New("finish SQLite idempotency lookup")
		}
		return snapshot, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, errors.New("read SQLite idempotency record")
	}
	if normalized.IssueProvenance != nil {
		provenance := normalized.IssueProvenance
		err = tx.QueryRowContext(ctx, `SELECT j.id,j.request_json FROM factory_job_issue_provenance p JOIN factory_jobs j ON j.id=p.job_id WHERE p.tracker=? AND p.source_repository=? AND p.issue_number=? AND p.version=?`, provenance.Tracker, provenance.SourceRepository, provenance.IssueNumber, provenance.Version).Scan(&id, &raw)
		if err == nil {
			var existing Request
			if json.Unmarshal([]byte(raw), &existing) != nil {
				return Snapshot{}, false, errors.New("SQLite job record is invalid")
			}
			if !sameRequest(existing, normalized) {
				return Snapshot{}, false, ErrProvenanceConflict
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_idempotency(principal_id,key,job_id,request_json) VALUES(?,?,?,?)`, principalID, key, id, raw); err != nil {
				var sqliteErr *sqlite.Error
				if errors.As(err, &sqliteErr) && sqliteErr.Code() == 19 {
					return Snapshot{}, false, ErrIdempotencyConflict
				}
				return Snapshot{}, false, errors.New("persist SQLite idempotency key")
			}
			snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
			if err != nil {
				return Snapshot{}, false, errors.New("read SQLite job record")
			}
			if err := tx.Commit(); err != nil {
				return Snapshot{}, false, errors.New("finish SQLite provenance lookup")
			}
			return snapshot, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Snapshot{}, false, errors.New("read SQLite issue provenance")
		}
	}
	if err := checkQueueCapacityTx(ctx, tx, s.config); err != nil {
		return Snapshot{}, false, err
	}
	id, err = newJobID()
	if err != nil {
		return Snapshot{}, false, errors.New("create SQLite job identifier")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return Snapshot{}, false, errors.New("allocate SQLite queue position")
	}
	now := time.Now().UTC()
	requestJSON, err := json.Marshal(normalized)
	if err != nil {
		return Snapshot{}, false, ErrInvalidInput
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,history_truncated,submitter) VALUES(?,?,?,?,?,?,0,?)`, id, string(requestJSON), StatusQueued, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), sequence, principalID); err != nil {
		return Snapshot{}, false, errors.New("persist SQLite job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_idempotency(principal_id,key,job_id,request_json) VALUES(?,?,?,?)`, principalID, key, id, string(requestJSON)); err != nil {
		return Snapshot{}, false, errors.New("persist SQLite idempotency key")
	}
	if normalized.IssueProvenance != nil {
		provenance := normalized.IssueProvenance
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_issue_provenance(tracker,source_repository,issue_number,version,job_id) VALUES(?,?,?,?,?)`, provenance.Tracker, provenance.SourceRepository, provenance.IssueNumber, provenance.Version, id); err != nil {
			var sqliteErr *sqlite.Error
			if errors.As(err, &sqliteErr) && sqliteErr.Code() == 19 {
				return Snapshot{}, false, ErrProvenanceConflict
			}
			return Snapshot{}, false, errors.New("persist SQLite issue provenance")
		}
	}
	if err := insertEvent(ctx, tx, id, "queued", "Job admitted", now, s.config.MaxEventsPerJob); err != nil {
		return Snapshot{}, false, errors.New("persist SQLite admission history")
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, false, errors.New("commit SQLite job admission")
	}
	return Snapshot{ID: id, Submitter: principalID, Request: normalized, Status: StatusQueued, CreatedAt: now, UpdatedAt: now}, false, nil
}

// AdmitThreadAs atomically persists a Thread and its initial queued Job. Thread
// idempotency keys use their own principal-scoped namespace.
func (s *SQLiteStore) AdmitThreadAs(idempotencyKey, principalID string, request Request) (ThreadSnapshot, bool, error) {
	key, normalized, err := normalizeAdmission(idempotencyKey, request, s.config.MaxTaskBytes)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := validatePublicAdmissionKey(key); err != nil {
		return ThreadSnapshot{}, false, err
	}
	if normalized.Issue != nil || normalized.IssueProvenance != nil {
		return ThreadSnapshot{}, false, ErrInvalidInput
	}
	principalID, err = normalizePrincipalID(principalID)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	if err := s.checkAccepting(); err != nil {
		return ThreadSnapshot{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()

	var threadID, raw string
	err = tx.QueryRowContext(ctx, `SELECT thread_id,request_json FROM factory_thread_idempotency WHERE principal_id=? AND key=?`, principalID, key).Scan(&threadID, &raw)
	if err == nil {
		var existing Request
		if json.Unmarshal([]byte(raw), &existing) != nil {
			return ThreadSnapshot{}, false, errors.New("SQLite Thread record is invalid")
		}
		if !sameRequest(existing, normalized) {
			return ThreadSnapshot{}, false, ErrIdempotencyConflict
		}
		snapshot, err := s.threadSnapshotTx(ctx, tx, threadID, "")
		if err != nil {
			return ThreadSnapshot{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return ThreadSnapshot{}, false, errors.New("finish SQLite Thread idempotency lookup")
		}
		return snapshot, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ThreadSnapshot{}, false, errors.New("read SQLite Thread idempotency record")
	}

	if err := checkQueueCapacityTx(ctx, tx, s.config); err != nil {
		return ThreadSnapshot{}, false, err
	}

	threadID, err = newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("create SQLite Thread identifier")
	}
	jobID, err := newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, errors.New("create SQLite job identifier")
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, sqliteNextSequenceSQL).Scan(&sequence); err != nil {
		return ThreadSnapshot{}, false, errors.New("allocate SQLite queue position")
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	requestJSON, err := json.Marshal(normalized)
	if err != nil {
		return ThreadSnapshot{}, false, ErrInvalidInput
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,history_truncated,submitter) VALUES(?,?,?,?,?,?,0,?)`, jobID, string(requestJSON), StatusQueued, stamp, stamp, sequence, principalID); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES(?,?,?,?)`, threadID, principalID, stamp, jobID); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES(?,?,1,?)`, threadID, jobID, stamp); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist initial SQLite Thread membership")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_idempotency(principal_id,key,thread_id,request_json) VALUES(?,?,?,?)`, principalID, key, threadID, string(requestJSON)); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread idempotency key")
	}
	if err := insertEvent(ctx, tx, jobID, "queued", "Job admitted", now, s.config.MaxEventsPerJob); err != nil {
		return ThreadSnapshot{}, false, errors.New("persist SQLite Thread admission history")
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, false, errors.New("commit SQLite Thread admission")
	}
	return ThreadSnapshot{
		Thread: Thread{ID: threadID, Submitter: principalID, CreatedAt: now, UpdatedAt: now, JobIDs: []string{jobID}, Status: ThreadStatusInProgress},
		Jobs:   []Snapshot{{ID: jobID, Submitter: principalID, Request: normalized, Status: StatusQueued, CreatedAt: now, UpdatedAt: now}},
	}, false, nil
}

// GetThread returns a defensive snapshot of a retained SQLite Thread.
func (s *SQLiteStore) GetThread(id string) (ThreadSnapshot, error) {
	return s.getThread(id, "")
}

// GetThreadForPrincipal returns a Thread principalID holds; see HoldsThread. Any
// other Thread, or a missing one, is the same not-found result.
func (s *SQLiteStore) GetThreadForPrincipal(id, principalID string) (ThreadSnapshot, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	return s.getThread(id, principalID)
}

func (s *SQLiteStore) getThread(id, principalID string) (ThreadSnapshot, error) {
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
	snapshot, err := s.threadSnapshotTx(ctx, tx, id, principalID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return ThreadSnapshot{}, errors.New("finish SQLite Thread read")
	}
	return snapshot, nil
}

// ClaimNext is an unfenced single-process/admin compatibility claim. It does
// not create worker ownership state and must never be used by distributed
// workers. Use ClaimNextAttempt for worker execution.
func (s *SQLiteStore) ClaimNext() (Snapshot, error) {
	claim, err := s.claimNext(false)
	return claim.Job, err
}

func (s *SQLiteStore) ClaimNextAttempt() (AttemptClaim, error) {
	return s.claimNext(true)
}

func (s *SQLiteStore) claimNext(attemptAware bool) (AttemptClaim, error) {
	if err := s.checkAccepting(); err != nil {
		return AttemptClaim{}, err
	}
	var token string
	var err error
	if attemptAware {
		token, err = newOwnerToken()
		if err != nil {
			return AttemptClaim{}, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AttemptClaim{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM factory_jobs WHERE status='running'`)
	if err != nil {
		return AttemptClaim{}, errors.New("read SQLite worker capacity")
	}
	s.recoveryMu.RLock()
	running := 0
	for rows.Next() {
		var runningID string
		if err := rows.Scan(&runningID); err != nil {
			s.recoveryMu.RUnlock()
			_ = rows.Close()
			return AttemptClaim{}, errors.New("read SQLite worker capacity")
		}
		if _, interrupted := s.recoveryNeeded[runningID]; !interrupted {
			running++
		}
	}
	rowsErr := rows.Err()
	s.recoveryMu.RUnlock()
	_ = rows.Close()
	if rowsErr != nil {
		return AttemptClaim{}, errors.New("read SQLite worker capacity")
	}
	if running >= s.config.MaxConcurrentJobs {
		return AttemptClaim{}, ErrNoWorkerSlots
	}
	// Runs start in this process here, and never in a sandbox.
	id, err := s.nextRun(ctx, tx, s, false, func(after int64) (id string, sequence int64, err error) {
		err = tx.QueryRowContext(ctx, `SELECT id,queue_sequence FROM factory_jobs WHERE status='queued' AND queue_sequence>? ORDER BY queue_sequence LIMIT 1`, after).Scan(&id, &sequence)
		return id, sequence, err
	})
	if errors.Is(err, sql.ErrNoRows) {
		// Runs that nextRun ended stay ended.
		if err := tx.Commit(); err != nil {
			return AttemptClaim{}, errors.New("commit SQLite job claim")
		}
		return AttemptClaim{}, ErrNoQueuedJobs
	}
	if err != nil {
		return AttemptClaim{}, errors.New("read SQLite queue")
	}
	now := time.Now().UTC()
	var generation int64
	if attemptAware {
		if err := tx.QueryRowContext(ctx, `SELECT generation FROM factory_worker_ownership WHERE job_id=?`, id).Scan(&generation); errors.Is(err, sql.ErrNoRows) {
			generation = 0
		} else if err != nil {
			return AttemptClaim{}, errors.New("read SQLite worker generation")
		}
		if generation == int64(^uint64(0)>>1) {
			return AttemptClaim{}, ErrInvalidTransition
		}
		generation++
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='running',updated_at=? WHERE id=? AND status='queued'`, now.Format(time.RFC3339Nano), id)
	if err != nil {
		return AttemptClaim{}, errors.New("claim SQLite job")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return AttemptClaim{}, ErrNoWorkerSlots
	}
	if attemptAware {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_worker_ownership(job_id,owner_token,generation,acquired_at,lease_until,worker_id,boot_id) VALUES(?,?,?,?,?,?,?) ON CONFLICT(job_id) DO UPDATE SET owner_token=excluded.owner_token,generation=excluded.generation,acquired_at=excluded.acquired_at,lease_until=excluded.lease_until,worker_id=excluded.worker_id,boot_id=excluded.boot_id`, id, token, generation, now.Format(time.RFC3339Nano), now.Add(attemptLeaseDuration).Format(time.RFC3339Nano), "worker-local", "boot-local"); err != nil {
			return AttemptClaim{}, errors.New("record SQLite worker ownership")
		}
	}
	if err := insertEvent(ctx, tx, id, "running", "Job started", now, s.config.MaxEventsPerJob); err != nil {
		return AttemptClaim{}, errors.New("record SQLite job start")
	}
	snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
	if err != nil {
		return AttemptClaim{}, errors.New("read claimed SQLite job")
	}
	if err := s.claimComments(ctx, tx, &snapshot, false, false); err != nil {
		return AttemptClaim{}, err
	}
	if err := tx.Commit(); err != nil {
		return AttemptClaim{}, errors.New("commit SQLite job claim")
	}
	claim := AttemptClaim{Job: snapshot}
	if attemptAware {
		claim.Harness = s.config.LocalHarness
		claim.Attempt = AttemptHandle{JobID: id, Generation: generation, OwnerToken: token}
	}
	return claim, nil
}

// WaitClaim is an unfenced single-process/admin compatibility API. It must
// never be used by distributed workers; use WaitClaimAttempt instead.
func (s *SQLiteStore) WaitClaim(ctx context.Context) (Snapshot, error) {
	claim, err := s.waitClaim(ctx, false)
	return claim.Job, err
}

func (s *SQLiteStore) WaitClaimAttempt(ctx context.Context) (AttemptClaim, error) {
	return s.waitClaim(ctx, true)
}

func (s *SQLiteStore) waitClaim(ctx context.Context, attemptAware bool) (AttemptClaim, error) {
	if ctx == nil {
		return AttemptClaim{}, ErrInvalidInput
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return AttemptClaim{}, err
		}
		claim, err := s.claimNext(attemptAware)
		if err == nil {
			return claim, nil
		}
		if !errors.Is(err, ErrNoQueuedJobs) && !errors.Is(err, ErrNoWorkerSlots) {
			return AttemptClaim{}, err
		}
		select {
		case <-ctx.Done():
			return AttemptClaim{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *SQLiteStore) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.closeCh)
		s.mu.Unlock()
		defer close(s.closeDone)
		go func() {
			select {
			case <-s.closeDone:
			case <-time.After(sqliteBusyTimeout):
				_ = s.db.Close()
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
		defer cancel()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM factory_jobs WHERE status='queued' ORDER BY queue_sequence`)
		if err != nil {
			_ = tx.Rollback()
			return
		}
		var queued []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				return
			}
			queued = append(queued, id)
		}
		if rows.Err() != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return
		}
		_ = rows.Close()
		for _, id := range queued {
			now := time.Now().UTC()
			threadID, priorStatus, transitionErr := s.sqliteThreadDoneTransition(ctx, tx, id)
			if transitionErr != nil {
				_ = tx.Rollback()
				return
			}
			if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='canceled', updated_at=? WHERE id=? AND status='queued'`, now.Format(time.RFC3339Nano), id); err != nil {
				_ = tx.Rollback()
				return
			}
			if err := insertEvent(ctx, tx, id, string(StatusCanceled), "Manager closed before job started", now, s.config.MaxEventsPerJob); err != nil {
				_ = tx.Rollback()
				return
			}
			if transitionErr := s.recordSQLiteDoneTransition(ctx, tx, id, threadID, priorStatus, now); transitionErr != nil {
				_ = tx.Rollback()
				return
			}
		}
		_ = tx.Commit()
	})
	<-s.closeDone
}

func (s *SQLiteStore) CloseStore() error {
	s.Close()
	s.mu.Lock()
	if s.dbClosed {
		s.mu.Unlock()
		return nil
	}
	s.dbClosed = true
	locks := s.serverLocks
	s.serverLocks = nil
	s.mu.Unlock()
	dbErr := s.db.Close()
	var lockErr error
	for _, lock := range locks {
		if err := unlockSQLiteServerFile(lock); err != nil && lockErr == nil {
			lockErr = err
		}
	}
	if dbErr != nil {
		return dbErr
	}
	return lockErr
}

func validateProviderAttempt(attempt ProviderAttempt) error {
	if attempt.Generation < 0 || !ValidProviderRepository(attempt.Provider, attempt.Repository) || attempt.Branch == "" || attempt.Commit == "" || len(attempt.Commit) > 64 {
		return ErrInvalidInput
	}
	return nil
}

func (s *SQLiteStore) hasWorkerOwnershipTx(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_worker_ownership WHERE job_id=?`, id).Scan(&count); err != nil {
		return false, errors.New("read SQLite worker ownership")
	}
	return count != 0, nil
}

func (s *SQLiteStore) checkAttemptTx(ctx context.Context, tx *sql.Tx, attempt AttemptHandle) error {
	if !validAttemptHandle(attempt) {
		return ErrInvalidInput
	}
	var status, owner string
	var generation int64
	var leaseUntil sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT j.status,COALESCE(o.generation,0),COALESCE(o.owner_token,''),o.lease_until FROM factory_jobs j LEFT JOIN factory_worker_ownership o ON o.job_id=j.id WHERE j.id=?`, attempt.JobID).Scan(&status, &generation, &owner, &leaseUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return errors.New("read SQLite worker ownership")
	}
	if status != string(StatusRunning) || generation != attempt.Generation || owner != attempt.OwnerToken || !leaseUntil.Valid {
		return ErrStaleAttempt
	}
	leaseTime, err := time.Parse(time.RFC3339Nano, leaseUntil.String)
	if err != nil || !time.Now().UTC().Before(leaseTime) {
		return ErrStaleAttempt
	}
	s.recoveryMu.RLock()
	_, interrupted := s.recoveryNeeded[attempt.JobID]
	s.recoveryMu.RUnlock()
	if interrupted {
		return ErrStaleAttempt
	}
	return nil
}

func (s *SQLiteStore) beginAttemptTx(attempt AttemptHandle) (*sql.Tx, context.Context, context.CancelFunc, error) {
	if err := s.checkOpen(); err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		cancel()
		return nil, nil, nil, errors.New("SQLite job store unavailable")
	}
	if err := s.checkAttemptTx(ctx, tx, attempt); err != nil {
		_ = tx.Rollback()
		cancel()
		return nil, nil, nil, err
	}
	return tx, ctx, cancel, nil
}

func (s *SQLiteStore) HeartbeatAttempt(attempt AttemptHandle) error {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	var persistedLease string
	if err := tx.QueryRowContext(ctx, `SELECT lease_until FROM factory_worker_ownership WHERE job_id=? AND generation=? AND owner_token=?`, attempt.JobID, attempt.Generation, attempt.OwnerToken).Scan(&persistedLease); err != nil {
		return ErrStaleAttempt
	}
	leaseTime, err := time.Parse(time.RFC3339Nano, persistedLease)
	if err != nil {
		return ErrStaleAttempt
	}
	now := time.Now().UTC()
	if !now.Before(leaseTime) {
		return ErrStaleAttempt
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_worker_ownership SET lease_until=? WHERE job_id=? AND generation=? AND owner_token=? AND lease_until=? AND EXISTS(SELECT 1 FROM factory_jobs WHERE id=? AND status='running')`, now.Add(attemptLeaseDuration).Format(time.RFC3339Nano), attempt.JobID, attempt.Generation, attempt.OwnerToken, persistedLease, attempt.JobID)
	if err != nil {
		return errors.New("renew SQLite worker lease")
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return ErrStaleAttempt
	}
	return tx.Commit()
}

func (s *SQLiteStore) SetAttemptIdentity(attempt AttemptHandle) error {
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE factory_worker_ownership SET worker_id=?,boot_id=? WHERE job_id=? AND generation=? AND owner_token=?`, defaultWorkerLabel(attempt.WorkerID), defaultWorkerLabel(attempt.BootID), attempt.JobID, attempt.Generation, attempt.OwnerToken); err != nil {
		return errors.New("record SQLite worker identity")
	}
	return tx.Commit()
}

func (s *SQLiteStore) RecordProgressForAttempt(attempt AttemptHandle, progress ProgressSummary) error {
	if !validProgress(progress) {
		return ErrInvalidInput
	}
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if attempt.WorkerID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_worker_ownership SET worker_id=?,boot_id=? WHERE job_id=? AND generation=? AND owner_token=?`, attempt.WorkerID, attempt.BootID, attempt.JobID, attempt.Generation, attempt.OwnerToken); err != nil {
			return errors.New("record SQLite worker identity")
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_progress(job_id,stage,state,updated_at) VALUES(?,?,?,?) ON CONFLICT(job_id) DO UPDATE SET stage=excluded.stage,state=excluded.state,updated_at=excluded.updated_at`, attempt.JobID, progress.Stage, progress.State, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return errors.New("record SQLite stage progress")
	}
	return tx.Commit()
}

func (s *SQLiteStore) AddEventForAttempt(attempt AttemptHandle, eventType, message string) error {
	eventType, message = strings.TrimSpace(eventType), strings.TrimSpace(message)
	if !validAttemptHandle(attempt) || !validText(eventType, 1, 64, false) || !validText(message, 0, maxEventBytes, true) {
		return ErrInvalidInput
	}
	tx, ctx, cancel, err := s.beginAttemptTx(attempt)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=? WHERE id=? AND status='running' AND EXISTS(SELECT 1 FROM factory_worker_ownership WHERE job_id=? AND generation=? AND owner_token=?)`, now.Format(time.RFC3339Nano), attempt.JobID, attempt.JobID, attempt.Generation, attempt.OwnerToken); err != nil {
		return errors.New("update SQLite job event")
	}
	if err := insertEvent(ctx, tx, attempt.JobID, eventType, message, now, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite job event")
	}
	return tx.Commit()
}

func (s *SQLiteStore) RecordProviderAttemptForAttempt(handle AttemptHandle, attempt ProviderAttempt) error {
	if !validAttemptHandle(handle) || attempt.Generation != handle.Generation || validateProviderAttempt(attempt) != nil || attempt.Branch != "factory/job/"+handle.JobID || !validCommitID(attempt.Commit) {
		return ErrInvalidInput
	}
	encoded, err := json.Marshal(attempt)
	if err != nil {
		return ErrInvalidInput
	}
	tx, ctx, cancel, err := s.beginAttemptTx(handle)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := rejectReplyWrite(ctx, tx, handle.JobID); err != nil {
		return err
	}
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, handle.JobID).Scan(&existing)
	if err == nil {
		if existing != string(encoded) {
			return ErrInvalidTransition
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read SQLite provider attempt")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_provider_attempts(job_id,attempt_json,updated_at) SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM factory_jobs j JOIN factory_worker_ownership o ON o.job_id=j.id WHERE j.id=? AND j.status='running' AND o.generation=? AND o.owner_token=?)`, handle.JobID, string(encoded), now, handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("record SQLite provider attempt")
	}
	return tx.Commit()
}

func (s *SQLiteStore) MarkProviderAttemptUncertainForAttempt(handle AttemptHandle) error {
	tx, ctx, cancel, err := s.beginAttemptTx(handle)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	var encoded string
	if err := tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, handle.JobID).Scan(&encoded); errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidTransition
	} else if err != nil {
		return errors.New("read SQLite provider attempt")
	}
	var attempt ProviderAttempt
	if json.Unmarshal([]byte(encoded), &attempt) != nil || validateProviderAttempt(attempt) != nil || attempt.Branch != "factory/job/"+handle.JobID || !validCommitID(attempt.Commit) {
		return errors.New("SQLite provider attempt is invalid")
	}
	attempt.Uncertain = true
	encodedBytes, _ := json.Marshal(attempt)
	if _, err := tx.ExecContext(ctx, `UPDATE factory_job_provider_attempts SET attempt_json=?,updated_at=? WHERE job_id=? AND EXISTS(SELECT 1 FROM factory_jobs j JOIN factory_worker_ownership o ON o.job_id=j.id WHERE j.id=? AND j.status='running' AND o.generation=? AND o.owner_token=?)`, string(encodedBytes), time.Now().UTC().Format(time.RFC3339Nano), handle.JobID, handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("mark SQLite provider attempt uncertain")
	}
	return tx.Commit()
}

func (s *SQLiteStore) RecordProviderOutcomeForAttempt(handle AttemptHandle, outcome ProviderOutcome) error {
	if !validAttemptHandle(handle) || validateProviderOutcome(outcome) != nil {
		return ErrInvalidInput
	}
	encoded, err := json.Marshal(outcome)
	if err != nil {
		return ErrInvalidInput
	}
	tx, ctx, cancel, err := s.beginAttemptTx(handle)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := rejectReplyWrite(ctx, tx, handle.JobID); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_provider_outcomes(job_id,provider_json,updated_at) SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM factory_jobs j JOIN factory_worker_ownership o ON o.job_id=j.id WHERE j.id=? AND j.status='running' AND o.generation=? AND o.owner_token=?) ON CONFLICT(job_id) DO UPDATE SET provider_json=excluded.provider_json,updated_at=excluded.updated_at`, handle.JobID, string(encoded), now, handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("record SQLite provider outcome")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=? WHERE id=? AND status='running' AND EXISTS(SELECT 1 FROM factory_worker_ownership WHERE job_id=? AND generation=? AND owner_token=?)`, now, handle.JobID, handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("update SQLite job timestamp")
	}
	return tx.Commit()
}

func (s *SQLiteStore) RecordVerificationEvidenceForAttempt(handle AttemptHandle, evidence VerificationEvidence) error {
	if !validAttemptHandle(handle) || validateVerificationEvidence(evidence) != nil {
		return ErrInvalidInput
	}
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return ErrInvalidInput
	}
	tx, ctx, cancel, err := s.beginAttemptTx(handle)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if invalidReplyEvidence(evidence) {
		if err := rejectReplyWrite(ctx, tx, handle.JobID); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM factory_jobs j JOIN factory_worker_ownership o ON o.job_id=j.id WHERE j.id=? AND j.status='running' AND o.generation=? AND o.owner_token=?) ON CONFLICT(job_id) DO UPDATE SET evidence_json=excluded.evidence_json,updated_at=excluded.updated_at`, handle.JobID, string(encoded), now, handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("record SQLite verification evidence")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=? WHERE id=? AND status='running' AND EXISTS(SELECT 1 FROM factory_worker_ownership WHERE job_id=? AND generation=? AND owner_token=?)`, now, handle.JobID, handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("update SQLite job timestamp")
	}
	return tx.Commit()
}

func (s *SQLiteStore) FinishAttempt(handle AttemptHandle, status Status) error {
	if !validAttemptHandle(handle) || !status.Terminal() {
		return ErrInvalidTransition
	}
	tx, ctx, cancel, err := s.beginAttemptTx(handle)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	threadID, priorStatus, err := s.sqliteThreadDoneTransition(ctx, tx, handle.JobID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status=?,cancellation_requested=0,updated_at=? WHERE id=? AND status='running' AND EXISTS(SELECT 1 FROM factory_worker_ownership WHERE job_id=? AND generation=? AND owner_token=?)`, status, now.Format(time.RFC3339Nano), handle.JobID, handle.JobID, handle.Generation, handle.OwnerToken)
	if err != nil {
		return fmt.Errorf("finish SQLite job: %w", err)
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return ErrStaleAttempt
	}
	if err := settleSendingTx(ctx, tx, handle.JobID); err != nil {
		return err
	}
	if err := insertEvent(ctx, tx, handle.JobID, string(status), "Job finished", now, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite job completion")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_worker_ownership SET lease_until=? WHERE job_id=? AND generation=? AND owner_token=?`, now.Format(time.RFC3339Nano), handle.JobID, handle.Generation, handle.OwnerToken); err != nil {
		return errors.New("release SQLite worker ownership")
	}
	if err := s.recordSQLiteDoneTransition(ctx, tx, handle.JobID, threadID, priorStatus, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) RecordProviderAttempt(id string, attempt ProviderAttempt) error {
	if err := validateProviderAttempt(attempt); err != nil || attempt.Branch != "factory/job/"+id || !validCommitID(attempt.Commit) {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	encoded, err := json.Marshal(attempt)
	if err != nil {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if err := rejectReplyWrite(ctx, tx, id); err != nil {
		return err
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	owned, err := s.hasWorkerOwnershipTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if owned {
		return ErrStaleAttempt
	}
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, id).Scan(&existing)
	if err == nil {
		if existing != string(encoded) {
			return ErrInvalidTransition
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read SQLite provider attempt")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_provider_attempts(job_id,attempt_json,updated_at) VALUES(?,?,?)`, id, string(encoded), now); err != nil {
		return errors.New("record SQLite provider attempt")
	}
	return tx.Commit()
}

func validCommitID(value string) bool {
	return len(value) >= 7 && len(value) <= 64 && strings.Trim(value, "0123456789abcdefABCDEF") == ""
}

func (s *SQLiteStore) MarkProviderAttemptUncertain(id string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	var attempt ProviderAttempt
	var status, encoded string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	owned, err := s.hasWorkerOwnershipTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if owned {
		return ErrStaleAttempt
	}
	if err := tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, id).Scan(&encoded); errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidTransition
	} else if err != nil {
		return errors.New("read SQLite provider attempt")
	}
	if json.Unmarshal([]byte(encoded), &attempt) != nil || validateProviderAttempt(attempt) != nil || attempt.Branch != "factory/job/"+id || !validCommitID(attempt.Commit) {
		return errors.New("SQLite provider attempt is invalid")
	}
	attempt.Uncertain = true
	encodedBytes, _ := json.Marshal(attempt)
	if _, err := tx.ExecContext(ctx, `UPDATE factory_job_provider_attempts SET attempt_json=?,updated_at=? WHERE job_id=?`, string(encodedBytes), time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
		return errors.New("mark SQLite provider attempt uncertain")
	}
	return tx.Commit()
}

func (s *SQLiteStore) ReadRecoveryNeeded(ctx context.Context, id string) (Status, bool, error) {
	if err := s.checkOpen(); err != nil {
		return "", false, err
	}
	// A startup marker can only be removed after a terminal state commits.
	// Read it first so a concurrent resolution cannot hide it for a running row.
	interrupted := s.RecoveryNeeded(id)
	var status Status
	if err := s.db.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	} else if err != nil {
		return "", false, errors.New("read SQLite job recovery state")
	}
	return status, status == StatusRunning && interrupted, nil
}

func (s *SQLiteStore) RecoveryNeeded(id string) bool {
	s.recoveryMu.RLock()
	defer s.recoveryMu.RUnlock()
	_, needed := s.recoveryNeeded[id]
	return needed
}

// ReadProviderRecovery returns job and provider evidence from one SQLite read
// transaction. SQLite's transaction snapshot keeps the separate row reads
// consistent while concurrent workers update the job.
func (s *SQLiteStore) ReadProviderRecovery(id string) (ProviderRecoveryRead, error) {
	if err := s.checkOpen(); err != nil {
		return ProviderRecoveryRead{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProviderRecoveryRead{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ProviderRecoveryRead{}, ErrNotFound
	}
	if err != nil {
		return ProviderRecoveryRead{}, errors.New("read SQLite job")
	}
	if err := s.loadSnapshotSummariesFrom(ctx, tx, &snapshot); err != nil {
		return ProviderRecoveryRead{}, err
	}
	var attemptJSON string
	if err := tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, id).Scan(&attemptJSON); errors.Is(err, sql.ErrNoRows) {
		return ProviderRecoveryRead{}, ErrProviderRecoveryUnavailable
	} else if err != nil {
		return ProviderRecoveryRead{}, errors.New("read SQLite provider attempt")
	}
	var result ProviderRecoveryRead
	result.Snapshot = snapshot
	if json.Unmarshal([]byte(attemptJSON), &result.Attempt) != nil || validateProviderAttempt(result.Attempt) != nil || result.Attempt.Branch != "factory/job/"+id || !validCommitID(result.Attempt.Commit) {
		return ProviderRecoveryRead{}, ErrInvalidProviderRecovery
	}
	var observationJSON string
	if err := tx.QueryRowContext(ctx, `SELECT observation_json FROM factory_job_provider_observations WHERE job_id=?`, id).Scan(&observationJSON); err == nil {
		var observation ProviderObservation
		if json.Unmarshal([]byte(observationJSON), &observation) != nil || validateProviderOutcome(observation.Outcome) != nil || observation.ObservedAt.IsZero() {
			return ProviderRecoveryRead{}, ErrInvalidProviderRecovery
		}
		result.Observation = &observation
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ProviderRecoveryRead{}, errors.New("read SQLite provider observation")
	}
	if err := tx.Commit(); err != nil {
		return ProviderRecoveryRead{}, errors.New("read SQLite provider recovery")
	}
	return result, nil
}

func (s *SQLiteStore) ProviderAttempt(id string) (ProviderAttempt, error) {
	if err := s.checkOpen(); err != nil {
		return ProviderAttempt{}, err
	}
	var encoded string
	if err := s.db.QueryRow(`SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, id).Scan(&encoded); errors.Is(err, sql.ErrNoRows) {
		var exists int
		if queryErr := s.db.QueryRow(`SELECT COUNT(*) FROM factory_jobs WHERE id=?`, id).Scan(&exists); queryErr != nil {
			return ProviderAttempt{}, errors.New("read SQLite provider attempt")
		}
		if exists == 0 {
			return ProviderAttempt{}, ErrNotFound
		}
		return ProviderAttempt{}, ErrInvalidTransition
	} else if err != nil {
		return ProviderAttempt{}, errors.New("read SQLite provider attempt")
	}
	var attempt ProviderAttempt
	if json.Unmarshal([]byte(encoded), &attempt) != nil || validateProviderAttempt(attempt) != nil || attempt.Branch != "factory/job/"+id || !validCommitID(attempt.Commit) {
		return ProviderAttempt{}, errors.New("SQLite provider attempt is invalid")
	}
	return attempt, nil
}

// ProviderObservation returns the durable read-only provider observation for a job.
func (s *SQLiteStore) ProviderObservation(id string) (ProviderObservation, error) {
	if err := s.checkOpen(); err != nil {
		return ProviderObservation{}, err
	}
	var encoded string
	if err := s.db.QueryRow(`SELECT observation_json FROM factory_job_provider_observations WHERE job_id=?`, id).Scan(&encoded); errors.Is(err, sql.ErrNoRows) {
		var exists int
		if queryErr := s.db.QueryRow(`SELECT COUNT(*) FROM factory_jobs WHERE id=?`, id).Scan(&exists); queryErr != nil {
			return ProviderObservation{}, errors.New("read SQLite provider observation")
		}
		if exists == 0 {
			return ProviderObservation{}, ErrNotFound
		}
		return ProviderObservation{}, ErrInvalidTransition
	} else if err != nil {
		return ProviderObservation{}, errors.New("read SQLite provider observation")
	}
	var observation ProviderObservation
	if json.Unmarshal([]byte(encoded), &observation) != nil || validateProviderOutcome(observation.Outcome) != nil || observation.ObservedAt.IsZero() {
		return ProviderObservation{}, errors.New("SQLite provider observation is invalid")
	}
	return observation, nil
}

// ReconcileProviderOutcome remains for source compatibility. A read-only lookup
// does not prove that an earlier provider write is quiescent.
func (s *SQLiteStore) ReconcileProviderOutcome(string, ProviderOutcome) error {
	return ErrInvalidTransition
}

// ObserveProviderOutcome atomically stores an exact read-only observation and
// its audit event without changing job status or provider outcome.
func (s *SQLiteStore) ObserveProviderOutcome(id string, outcome ProviderOutcome) error {
	if validateProviderOutcome(outcome) != nil {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	if status != string(StatusFailed) && status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	_, interrupted := s.recoveryNeeded[id]
	if status == string(StatusRunning) && !interrupted {
		return ErrInvalidTransition
	}
	var attemptJSON string
	if err := tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=?`, id).Scan(&attemptJSON); errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidTransition
	} else if err != nil {
		return errors.New("read SQLite provider attempt")
	}
	var attempt ProviderAttempt
	if json.Unmarshal([]byte(attemptJSON), &attempt) != nil || validateProviderAttempt(attempt) != nil || attempt.Branch != "factory/job/"+id || !validCommitID(attempt.Commit) {
		return ErrInvalidInput
	}
	if outcome.Provider != attempt.Provider || outcome.Repository != attempt.Repository || outcome.Branch != attempt.Branch || outcome.Commit != attempt.Commit {
		return ErrInvalidInput
	}
	var existingJSON string
	if err := tx.QueryRowContext(ctx, `SELECT observation_json FROM factory_job_provider_observations WHERE job_id=?`, id).Scan(&existingJSON); err == nil {
		var existing ProviderObservation
		if json.Unmarshal([]byte(existingJSON), &existing) != nil || validateProviderOutcome(existing.Outcome) != nil || existing.ObservedAt.IsZero() {
			return errors.New("SQLite provider observation is invalid")
		}
		if existing.Outcome != outcome {
			return ErrInvalidTransition
		}
		return tx.Commit()
	} else if !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read SQLite provider observation")
	}
	now := time.Now().UTC()
	observation := ProviderObservation{Outcome: outcome, ObservedAt: now}
	encoded, err := json.Marshal(observation)
	if err != nil {
		return ErrInvalidInput
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_provider_observations(job_id,observation_json) VALUES(?,?)`, id, string(encoded)); err != nil {
		return errors.New("record SQLite provider observation")
	}
	if err := insertEvent(ctx, tx, id, "provider_observed", "Matching pull request observed; outcome unresolved", now, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite provider observation audit event")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite provider observation")
	}
	return nil
}

func (s *SQLiteStore) RecordProviderOutcome(id string, outcome ProviderOutcome) error {
	if err := validateProviderOutcome(outcome); err != nil {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	encoded, err := json.Marshal(outcome)
	if err != nil {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if err := rejectReplyWrite(ctx, tx, id); err != nil {
		return err
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	owned, err := s.hasWorkerOwnershipTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if owned {
		return ErrStaleAttempt
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_provider_outcomes(job_id,provider_json,updated_at) VALUES(?,?,?) ON CONFLICT(job_id) DO UPDATE SET provider_json=excluded.provider_json,updated_at=excluded.updated_at`, id, string(encoded), now); err != nil {
		return errors.New("record SQLite provider outcome")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=? WHERE id=? AND status='running'`, now, id); err != nil {
		return errors.New("update SQLite job timestamp")
	}
	return tx.Commit()
}

func (s *SQLiteStore) RecordVerificationEvidence(id string, evidence VerificationEvidence) error {
	if validateVerificationEvidence(evidence) != nil {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if invalidReplyEvidence(evidence) {
		if err := rejectReplyWrite(ctx, tx, id); err != nil {
			return err
		}
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	owned, err := s.hasWorkerOwnershipTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if owned {
		return ErrStaleAttempt
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES(?,?,?) ON CONFLICT(job_id) DO UPDATE SET evidence_json=excluded.evidence_json,updated_at=excluded.updated_at`, id, string(encoded), now); err != nil {
		return errors.New("record SQLite verification evidence")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=? WHERE id=? AND status='running'`, now, id); err != nil {
		return errors.New("update SQLite job timestamp")
	}
	return tx.Commit()
}

func (s *SQLiteStore) Get(id string) (Snapshot, error) {
	if err := s.checkOpen(); err != nil {
		return Snapshot{}, err
	}
	snapshot, err := scanSnapshot(s.db.QueryRow(`SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, errors.New("read SQLite job")
	}
	if err := s.loadSnapshotSummaries(&snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func (s *SQLiteStore) GetForPrincipal(id, principalID string) (Snapshot, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return Snapshot{}, err
	}
	if err := s.checkOpen(); err != nil {
		return Snapshot{}, err
	}
	snapshot, err := scanSnapshot(s.db.QueryRow(`SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=? AND `+readsJobByIDSQL("?2", "j.request_json"), id, principalID))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, errors.New("read SQLite job")
	}
	if err := s.loadSnapshotSummaries(&snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func (s *SQLiteStore) loadSnapshotSummaries(snapshot *Snapshot) error {
	return s.loadSnapshotSummariesFrom(context.Background(), s.db, snapshot)
}

func (s *SQLiteStore) loadSnapshotSummariesFrom(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, snapshot *Snapshot) error {
	var workerID, bootID sql.NullString
	if err := queryer.QueryRowContext(ctx, `SELECT worker_id,boot_id FROM factory_worker_ownership WHERE job_id=?`, snapshot.ID).Scan(&workerID, &bootID); err == nil && workerID.Valid && bootID.Valid {
		snapshot.Worker = &WorkerSummary{WorkerID: workerID.String, BootID: bootID.String}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read SQLite worker identity")
	}
	var stage, state sql.NullString
	if err := queryer.QueryRowContext(ctx, `SELECT stage,state FROM factory_job_progress WHERE job_id=?`, snapshot.ID).Scan(&stage, &state); err == nil && stage.Valid && state.Valid {
		progress := ProgressSummary{Stage: stage.String, State: state.String}
		if validProgress(progress) {
			snapshot.Progress = &progress
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read SQLite stage progress")
	}
	return nil
}

// ListJobs returns a bounded page in immutable admission order. The snapshot
// ceiling prevents admissions after page one from entering a continuation.
func (s *SQLiteStore) ListJobs(ctx context.Context, afterSequence, snapshotSequence uint64, limit int) (JobPage, error) {
	return s.listJobs(ctx, "", OpenProjects{All: true}, afterSequence, snapshotSequence, limit)
}

func (s *SQLiteStore) ListForPrincipal(ctx context.Context, principalID string, open OpenProjects, afterSequence, snapshotSequence uint64, limit int) (JobPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return JobPage{}, err
	}
	return s.listJobs(ctx, principalID, open, afterSequence, snapshotSequence, limit)
}

func (s *SQLiteStore) listJobs(ctx context.Context, principalID string, open OpenProjects, afterSequence, snapshotSequence uint64, limit int) (JobPage, error) {
	if err := validateJobPageRequest(ctx, afterSequence, snapshotSequence, limit); err != nil {
		return JobPage{}, err
	}
	if err := s.checkOpen(); err != nil {
		return JobPage{}, err
	}
	if snapshotSequence == 0 {
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(queue_sequence),0) FROM factory_jobs`).Scan(&snapshotSequence); err != nil {
			return JobPage{}, errors.New("read SQLite job listing snapshot")
		}
	}
	query := `SELECT id,status,created_at,updated_at,queue_sequence,submitter,request_json FROM factory_jobs j WHERE queue_sequence>? AND queue_sequence<=? AND request_json->>'reply' IS NULL`
	args := []any{afterSequence, snapshotSequence}
	if principalID != "" {
		query += ` AND submitter=? AND ` + readsJobSQL("j.submitter")
		args = append(args, principalID)
	}
	if !open.All {
		aliases, err := open.param()
		if err != nil {
			return JobPage{}, err
		}
		args = append(args, aliases)
		// Its number counts the status parameter below, which comes first.
		query += ` AND ` + sqliteProjectSQL.jobOpen(fmt.Sprintf("?%d", len(args)+1))
	}
	query += ` ORDER BY queue_sequence LIMIT ?`
	// The status SQL comes first in the statement, so its parameter is ?1 and the page's plain ? follow it.
	args = append(append([]any{s.interruptedAtOpen}, args...), limit+1)
	status := strings.NewReplacer("?1", "request.id", "?2", "?1").Replace(sqliteThreadStatusSQL)
	rows, err := s.db.QueryContext(ctx, jobPageRequestSQL(query, status), args...)
	if err != nil {
		return JobPage{}, errors.New("read SQLite job listing")
	}
	defer rows.Close()
	page := JobPage{Jobs: make([]JobSummary, 0, limit), SnapshotSequence: snapshotSequence}
	for rows.Next() {
		var summary JobSummary
		var sequence uint64
		var status string
		var createdAt, updatedAt, raw string
		if err := rows.Scan(&summary.ID, &status, &createdAt, &updatedAt, &sequence, &summary.Submitter, &raw, &summary.RequestStatus, &summary.RequestClosed); err != nil {
			return JobPage{}, errors.New("decode SQLite job listing")
		}
		var request Request
		if err := json.Unmarshal([]byte(raw), &request); err != nil {
			return JobPage{}, errors.New("decode SQLite job listing")
		}
		summary.Status, summary.Title = Status(status), TaskTitle(request.Task)
		if summary.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
			return JobPage{}, errors.New("decode SQLite job listing")
		}
		if summary.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt); err != nil {
			return JobPage{}, errors.New("decode SQLite job listing")
		}
		if len(page.Jobs) == limit {
			page.HasMore = true
			break
		}
		page.Jobs = append(page.Jobs, summary)
		page.NextSequence = sequence
	}
	if err := rows.Err(); err != nil {
		return JobPage{}, errors.New("read SQLite job listing")
	}
	if !page.HasMore {
		page.NextSequence = 0
	}
	return page, nil
}

func (s *SQLiteStore) History(id string) (History, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	_, history, err := s.eventStreamState(ctx, id)
	return history, err
}

func (s *SQLiteStore) EventStreamState(ctx context.Context, id string) (Snapshot, History, error) {
	if ctx == nil {
		return Snapshot{}, History{}, ErrInvalidInput
	}
	return s.eventStreamState(ctx, id)
}

func (s *SQLiteStore) eventStreamState(ctx context.Context, id string) (Snapshot, History, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, History{}, err
	}
	if err := s.checkOpen(); err != nil {
		return Snapshot{}, History{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, History{}, errors.New("read SQLite job history")
	}
	defer tx.Rollback()
	snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, History{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, History{}, errors.New("read SQLite job record")
	}
	history := History{JobID: id}
	rows, err := tx.QueryContext(ctx, `SELECT j.event_sequence,e.sequence,e.at,e.type,e.message FROM factory_jobs j LEFT JOIN factory_job_events e ON e.job_id=j.id WHERE j.id=? ORDER BY e.sequence`, id)
	if err != nil {
		return Snapshot{}, History{}, errors.New("read SQLite job history")
	}
	for rows.Next() {
		var latestSequence uint64
		var sequence sql.NullInt64
		var at, typ, message sql.NullString
		if err := rows.Scan(&latestSequence, &sequence, &at, &typ, &message); err != nil {
			_ = rows.Close()
			return Snapshot{}, History{}, errors.New("decode SQLite job history")
		}
		history.LatestSequence = latestSequence
		if !sequence.Valid {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, at.String)
		if err != nil {
			_ = rows.Close()
			return Snapshot{}, History{}, errors.New("decode SQLite history timestamp")
		}
		history.Events = append(history.Events, Event{At: stamp, Type: typ.String, Message: message.String, Sequence: uint64(sequence.Int64)})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return Snapshot{}, History{}, errors.New("read SQLite job history")
	}
	if err := rows.Close(); err != nil {
		return Snapshot{}, History{}, errors.New("read SQLite job history")
	}
	var truncated int
	if err := tx.QueryRowContext(ctx, `SELECT history_truncated FROM factory_jobs WHERE id=?`, id).Scan(&truncated); err != nil {
		return Snapshot{}, History{}, errors.New("read SQLite history marker")
	}
	history.Truncated = truncated != 0
	var workerID, bootID sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT worker_id,boot_id FROM factory_worker_ownership WHERE job_id=?`, id).Scan(&workerID, &bootID); err == nil && workerID.Valid && bootID.Valid {
		worker := &WorkerSummary{WorkerID: workerID.String, BootID: bootID.String}
		snapshot.Worker = worker
		history.Worker = worker
	}
	var stage, state sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT stage,state FROM factory_job_progress WHERE job_id=?`, id).Scan(&stage, &state); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, History{}, errors.New("read SQLite stage progress")
	}
	if stage.Valid && state.Valid {
		progress := ProgressSummary{Stage: stage.String, State: state.String}
		if validProgress(progress) {
			snapshot.Progress = &progress
			history.Progress = &progress
		}
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, History{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, History{}, errors.New("finish SQLite job history read")
	}
	return snapshot, history, nil
}

func (s *SQLiteStore) AddEvent(id, eventType, message string) error {
	eventType, message = strings.TrimSpace(eventType), strings.TrimSpace(message)
	if !validText(eventType, 1, 64, false) || !validText(message, 0, maxEventBytes, true) {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	owned, err := s.hasWorkerOwnershipTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if owned {
		return ErrStaleAttempt
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return errors.New("update SQLite job")
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		return ErrNotFound
	}
	if err := insertEvent(ctx, tx, id, eventType, message, time.Now().UTC(), s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite job event")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite job event")
	}
	return nil
}

// ResolveInterrupted records a bounded operator disposition for a job this
// store found running at startup. Provider attempts/outcomes require provider
// validation and cannot be resolved through this status-only operation.
func (s *SQLiteStore) ResolveInterrupted(id string, disposition InterruptedDisposition) error {
	if disposition != InterruptedDispositionFailed && disposition != InterruptedDispositionCanceled {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	// Take the recovery lock after acquiring the DB transaction, matching
	// ClaimNext's lock order and keeping startup classification synchronized.
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	_, requiresOperator := s.recoveryNeeded[id]
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=?`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	var previous string
	resolutionErr := tx.QueryRowContext(ctx, `SELECT disposition FROM factory_job_operator_dispositions WHERE job_id=?`, id).Scan(&previous)
	if resolutionErr != nil && !errors.Is(resolutionErr, sql.ErrNoRows) {
		return errors.New("read SQLite interrupted disposition")
	}
	if resolutionErr == nil {
		if status != string(disposition) || previous != string(disposition) {
			return ErrInvalidTransition
		}
		if err := tx.Commit(); err != nil {
			return errors.New("confirm SQLite interrupted disposition")
		}
		delete(s.recoveryNeeded, id)
		return nil
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	if !requiresOperator {
		return ErrInvalidTransition
	}
	threadID, priorStatus, err := s.sqliteThreadDoneTransition(ctx, tx, id)
	if err != nil {
		return err
	}
	var providerRecord int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM factory_job_provider_attempts WHERE job_id=?) + (SELECT COUNT(*) FROM factory_job_provider_outcomes WHERE job_id=?)`, id, id).Scan(&providerRecord); err != nil {
		return errors.New("check SQLite provider side effects")
	}
	if providerRecord != 0 {
		return ErrInvalidTransition
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status=?,updated_at=? WHERE id=? AND status='running'`, string(disposition), stamp, id)
	if err != nil {
		return errors.New("record SQLite interrupted disposition")
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return ErrInvalidTransition
	}
	if disposition == InterruptedDispositionFailed {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES(?,json_object('checks',json('[]'),'limitations',json('[]'),'failure',?),?) ON CONFLICT(job_id) DO UPDATE SET evidence_json=json_set(evidence_json,'$.failure',?),updated_at=excluded.updated_at`, id, FailureWorker, stamp, FailureWorker); err != nil {
			return errors.New("record SQLite interrupted reason")
		}
	}
	if err := insertEvent(ctx, tx, id, "operator_disposition", string(disposition), now, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite interrupted disposition history")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_operator_dispositions(job_id,disposition,updated_at) VALUES(?,?,?)`, id, string(disposition), stamp); err != nil {
		return errors.New("persist SQLite interrupted disposition")
	}
	if err := s.recordSQLiteDoneTransition(ctx, tx, id, threadID, priorStatus, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite interrupted disposition")
	}
	delete(s.recoveryNeeded, id)
	return nil
}

func (s *SQLiteStore) Cancel(id string) (Snapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return Snapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	if err := s.cancelTx(ctx, tx, id); err != nil {
		return Snapshot{}, err
	}
	snapshot, err := scanSnapshot(tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j WHERE j.id=?`, id))
	if err != nil {
		return Snapshot{}, errors.New("read canceled SQLite job")
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, errors.New("commit SQLite job cancellation")
	}
	return snapshot, nil
}

func (s *SQLiteStore) cancelTx(ctx context.Context, tx *sql.Tx, id string) error {
	var status string
	var requested int
	if err := tx.QueryRowContext(ctx, `SELECT status,cancellation_requested FROM factory_jobs WHERE id=?`, id).Scan(&status, &requested); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read SQLite job state")
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	switch Status(status) {
	case StatusQueued:
		threadID, priorStatus, transitionErr := s.sqliteThreadDoneTransition(ctx, tx, id)
		if transitionErr != nil {
			return transitionErr
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='canceled',updated_at=? WHERE id=? AND status='queued'`, stamp, id); err != nil {
			return errors.New("cancel queued SQLite job")
		}
		if err := insertEvent(ctx, tx, id, string(StatusCanceled), "Job canceled before start", now, s.config.MaxEventsPerJob); err != nil {
			return errors.New("record SQLite queued cancellation")
		}
		if err := s.recordSQLiteDoneTransition(ctx, tx, id, threadID, priorStatus, now); err != nil {
			return err
		}
	case StatusRunning:
		s.recoveryMu.RLock()
		_, interrupted := s.recoveryNeeded[id]
		s.recoveryMu.RUnlock()
		if interrupted {
			return ErrInvalidTransition
		}
		if requested == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET cancellation_requested=1,updated_at=? WHERE id=? AND status='running'`, stamp, id); err != nil {
				return errors.New("request SQLite job cancellation")
			}
			if err := insertEvent(ctx, tx, id, "cancel_requested", "Cancellation requested", now, s.config.MaxEventsPerJob); err != nil {
				return errors.New("record SQLite cancellation request")
			}
		}
	default:
		return ErrInvalidTransition
	}
	return nil
}

func (s *SQLiteStore) refuseRunTx(ctx context.Context, tx *sql.Tx, id string) error {
	threadID, priorStatus, err := s.sqliteThreadDoneTransition(ctx, tx, id)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='failed',updated_at=? WHERE id=? AND status='queued'`, stamp, id); err != nil {
		return errors.New("refuse queued SQLite job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES(?,?,?)`, id, refusedRunEvidence, stamp); err != nil {
		return errors.New("record SQLite job refusal")
	}
	if err := insertEvent(ctx, tx, id, string(StatusFailed), refusedRunEvent, now, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite job refusal")
	}
	return s.recordSQLiteDoneTransition(ctx, tx, id, threadID, priorStatus, now)
}

func (s *SQLiteStore) Finish(id string, status Status) error {
	if !status.Terminal() {
		return ErrInvalidTransition
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteBusyTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store unavailable")
	}
	defer tx.Rollback()
	owned, err := s.hasWorkerOwnershipTx(ctx, tx, id)
	if err != nil {
		return err
	}
	if owned {
		return ErrStaleAttempt
	}
	threadID, priorStatus, err := s.sqliteThreadDoneTransition(ctx, tx, id)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status=?,cancellation_requested=0,updated_at=? WHERE id=? AND status='running'`, status, now.Format(time.RFC3339Nano), id)
	if err != nil {
		return errors.New("finish SQLite job")
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_jobs WHERE id=?`, id).Scan(&exists); err != nil || exists == 0 {
			return ErrNotFound
		}
		return ErrInvalidTransition
	}
	if err := insertEvent(ctx, tx, id, string(status), "Job finished", now, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record SQLite job completion")
	}
	// A worker cannot terminalize work inherited as running after restart;
	// only the explicit recovery disposition may clear that classification.
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	if _, interrupted := s.recoveryNeeded[id]; interrupted {
		return ErrInvalidTransition
	}
	if err := s.recordSQLiteDoneTransition(ctx, tx, id, threadID, priorStatus, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite job completion")
	}
	return nil
}

func (s *SQLiteStore) Recover(ctx context.Context) (RecoveryReport, error) {
	if ctx == nil {
		return RecoveryReport{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return RecoveryReport{}, err
	}
	if err := s.checkOpen(); err != nil {
		return RecoveryReport{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,(SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id) FROM factory_jobs j ORDER BY j.queue_sequence`)
	if err != nil {
		return RecoveryReport{}, errors.New("recover SQLite jobs")
	}
	defer rows.Close()
	var report RecoveryReport
	for rows.Next() {
		snapshot, err := scanSnapshot(rows)
		if err != nil {
			return RecoveryReport{}, errors.New("decode SQLite recovery record")
		}
		switch RecoveryDispositionFor(snapshot.Status) {
		case RecoveryResume:
			report.Resume = append(report.Resume, snapshot)
		case RecoveryNeedsOperator:
			report.NeedsOperator = append(report.NeedsOperator, snapshot)
		case RecoveryRetainTerminal:
			report.Terminal = append(report.Terminal, snapshot)
		}
	}
	if err := rows.Err(); err != nil {
		return RecoveryReport{}, errors.New("recover SQLite jobs")
	}
	return report, nil
}

func (s *SQLiteStore) OperationalSummary(ctx context.Context) (OperationalSummary, error) {
	if ctx == nil {
		return OperationalSummary{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return OperationalSummary{}, err
	}
	if err := s.checkOpen(); err != nil {
		return OperationalSummary{}, err
	}
	if err := ctx.Err(); err != nil {
		return OperationalSummary{}, err
	}
	s.recoveryMu.RLock()
	summaryRecoveryCount := len(s.recoveryNeeded)
	s.recoveryMu.RUnlock()
	var summary OperationalSummary
	summary.QueueCapacity = s.config.QueueCapacity
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN status='queued' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='running' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='canceled' THEN 1 ELSE 0 END),0)
		FROM factory_jobs`).Scan(&summary.RetainedRecords, &summary.Queued, &summary.Running, &summary.Succeeded, &summary.Failed, &summary.Canceled); err != nil {
		return OperationalSummary{}, errors.New("read SQLite operational summary")
	}
	// Count records found running when the store opened. Newly started jobs are
	// running but have not been interrupted and do not need reconciliation.
	summary.RecoveryNeeded = summaryRecoveryCount
	summary.QueueSaturated = summary.Queued >= summary.QueueCapacity
	return summary, nil
}

// Backup writes a transactionally consistent copy of the SQLite store using
// SQLite's online backup mechanism, including its WAL state. The destination
// must not be the source database; an existing destination is atomically
// replaced after the backup succeeds.
func (s *SQLiteStore) Backup(ctx context.Context, destination string) error {
	if ctx == nil || strings.TrimSpace(destination) == "" || destination == ":memory:" {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	return copySQLiteDatabase(ctx, s.db, s.dbPath, destination)
}

// BackupSQLiteDatabase copies a configured SQLite database without applying
// shutdown transitions or changing queued/running job state.
func BackupSQLiteDatabase(ctx context.Context, sourcePath, destination string) error {
	if ctx == nil || strings.TrimSpace(sourcePath) == "" || sourcePath == ":memory:" {
		return ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(sourcePath) {
		return errors.New("SQLite source path must be absolute")
	}
	if _, err := os.Lstat(sourcePath); err != nil {
		return errors.New("SQLite source database is unavailable")
	}
	dsn, err := sqliteDSN(sourcePath)
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return errors.New("open SQLite backup source")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		return errors.New("SQLite source database is unavailable")
	}
	return copySQLiteDatabase(ctx, db, sourcePath, destination)
}

func copySQLiteDatabase(ctx context.Context, sourceDB *sql.DB, sourcePath, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(destination) {
		return errors.New("SQLite backup destination must be absolute")
	}
	destination, err := filepath.Abs(destination)
	if err != nil {
		return errors.New("resolve SQLite backup destination")
	}
	sourcePath, err = filepath.Abs(sourcePath)
	if err != nil || filepath.Clean(destination) == filepath.Clean(sourcePath) {
		return errors.New("SQLite backup destination must differ from its source")
	}
	info, err := os.Stat(filepath.Dir(destination))
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("SQLite backup directory must exist and be private")
	}
	source, err := sourceDB.Conn(ctx)
	if err != nil {
		return errors.New("open SQLite backup source")
	}
	defer source.Close()
	targetPath := destination + ".partial"
	if _, err := os.Lstat(targetPath); err == nil || !errors.Is(err, os.ErrNotExist) {
		return errors.New("SQLite backup temporary path is unavailable")
	}
	target, err := sql.Open("sqlite", "file:"+url.PathEscape(targetPath)+"?mode=rwc&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return errors.New("open SQLite backup destination")
	}
	target.SetMaxOpenConns(1)
	defer target.Close()
	targetConn, err := target.Conn(ctx)
	if err != nil {
		_ = os.Remove(targetPath)
		return errors.New("initialize SQLite backup destination")
	}
	defer targetConn.Close()
	backupErr := source.Raw(func(sourceDriverConn any) error {
		onlineBackup, ok := sourceDriverConn.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("SQLite online backup is unavailable")
		}
		backup, err := onlineBackup.NewBackup("file:" + url.PathEscape(targetPath) + "?mode=rwc&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
		if err != nil {
			return err
		}
		for {
			more, err := backup.Step(128)
			if err != nil {
				_ = backup.Finish()
				return err
			}
			if !more {
				return backup.Finish()
			}
			if err := ctx.Err(); err != nil {
				_ = backup.Finish()
				return err
			}
		}
	})
	if backupErr != nil {
		_ = os.Remove(targetPath)
		return errors.New("copy SQLite backup")
	}
	if err := target.Close(); err != nil {
		_ = os.Remove(targetPath)
		return errors.New("close SQLite backup")
	}
	if err := os.Chmod(targetPath, 0o600); err != nil {
		_ = os.Remove(targetPath)
		return errors.New("protect SQLite backup")
	}
	if err := os.Rename(targetPath, destination); err != nil {
		_ = os.Remove(targetPath)
		return fmt.Errorf("publish SQLite backup: %w", err)
	}
	return nil
}

func (s *SQLiteStore) Ping(ctx context.Context) error {
	if ctx == nil {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("SQLite job store is unavailable")
	}
	if err := tx.Rollback(); err != nil {
		return errors.New("SQLite job store is unavailable")
	}
	return nil
}

func (s *SQLiteStore) checkOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	return nil
}

func (s *SQLiteStore) checkAccepting() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	return nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, id, eventType, message string, at time.Time, limit int) error {
	var sequence int
	if err := tx.QueryRowContext(ctx, `SELECT event_sequence+1 FROM factory_jobs WHERE id=?`, id).Scan(&sequence); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_events(job_id,sequence,at,type,message) VALUES(?,?,?,?,?)`, id, sequence, at.UTC().Format(time.RFC3339Nano), eventType, message); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET event_sequence=? WHERE id=?`, sequence, id); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_job_events WHERE job_id=?`, id).Scan(&count); err != nil {
		return err
	}
	if count > limit {
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_job_events WHERE job_id=? AND sequence IN (SELECT sequence FROM factory_job_events WHERE job_id=? ORDER BY sequence LIMIT ?)`, id, id, count-limit); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET history_truncated=1 WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func scanSnapshot(row interface{ Scan(...any) error }) (Snapshot, error) {
	var snapshot Snapshot
	var raw, status, created, updated string
	var truncated, cancellationRequested int
	var providerJSON, evidenceJSON sql.NullString
	if err := row.Scan(&snapshot.ID, &raw, &status, &created, &updated, &truncated, &cancellationRequested, &snapshot.Submitter, &providerJSON, &evidenceJSON); err != nil {
		return Snapshot{}, err
	}
	if err := json.Unmarshal([]byte(raw), &snapshot.Request); err != nil {
		return Snapshot{}, err
	}
	snapshot.Status = Status(status)
	snapshot.CancellationRequested = cancellationRequested != 0
	var err error
	if snapshot.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return Snapshot{}, err
	}
	if snapshot.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return Snapshot{}, err
	}
	if snapshot.Request.Issue != nil {
		issue := *snapshot.Request.Issue
		snapshot.Request.Issue = &issue
	}
	if providerJSON.Valid {
		var outcome ProviderOutcome
		if err := json.Unmarshal([]byte(providerJSON.String), &outcome); err != nil || validateProviderOutcome(outcome) != nil {
			return Snapshot{}, errors.New("invalid persisted provider outcome")
		}
		snapshot.Provider = &outcome
	}
	if evidenceJSON.Valid {
		var evidence VerificationEvidence
		if err := json.Unmarshal([]byte(evidenceJSON.String), &evidence); err != nil || validateVerificationEvidence(evidence) != nil {
			return Snapshot{}, errors.New("invalid persisted verification evidence")
		}
		snapshot.Verification = &evidence
	}
	_ = truncated
	return snapshot, nil
}

func MigrationNames() ([]string, error) {
	files, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return nil, errors.New("read SQLite migration list")
	}
	sort.Strings(files)
	return files, nil
}

func MigrationChecksum() (string, error) {
	files, err := MigrationNames()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, file := range files {
		payload, err := migrationFiles.ReadFile(file)
		if err != nil {
			return "", errors.New("read SQLite migration payload")
		}
		_, _ = h.Write([]byte(filepath.Base(file)))
		_, _ = h.Write(payload)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
