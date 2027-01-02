package restjobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed postgres_migrations/*.sql
var postgresMigrationFiles embed.FS

const postgresStoreMigrationLock int64 = 0x464143544F5253 // "FACTORS"

// PostgresStore is the canonical durable REST job store. It shares one job
// status authority for admission, lifecycle, history, and worker fencing.
type PostgresStore struct {
	sqlFiles
	sqlAssetIDs
	scheduleDirectory
	projectAdmin
	stopPolicy
	db                  *sql.DB
	config              Config
	workerID            string
	bootID              string
	mu                  sync.Mutex
	admitMu             sync.Mutex
	recoveryMu          sync.RWMutex
	recoveryNeeded      map[string]struct{}
	closed              bool
	dbClosed            bool
	cancelQueuedOnClose bool
	closeOnce           sync.Once
}

var _ Store = (*PostgresStore)(nil)
var _ ThreadStore = (*PostgresStore)(nil)

// OpenPostgresStore opens a PostgreSQL connection pool and applies migrations.
func OpenPostgresStore(dsn string, config Config) (*PostgresStore, error) {
	return openPostgresStore(dsn, config, "", "", true, true)
}

// OpenPostgresServerStore preserves queued work on shutdown and recognizes
// only expired leases as interrupted; active peer workers remain eligible.
func OpenPostgresServerStore(dsn string, config Config) (*PostgresStore, error) {
	return openPostgresStore(dsn, config, "", "", true, false)
}

// OpenPostgresWorkerStore opens the shared store with observable claim identity.
func OpenPostgresWorkerStore(dsn string, config Config, workerID, bootID string) (*PostgresStore, error) {
	return openPostgresStore(dsn, config, workerID, bootID, true, false)
}

func openPostgresStore(dsn string, config Config, workerID, bootID string, recover, cancelQueued bool) (*PostgresStore, error) {
	if (workerID == "") != (bootID == "") || (workerID != "" && (!validPostgresOwnerID(workerID) || !validPostgresOwnerID(bootID))) {
		return nil, ErrInvalidInput
	}
	parsed, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL job store connection")
	}
	store, err := newPostgresStore(stdlib.OpenDB(*parsed), config, recover)
	if err != nil {
		return nil, err
	}
	// Shared server and worker processes leave queued records in place on close.
	store.cancelQueuedOnClose = cancelQueued
	store.workerID, store.bootID = workerID, bootID
	return store, nil
}

// NewPostgresStore initializes an existing PostgreSQL pool. The store owns and
// closes db after Close; callers must not use it independently afterward.
func NewPostgresStore(db *sql.DB, config Config) (*PostgresStore, error) {
	return newPostgresStore(db, config, true)
}

func newPostgresStore(db *sql.DB, config Config, recover bool) (*PostgresStore, error) {
	if db == nil {
		return nil, ErrInvalidInput
	}
	config, err := validateStoreConfig(config)
	if err != nil {
		return nil, err
	}
	s := &PostgresStore{db: db, sqlFiles: sqlFiles{db: db, postgres: true}, sqlAssetIDs: sqlAssetIDs{db: db, postgres: true}, config: config, recoveryNeeded: make(map[string]struct{}), cancelQueuedOnClose: true}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, errors.New("PostgreSQL job store is unavailable")
	}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.backfillScheduleCursors(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !recover {
		return s, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT j.id FROM factory_jobs j LEFT JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.status='running' AND (o.job_id IS NULL OR o.lease_until<=clock_timestamp())`)
	if err != nil {
		_ = db.Close()
		return nil, errors.New("read PostgreSQL recovery-needed jobs")
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = db.Close()
			return nil, errors.New("read PostgreSQL recovery-needed jobs")
		}
		s.recoveryNeeded[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = db.Close()
		return nil, errors.New("read PostgreSQL recovery-needed jobs")
	}
	return s, nil
}

func (s *PostgresStore) migrate(ctx context.Context) error {
	files, err := postgresMigrationNames()
	if err != nil || len(files) == 0 {
		return errors.New("PostgreSQL job store migrations are unavailable")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin PostgreSQL job store migration")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock); err != nil {
		return errors.New("lock PostgreSQL job store migration")
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS factory_rest_schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`); err != nil {
		return errors.New("initialize PostgreSQL migration ledger")
	}
	var current int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM factory_rest_schema_migrations`).Scan(&current); err != nil {
		return errors.New("read PostgreSQL migration version")
	}
	if current > len(files) {
		return errors.New("PostgreSQL database schema is newer than this binary")
	}
	for index, name := range files {
		version := index + 1
		if version <= current {
			var applied string
			if err := tx.QueryRowContext(ctx, `SELECT name FROM factory_rest_schema_migrations WHERE version=$1`, version).Scan(&applied); err != nil || applied != name {
				return errors.New("PostgreSQL migration ledger does not match embedded migrations")
			}
			continue
		}
		payload, err := postgresMigrationFiles.ReadFile("postgres_migrations/" + name)
		if err != nil {
			return errors.New("read PostgreSQL migration")
		}
		if _, err := tx.ExecContext(ctx, string(payload)); err != nil {
			return errors.New("apply PostgreSQL job store migration")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_rest_schema_migrations(version,name) VALUES($1,$2)`, version, name); err != nil {
			return errors.New("record PostgreSQL migration")
		}
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit PostgreSQL job store migration")
	}
	return nil
}

// PostgresSchemaVersion is the database schema this Factory migrates to.
func PostgresSchemaVersion() (int, error) {
	names, err := postgresMigrationNames()
	if err != nil || len(names) == 0 {
		return 0, errors.New("PostgreSQL job store migrations are unavailable")
	}
	return len(names), nil
}

func postgresMigrationNames() ([]string, error) {
	entries, err := fs.Glob(postgresMigrationFiles, "postgres_migrations/*.sql")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		names = append(names, strings.TrimPrefix(entry, "postgres_migrations/"))
	}
	sort.Strings(names)
	return names, nil
}

func (s *PostgresStore) SetWorkerIdentity(workerID, bootID string) error {
	if !validPostgresOwnerID(workerID) || !validPostgresOwnerID(bootID) {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	s.workerID, s.bootID = workerID, bootID
	return nil
}

func (s *PostgresStore) checkOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dbClosed {
		return ErrManagerClosed
	}
	return nil
}

func (s *PostgresStore) checkAccepting() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	return nil
}

func pgSnapshotQuery() string {
	return `SELECT j.id,j.request_json,j.status,j.created_at,j.updated_at,j.history_truncated,j.cancellation_requested,j.submitter,
	(SELECT steps FROM factory_job_steps WHERE job_id=j.id),
 (SELECT provider_json FROM factory_job_provider_outcomes WHERE job_id=j.id),
	(SELECT evidence_json FROM factory_job_verification_evidence WHERE job_id=j.id),
	(SELECT json_build_object('worker_id', worker_id, 'boot_id', boot_id)::text FROM factory_rest_worker_ownership WHERE job_id=j.id),
	(SELECT json_build_object('stage',stage,'state',state)::text FROM factory_job_progress WHERE job_id=j.id),
	(SELECT c.harness_json::jsonb->>'agent' FROM factory_rest_remote_claims c WHERE c.job_id=j.id ORDER BY c.generation DESC LIMIT 1),j.status_changed_at
	FROM factory_jobs j `
}

func scanPostgresSnapshot(row interface{ Scan(...any) error }) (Snapshot, error) {
	var snap Snapshot
	var raw, status string
	var truncated, canceled bool
	var providerJSON, evidenceJSON, workerJSON, progressMessage, claimedAgent sql.NullString
	if err := row.Scan(&snap.ID, &raw, &status, &snap.CreatedAt, &snap.UpdatedAt, &truncated, &canceled, &snap.Submitter, (*stepList)(&snap.Steps), &providerJSON, &evidenceJSON, &workerJSON, &progressMessage, &claimedAgent, microsColumn{&snap.statusChangedAt}); err != nil {
		return Snapshot{}, err
	}
	snap.ClaimedAgent = claimedAgent.String
	if err := snap.Request.readStored(raw); err != nil {
		return Snapshot{}, err
	}
	snap.Status = Status(status)
	snap.CancellationRequested = canceled
	if providerJSON.Valid {
		var outcome ProviderOutcome
		if json.Unmarshal([]byte(providerJSON.String), &outcome) != nil || validateProviderOutcome(outcome) != nil {
			return Snapshot{}, errors.New("invalid persisted provider outcome")
		}
		snap.Provider = &outcome
	}
	if evidenceJSON.Valid {
		var evidence VerificationEvidence
		if json.Unmarshal([]byte(evidenceJSON.String), &evidence) != nil || !validStoredEvidence(evidence) {
			return Snapshot{}, errors.New("invalid persisted verification evidence")
		}
		snap.Verification = &evidence
	}
	if workerJSON.Valid {
		var worker WorkerSummary
		if json.Unmarshal([]byte(workerJSON.String), &worker) != nil || !validPostgresOwnerID(worker.WorkerID) || !validPostgresOwnerID(worker.BootID) {
			return Snapshot{}, errors.New("invalid persisted worker identity")
		}
		snap.Worker = &worker
	}
	if progressMessage.Valid {
		var progress ProgressSummary
		if json.Unmarshal([]byte(progressMessage.String), &progress) != nil || !validProgress(progress) {
			return Snapshot{}, errors.New("invalid persisted progress")
		}
		snap.Progress = &progress
	}
	return cloneSnapshot(snap), nil
}

func (s *PostgresStore) Admit(key string, request Request) (Snapshot, bool, error) {
	return s.AdmitAs(key, legacySharedPrincipalID, request)
}

func (s *PostgresStore) AdmitAs(key, principalID string, request Request) (Snapshot, bool, error) {
	return s.admitAsContext(context.Background(), key, principalID, request, "")
}

// AdmitIssuePoller records the durable label-removal obligation with admission.
func (s *PostgresStore) AdmitIssuePoller(ctx context.Context, key, principalID string, request Request, triggerLabel string) (Snapshot, bool, error) {
	if ctx == nil || triggerLabel == "" {
		return Snapshot{}, false, ErrInvalidInput
	}
	return s.admitAsContext(ctx, key, principalID, request, triggerLabel)
}

func (s *PostgresStore) admitAsContext(parent context.Context, key, principalID string, request Request, triggerLabel string) (Snapshot, bool, error) {
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	key, request, err := normalizeAdmission(key, request, s.config.MaxTaskBytes)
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
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, false, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	// Serialize admission checks across independent control-plane connections.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return Snapshot{}, false, errors.New("lock PostgreSQL admission")
	}
	if triggerLabel != "" && request.IssueProvenance != nil {
		if err := s.checkIntakeAccess(ctx, tx, principalID, request.Repository, request.IssueProvenance.SourceRepository); err != nil {
			return Snapshot{}, false, err
		}
	}
	var existingID, raw, existingPrincipal string
	if request.IssueProvenance != nil {
		p := request.IssueProvenance
		err := tx.QueryRowContext(ctx, `SELECT j.id,j.request_json,j.submitter FROM factory_job_issue_provenance p JOIN factory_jobs j ON j.id=p.job_id WHERE p.tracker=$1 AND p.source_repository=$2 AND p.issue_number=$3 AND p.version=$4`, p.Tracker, p.SourceRepository, p.IssueNumber, p.Version).Scan(&existingID, &raw, &existingPrincipal)
		if err == nil && existingPrincipal != principalID {
			return Snapshot{}, false, ErrProvenanceConflict
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Snapshot{}, false, errors.New("read PostgreSQL issue provenance")
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT j.id,j.request_json FROM factory_job_idempotency i JOIN factory_jobs j ON j.id=i.job_id WHERE i.principal_id=$1 AND i.key=$2`, principalID, key).Scan(&existingID, &raw)
	if err == nil {
		var prior Request
		if json.Unmarshal([]byte(raw), &prior) != nil {
			return Snapshot{}, false, errors.New("PostgreSQL job record is invalid")
		}
		if !sameRequest(prior, request) {
			return Snapshot{}, false, ErrIdempotencyConflict
		}
		snap, err := scanPostgresSnapshot(tx.QueryRowContext(ctx, pgSnapshotQuery()+`WHERE j.id=$1`, existingID))
		if err != nil {
			return Snapshot{}, false, errors.New("read PostgreSQL job record")
		}
		if triggerLabel != "" {
			if err = recordIssuePollerAdmission(ctx, tx, request, existingID, triggerLabel); err != nil {
				return Snapshot{}, false, errors.New("record PostgreSQL issue-poller admission")
			}
		}
		if err = tx.Commit(); err != nil {
			return Snapshot{}, false, errors.New("finish PostgreSQL idempotency lookup")
		}
		return snap, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, false, errors.New("read PostgreSQL idempotency record")
	}
	if request.IssueProvenance != nil {
		p := request.IssueProvenance
		err = tx.QueryRowContext(ctx, `SELECT j.id,j.request_json FROM factory_job_issue_provenance p JOIN factory_jobs j ON j.id=p.job_id WHERE p.tracker=$1 AND p.source_repository=$2 AND p.issue_number=$3 AND p.version=$4`, p.Tracker, p.SourceRepository, p.IssueNumber, p.Version).Scan(&existingID, &raw)
		if err == nil {
			var prior Request
			if json.Unmarshal([]byte(raw), &prior) != nil {
				return Snapshot{}, false, errors.New("PostgreSQL job record is invalid")
			}
			if !sameRequest(prior, request) {
				return Snapshot{}, false, ErrProvenanceConflict
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_idempotency(principal_id,key,job_id,request_json) VALUES($1,$2,$3,$4)`, principalID, key, existingID, raw); err != nil {
				return Snapshot{}, false, errors.New("persist PostgreSQL idempotency key")
			}
			snap, e := scanPostgresSnapshot(tx.QueryRowContext(ctx, pgSnapshotQuery()+`WHERE j.id=$1`, existingID))
			if e != nil {
				return Snapshot{}, false, errors.New("read PostgreSQL job record")
			}
			if triggerLabel != "" {
				if e = recordIssuePollerAdmission(ctx, tx, request, existingID, triggerLabel); e != nil {
					return Snapshot{}, false, errors.New("record PostgreSQL issue-poller admission")
				}
			}
			if e = tx.Commit(); e != nil {
				return Snapshot{}, false, errors.New("finish PostgreSQL provenance lookup")
			}
			return snap, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Snapshot{}, false, errors.New("read PostgreSQL issue provenance")
		}
	}
	if p := request.IssueProvenance; p != nil {
		if id, err := githubTicket(ctx, tx, p.issueKey()); err != nil {
			return Snapshot{}, false, err
		} else if id != "" {
			return Snapshot{}, false, ErrProvenanceConflict
		}
	}
	if err := checkQueueCapacityTx(ctx, tx, s.config); err != nil {
		return Snapshot{}, false, err
	}
	id, err := newJobID()
	if err != nil {
		return Snapshot{}, false, errors.New("create PostgreSQL job identifier")
	}
	var sequence int64
	if err = tx.QueryRowContext(ctx, `SELECT nextval('factory_rest_job_sequence')`).Scan(&sequence); err != nil {
		return Snapshot{}, false, errors.New("allocate PostgreSQL queue position")
	}
	var requestJSON []byte
	requestJSON, err = json.Marshal(request)
	if err != nil {
		return Snapshot{}, false, ErrInvalidInput
	}
	var snap Snapshot
	err = tx.QueryRowContext(ctx, `INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) VALUES($1,$2,'queued',clock_timestamp(),clock_timestamp(),$3,$4) RETURNING created_at,updated_at`, id, string(requestJSON), sequence, principalID).Scan(&snap.CreatedAt, &snap.UpdatedAt)
	if err != nil {
		return Snapshot{}, false, errors.New("persist PostgreSQL job")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_idempotency(principal_id,key,job_id,request_json) VALUES($1,$2,$3,$4)`, principalID, key, id, string(requestJSON)); err != nil {
		return Snapshot{}, false, errors.New("persist PostgreSQL idempotency key")
	}
	if request.IssueProvenance != nil {
		p := request.IssueProvenance
		if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_issue_provenance(tracker,source_repository,issue_number,version,job_id) VALUES($1,$2,$3,$4,$5)`, p.Tracker, p.SourceRepository, p.IssueNumber, p.Version, id); err != nil {
			return Snapshot{}, false, ErrProvenanceConflict
		}
	}
	if err = insertPostgresEvent(ctx, tx, id, "queued", "Job admitted", s.config.MaxEventsPerJob); err != nil {
		return Snapshot{}, false, errors.New("persist PostgreSQL admission history")
	}
	if triggerLabel != "" {
		if err = recordIssuePollerAdmission(ctx, tx, request, id, triggerLabel); err != nil {
			return Snapshot{}, false, errors.New("record PostgreSQL issue-poller admission")
		}
	}
	if err = tx.Commit(); err != nil {
		return Snapshot{}, false, errors.New("commit PostgreSQL job admission")
	}
	snap.ID = id
	snap.Submitter = principalID
	snap.Request = request
	snap.Status = StatusQueued
	return snap, false, nil
}

func (s *PostgresStore) claimNext(attemptAware bool) (AttemptClaim, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.claimNextContext(ctx, attemptAware, "", "", "", nil, false, nil, false, nil, FolderEligibility{})
}

// claimNextContext claims the oldest queued Job this claim may run. A bound claim
// (harness-aware) passes selections in the Controller's default order and claims
// only Jobs whose requested agent is among them. The first selection runs Jobs
// that name no agent. Empty bound selections permit exact replay only.
func (s *PostgresStore) claimNextContext(ctx context.Context, attemptAware bool, workerID, bootID, claimID string, repositories []string, threadSessions bool, agents []string, bound bool, selections []HarnessSelection, folders FolderEligibility) (AttemptClaim, error) {
	if ctx == nil {
		return AttemptClaim{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return AttemptClaim{}, err
	}
	if err := s.checkAccepting(); err != nil {
		return AttemptClaim{}, err
	}
	var repositoryCapabilityHash string
	if claimID != "" {
		if !validPostgresOwnerID(claimID) || !validPostgresOwnerID(workerID) || !validPostgresOwnerID(bootID) || !validRemoteRepositoryAliases(repositories) {
			return AttemptClaim{}, ErrInvalidInput
		}
		repositories = append([]string(nil), repositories...)
		sort.Strings(repositories)
		capabilities := strings.Join(repositories, "\x00")
		if threadSessions {
			capabilities = "\x00thread_sessions\x00" + capabilities
		}
		// Agent and folder readiness filter new jobs only. A retry must recover the saved assignment.
		repositoryCapabilityHash = fmt.Sprintf("%x", sha256.Sum256([]byte(capabilities)))
	}
	var token string
	var err error
	if attemptAware {
		token, err = newOwnerToken()
		if err != nil {
			return AttemptClaim{}, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	if claimID != "" {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, claimID); err != nil {
			return AttemptClaim{}, postgresClaimContextError(ctx, "lock PostgreSQL remote claim")
		}
		var existingJob, existingWorker, existingBoot, existingToken, existingCapabilityHash string
		var existingGeneration int64
		var savedHarness string
		lookupErr := tx.QueryRowContext(ctx, `SELECT job_id,worker_id,boot_id,generation,owner_token,repository_capability_hash,harness_json FROM factory_rest_remote_claims WHERE claim_id=$1 FOR UPDATE`, claimID).Scan(&existingJob, &existingWorker, &existingBoot, &existingGeneration, &existingToken, &existingCapabilityHash, &savedHarness)
		if lookupErr == nil {
			if existingWorker != workerID || existingBoot != bootID || existingCapabilityHash != repositoryCapabilityHash {
				return AttemptClaim{}, ErrRemoteClaimConflict
			}
			var running, active, planning, database, moving bool
			if err = tx.QueryRowContext(ctx, `SELECT j.status='running',o.lease_until>clock_timestamp() AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5,
 EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_threads t ON t.id=m.thread_id WHERE m.job_id=j.id AND t.plan_goal IS NOT NULL),
 (home.home='database') IS TRUE,(home.state<>'ready') IS TRUE
 FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id
 LEFT JOIN factory_notebook_homes home ON home.notebook=j.request_json::jsonb->>'repository'
 WHERE j.id=$1 FOR UPDATE OF j,o`, existingJob, existingGeneration, existingToken, workerID, bootID).Scan(&running, &active, &planning, &database, &moving); errors.Is(err, sql.ErrNoRows) {
				return AttemptClaim{}, ErrStaleAttempt
			} else if err != nil {
				return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL remote claim")
			}
			if planning && !folders.HandIn {
				return AttemptClaim{}, ErrRemoteClaimConflict
			}
			if !running || !active {
				return AttemptClaim{}, ErrStaleAttempt
			}
			snap, scanErr := scanPostgresSnapshot(tx.QueryRowContext(ctx, pgSnapshotQuery()+`WHERE j.id=$1`, existingJob))
			if scanErr != nil {
				return AttemptClaim{}, postgresClaimContextError(ctx, "read retried PostgreSQL remote claim")
			}
			claim := AttemptClaim{Job: snap, Attempt: AttemptHandle{JobID: existingJob, Generation: existingGeneration, OwnerToken: existingToken, WorkerID: workerID, BootID: bootID}}
			var settings claimSettings
			if json.Unmarshal([]byte(savedHarness), &settings) != nil {
				return AttemptClaim{}, ErrInvalidInput
			}
			if !folders.TicketTasks {
				var task bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_ticket_task_runs WHERE job_id=$1)`, claim.Job.ID).Scan(&task); err != nil {
					return AttemptClaim{}, err
				}
				if task {
					return AttemptClaim{}, ErrNoQueuedJobs
				}
			}
			if settings.Step != nil && !folders.TicketSteps {
				return AttemptClaim{}, ErrRemoteClaimConflict
			}
			claim.Review, claim.StepPrompt = settings.Review, settings.StepPrompt
			claim.Harness, claim.Attempt.criteria = settings.HarnessSelection, settings.Criteria
			claim.TicketStart = settings.TicketStart
			claim.WorkingNotes = settings.WorkingNotes
			if moving || database != claim.WorkingNotes {
				return AttemptClaim{}, ErrStaleAttempt
			}
			if snap.Request.NoPublish && !folders.NoPublish {
				return AttemptClaim{}, ErrNoQueuedJobs
			}
			if claim.WorkingNotes && (!folders.WorkingNotes || len(snap.Request.Sources) > 0 && !folders.NoteSources || snap.Request.WebResearch && !folders.NoteResearch) {
				return AttemptClaim{}, ErrRemoteClaimConflict
			}
			if threadSessions {
				if err := loadClaimThread(ctx, tx, &claim); err != nil {
					return AttemptClaim{}, err
				}
			}
			if err := s.claimComments(ctx, tx, &claim.Job, true, true); err != nil {
				return AttemptClaim{}, err
			}
			if settings.History != nil {
				if err := s.claimHistory(ctx, tx, &claim, settings.History, true); err != nil {
					return AttemptClaim{}, err
				}
			}
			if err = tx.Commit(); err != nil {
				return AttemptClaim{}, postgresClaimContextError(ctx, "commit PostgreSQL remote claim retry")
			}
			return claim, nil
		}
		if !errors.Is(lookupErr, sql.ErrNoRows) {
			return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL remote claim")
		}
	}
	if len(folders.Names) > 0 {
		repositories = append(repositories, folders.Names...)
		if !validRemoteRepositoryAliases(repositories) {
			return AttemptClaim{}, ErrInvalidInput
		}
	}
	if len(folders.ResearchNotebooks) > 0 && !validRemoteRepositoryAliases(folders.ResearchNotebooks) {
		return AttemptClaim{}, ErrInvalidInput
	}
	if slices.ContainsFunc(folders.FormerWorkerIDs, func(id string) bool { return !validPostgresOwnerID(id) }) {
		return AttemptClaim{}, ErrInvalidInput
	}
	if claimID != "" && bound && len(selections) == 0 {
		return AttemptClaim{}, ErrNoQueuedJobs
	}
	var destinations []string
	if threadSessions && folders.TicketStart {
		destinations = append(destinations, freshDestination(workerID, "", 0))
	}
	agentNames := make([]string, 0, len(selections))
	for _, candidate := range selections {
		agentNames = append(agentNames, candidate.Agent)
		if threadSessions && (candidate.SessionRevision != 0 || folders.TicketStart) {
			destinations = append(destinations, freshDestination(workerID, candidate.Agent, candidate.SessionRevision))
		}
	}
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+2); err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "lock PostgreSQL worker capacity")
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM factory_jobs WHERE status='running'`)
	if err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL worker capacity")
	}
	s.recoveryMu.RLock()
	running := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			s.recoveryMu.RUnlock()
			_ = rows.Close()
			return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL worker capacity")
		}
		if _, recoveryNeeded := s.recoveryNeeded[id]; !recoveryNeeded {
			running++
		}
	}
	rowsErr := rows.Err()
	s.recoveryMu.RUnlock()
	_ = rows.Close()
	if rowsErr != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL worker capacity")
	}
	if running >= s.config.MaxConcurrentJobs {
		return AttemptClaim{}, ErrNoWorkerSlots
	}
	var requestedAgent string
	var source, project string
	// A move can also insert the first home row. Keep that switch out of the claim transaction.
	if _, err = tx.ExecContext(ctx, "LOCK TABLE factory_notebook_homes IN SHARE MODE"); err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "lock notebook homes")
	}
	if err := s.refuseOldCombines(ctx, tx); err != nil {
		return AttemptClaim{}, err
	}
	var missing, workingNotes bool
	var ticketStart int
	var review RemotePublicationPolicy
	policies, _ := json.Marshal(folders.ReviewDestinations)
	id, err := s.nextRun(ctx, tx, s, folders.Sandboxed, func(after int64) (id string, sequence int64, err error) {
		if claimID == "" {
			// Jobs that name an agent need an agent-aware Worker claim, so the local claim skips them.
			err = tx.QueryRowContext(ctx, `SELECT j.id, j.queue_sequence, '' FROM factory_jobs j WHERE j.status='queued' AND j.queue_sequence>$1
				AND NOT EXISTS(SELECT 1 FROM factory_ticket_task_runs WHERE job_id=j.id)
 AND COALESCE(j.request_json::jsonb->>'agent','')=''
				AND COALESCE(j.request_json::jsonb->>'web_research','false')='false'
                AND NOT EXISTS (SELECT 1 FROM factory_notebook_homes home WHERE home.notebook=j.request_json::jsonb->>'repository' AND (home.home='database' OR home.state<>'ready'))
				AND j.request_json::jsonb->>'update_of' IS NULL
				AND NOT EXISTS (SELECT 1 FROM factory_thread_jobs m JOIN factory_threads t ON t.id=m.thread_id WHERE m.job_id=j.id AND t.thread_sessions)
				ORDER BY j.queue_sequence LIMIT 1 FOR UPDATE OF j SKIP LOCKED`, after).Scan(&id, &sequence, &requestedAgent)
		} else {
			// Check Thread order under the capacity lock, including predecessors this worker cannot claim.
			err = tx.QueryRowContext(ctx, `SELECT j.id, j.queue_sequence, COALESCE(j.request_json::jsonb->>'agent',''),
                COALESCE(files.worker_id,''), COALESCE(files.missing,false), j.request_json::jsonb->>'repository',
                retry.resume_start, COALESCE(home.home='database',false)
                FROM factory_jobs j
                LEFT JOIN factory_notebook_homes home ON home.notebook=j.request_json::jsonb->>'repository'
				LEFT JOIN factory_thread_jobs m ON m.job_id=j.id
				LEFT JOIN factory_threads t ON t.id=m.thread_id
                `+postgresFilesSource("j.request_json::jsonb->>'repository'=ANY($6::text[])")+`
                CROSS JOIN LATERAL (SELECT $12::jsonb->(j.request_json::jsonb->>'repository') AS settings) destination
				WHERE j.status='queued' AND j.queue_sequence>$5 AND (t.id IS NULL OR t.thread_sessions=$2)
 AND (t.plan_goal IS NULL OR $8)
 AND ($22 OR NOT EXISTS(SELECT 1 FROM factory_ticket_task_runs WHERE job_id=j.id))
 AND ($16 OR NOT EXISTS(SELECT 1 FROM factory_ticket_steps WHERE job_id=j.id))
				AND ($21 OR j.request_json::jsonb->>'no_publish' IS DISTINCT FROM 'true')
				AND ($17 OR j.request_json::jsonb->>'update_of' IS NULL)
				AND (j.request_json::jsonb->>'reply' IS NULL OR j.created_at < $10
					OR NOT (j.request_json::jsonb->>'agent'=ANY($9::text[])))
				AND COALESCE(home.state,'ready')='ready'
                AND CASE WHEN home.home='database' THEN $18 AND ($19 OR j.request_json::jsonb->>'sources' IS NULL)
                    AND ($20 OR j.request_json::jsonb->>'web_research' IS DISTINCT FROM 'true') AND j.request_json::jsonb->>'combine' IS NULL
                    ELSE j.request_json::jsonb->>'repository'=ANY(CASE WHEN j.request_json::jsonb->>'web_research'='true'
                    THEN $4::text[] ELSE $1::text[] END) END
				AND (COALESCE(j.request_json::jsonb->>'agent','')='' OR j.request_json::jsonb->>'agent'=ANY($3::text[]))
				AND NOT EXISTS (
					SELECT 1 FROM factory_thread_jobs member
					JOIN factory_thread_jobs earlier ON earlier.thread_id=member.thread_id AND earlier.position<member.position
					JOIN factory_jobs predecessor ON predecessor.id=earlier.job_id
					WHERE member.job_id=j.id AND predecessor.status IN ('queued','running')
				)
				AND ($15 OR retry.resume_start=0)
                AND ((COALESCE(files.worker_id=ANY($7::text[]),true) AND files.missing IS NOT TRUE)
                 OR (t.completed_at IS NULL AND NOT EXISTS (SELECT 1 FROM factory_ticket_steps WHERE job_id=j.id AND kind='check')
                 AND ((j.request_json::jsonb->>'_fresh'=ANY($11::text[]) AND ($14 OR NOT EXISTS (
                    SELECT 1 FROM factory_thread_jobs prior JOIN factory_job_provider_outcomes result ON result.job_id=prior.job_id
                    JOIN factory_jobs prior_job ON prior_job.id=prior.job_id
                    WHERE prior.thread_id=m.thread_id AND prior_job.request_json::jsonb->>'repository'=j.request_json::jsonb->>'repository'
                    AND result.provider_json::jsonb->>'provider'='github')))
                 OR ((($15 AND files.missing) OR j.request_json::jsonb->>'agent'=ANY($13::text[])) AND `+postgresFreeFiles+`))))
				ORDER BY j.queue_sequence LIMIT 1 FOR UPDATE OF j SKIP LOCKED`, postgresTextArray(repositories), threadSessions, postgresTextArray(agentNames), postgresTextArray(folders.ResearchNotebooks), after, postgresTextArray(folders.Notebooks), postgresTextArray(append([]string{workerID}, folders.FormerWorkerIDs...)), folders.HandIn && threadSessions,
				postgresTextArray(folders.SkipReplies), folders.ReplyCutoff, postgresTextArray(destinations), string(policies), postgresTextArray(folders.MovedAgents), len(folders.ReviewDestinations) > 0, folders.TicketStart, folders.TicketSteps && threadSessions, folders.ContinuePR, folders.WorkingNotes && threadSessions, folders.NoteSources, folders.NoteResearch, folders.NoPublish, folders.TicketTasks && threadSessions).Scan(&id, &sequence, &requestedAgent, &source, &missing, &project, &ticketStart, &workingNotes)
		}
		return id, sequence, err
	})
	if errors.Is(err, sql.ErrNoRows) {
		// Runs that nextRun ended stay ended.
		if err := tx.Commit(); err != nil {
			return AttemptClaim{}, postgresClaimContextError(ctx, "commit PostgreSQL job claim")
		}
		return AttemptClaim{}, ErrNoQueuedJobs
	}
	if err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL queue")
	}
	if missing || source != "" && source != workerID && !slices.Contains(folders.FormerWorkerIDs, source) {
		var failure Failure
		review, failure, err = movedReview(ctx, tx, id, folders.ReviewDestinations[project])
		if err != nil {
			return AttemptClaim{}, err
		}
		if failure != "" {
			if err := s.refuseQueuedRun(ctx, tx, id, failure); err != nil {
				return AttemptClaim{}, err
			}
			if err := tx.Commit(); err != nil {
				return AttemptClaim{}, err
			}
			return AttemptClaim{}, ErrNoQueuedJobs
		}
	}
	// The query already limited a named agent to the selections, so a match exists here.
	var selection *HarnessSelection
	if requestedAgent == "" && len(selections) > 0 {
		selection = &selections[0]
	}
	for i := range selections {
		if requestedAgent != "" && selections[i].Agent == requestedAgent {
			selection = &selections[i]
		}
	}
	var criteria *criteriaRun
	var generation int64
	if attemptAware {
		agent := s.config.LocalHarness.Agent
		if selection != nil {
			agent = selection.Agent
		}
		criteria, err = claimCriteria(ctx, tx, id, agent)
		if err != nil {
			return AttemptClaim{}, err
		}
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT generation FROM factory_rest_worker_ownership WHERE job_id=$1),0)+1`, id).Scan(&generation); err != nil {
			return AttemptClaim{}, postgresClaimContextError(ctx, "read PostgreSQL worker generation")
		}
		if generation <= 0 {
			return AttemptClaim{}, ErrInvalidTransition
		}
		workerID = pgIdentityOrDefault(workerID, pgIdentityOrDefault(s.workerID, "worker-local"))
		bootID = pgIdentityOrDefault(bootID, pgIdentityOrDefault(s.bootID, "boot-local"))
		if _, err = tx.ExecContext(ctx, `INSERT INTO factory_rest_worker_ownership(job_id,generation,owner_token,worker_id,boot_id,lease_until) VALUES($1,$2,$3,$4,$5,clock_timestamp()+interval '1 minute') ON CONFLICT(job_id) DO UPDATE SET generation=EXCLUDED.generation,owner_token=EXCLUDED.owner_token,worker_id=EXCLUDED.worker_id,boot_id=EXCLUDED.boot_id,lease_until=EXCLUDED.lease_until`, id, generation, token, workerID, bootID); err != nil {
			return AttemptClaim{}, postgresClaimContextError(ctx, "record PostgreSQL worker ownership")
		}
		if generation > 1 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM factory_job_proof WHERE job_id=$1`, id); err != nil {
				return AttemptClaim{}, err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO factory_rest_attempt_history(job_id,generation,worker_id,boot_id) VALUES($1,$2,$3,$4)`, id, generation, workerID, bootID); err != nil {
			return AttemptClaim{}, postgresClaimContextError(ctx, "record PostgreSQL attempt history")
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='running',updated_at=clock_timestamp() WHERE id=$1 AND status='queued'`, id)
	if err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "claim PostgreSQL job")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return AttemptClaim{}, ErrNoWorkerSlots
	}
	if err = insertPostgresEvent(ctx, tx, id, "running", "Job started", s.config.MaxEventsPerJob); err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "record PostgreSQL job start")
	}
	snap, err := scanPostgresSnapshot(tx.QueryRowContext(ctx, pgSnapshotQuery()+`WHERE j.id=$1`, id))
	if err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "read claimed PostgreSQL job")
	}
	claim := AttemptClaim{Job: snap, WorkingNotes: workingNotes}
	claim.Attempt.WorkerID = workerID
	if selection != nil {
		claim.Harness = *selection
	} else if attemptAware && claimID == "" {
		claim.Harness = s.config.LocalHarness
	}
	if threadSessions {
		if err := loadClaimThread(ctx, tx, &claim); err != nil {
			return AttemptClaim{}, err
		}
	}
	if !workingNotes && folders.TicketStart && claim.PriorWork && !slices.Contains(folders.Notebooks, project) {
		claim.TicketStart = ticketStart
		if claim.FreshCopy || review.Moved || missing {
			claim.TicketStart = claim.ThreadPosition
		}
	}
	settings := claimSettings{WorkingNotes: workingNotes, HarnessSelection: claim.Harness, Criteria: criteria, TicketStart: claim.TicketStart}
	if claimID != "" && folders.TicketSteps {
		if err := s.prepareStep(ctx, tx, &claim, &settings); err != nil {
			return AttemptClaim{}, err
		}
		claim.Review, claim.StepPrompt = settings.Review, settings.StepPrompt
	}
	moved := claimID != "" && claim.ThreadPosition > 1 && (folders.TicketFiles || claim.Harness.SessionRevision != 0 || settings.Step != nil || claim.TicketStart != 0) && snap.Request.Reply == nil
	if moved {
		// Comment writers lock this row. No note can land between delivery and the history boundary.
		if _, err := tx.ExecContext(ctx, `SELECT id FROM factory_threads WHERE id=$1 FOR UPDATE`, claim.ThreadID); err != nil {
			return AttemptClaim{}, err
		}
	}
	if !slices.Contains(folders.Notebooks, snap.Request.Repository) {
		if err := s.claimComments(ctx, tx, &claim.Job, false, true); err != nil {
			return AttemptClaim{}, err
		}
	}
	if claimID != "" {
		claim.Job.ClaimedAgent = claim.Harness.Agent
		if moved {
			settings.History = &historyBoundary{}
			if err := s.claimHistory(ctx, tx, &claim, settings.History, false); err != nil {
				return AttemptClaim{}, err
			}
		}
		data, err := json.Marshal(settings)
		if err != nil {
			return AttemptClaim{}, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO factory_rest_remote_claims(claim_id,job_id,generation,worker_id,boot_id,owner_token,repository_capability_hash,harness_json) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, claimID, id, generation, workerID, bootID, token, repositoryCapabilityHash, string(data)); err != nil {
			return AttemptClaim{}, postgresClaimContextError(ctx, "record PostgreSQL remote claim")
		}
		if review.Moved && !snap.Request.NoPublish {
			// Bind the review with ownership so a repeated claim cannot switch projects.
			if err := saveRemotePolicy(ctx, tx, id, generation, review); err != nil {
				return AttemptClaim{}, err
			}
		}
	}
	if err = ctx.Err(); err != nil {
		return AttemptClaim{}, err
	}
	if err = tx.Commit(); err != nil {
		return AttemptClaim{}, postgresClaimContextError(ctx, "commit PostgreSQL job claim")
	}
	if attemptAware {
		claim.Attempt = AttemptHandle{JobID: id, Generation: generation, OwnerToken: token, WorkerID: workerID, BootID: bootID, criteria: criteria}
	}
	return claim, nil
}

func loadClaimThread(ctx context.Context, tx *sql.Tx, claim *AttemptClaim) error {
	// Neither a canceled queue entry nor a disposable Check made a kept copy.
	target := freshDestination(claim.Attempt.WorkerID, claim.Harness.Agent, claim.Harness.SessionRevision)
	if claim.Job.Request.Agent == "" {
		target = freshDestination(claim.Attempt.WorkerID, "", 0)
	}
	err := tx.QueryRowContext(ctx, `SELECT j.thread_id, j.position, EXISTS (
        SELECT 1 FROM factory_thread_jobs earlier JOIN factory_rest_attempt_history a ON a.job_id=earlier.job_id
        WHERE earlier.thread_id=j.thread_id AND earlier.position<j.position
        AND NOT EXISTS (SELECT 1 FROM factory_ticket_steps WHERE job_id=earlier.job_id AND kind='check')
    ), COALESCE(run.request_json::jsonb->>'_fresh'=$2,false)
    FROM factory_thread_jobs j JOIN factory_jobs run ON run.id=j.job_id WHERE j.job_id=$1`, claim.Job.ID, target).Scan(&claim.ThreadID, &claim.ThreadPosition, &claim.PriorWork, &claim.FreshCopy)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return postgresClaimContextError(ctx, "read PostgreSQL remote claim Thread membership")
	}
	return nil
}

func postgresTextArray(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = `"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`) + `"`
	}
	return "{" + strings.Join(quoted, ",") + "}"
}

func pgIdentityOrDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func postgresClaimContextError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New(message)
}

func (s *PostgresStore) ClaimNext() (Snapshot, error) {
	claim, err := s.claimNext(false)
	return claim.Job, err
}
func (s *PostgresStore) ClaimNextAttempt() (AttemptClaim, error) { return s.claimNext(true) }

// ClaimNextAttemptForWorker atomically records the authenticated remote
// Worker's attribution as part of the durable claim transaction.
func (s *PostgresStore) ClaimNextAttemptForWorker(workerID, bootID string) (AttemptClaim, error) {
	if !validPostgresOwnerID(workerID) || !validPostgresOwnerID(bootID) {
		return AttemptClaim{}, ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.claimNextContext(ctx, true, workerID, bootID, "", nil, false, nil, false, nil, FolderEligibility{})
}

// ClaimRemoteAttempt returns the same attempt when claimID is retried while its
// exact lease is still active. A completed or expired claim is stale, never a
// new claim. Claim IDs are globally unique across workers and boots.
func (s *PostgresStore) ClaimRemoteAttempt(ctx context.Context, claimID, workerID, bootID string, repositories []string, threadSessions bool) (AttemptClaim, error) {
	if ctx == nil || !validPostgresOwnerID(claimID) || !validPostgresOwnerID(workerID) || !validPostgresOwnerID(bootID) {
		return AttemptClaim{}, ErrInvalidInput
	}
	return s.claimNextContext(ctx, true, workerID, bootID, claimID, repositories, threadSessions, nil, false, nil, FolderEligibility{})
}

// Empty selections permit exact replay only, never new allocation.
func (s *PostgresStore) ClaimRemoteAttemptWithHarness(ctx context.Context, claimID, workerID, bootID string, repositories []string, threadSessions bool, agents []string, selections []HarnessSelection) (AttemptClaim, error) {
	return s.claimNextContext(ctx, true, workerID, bootID, claimID, repositories, threadSessions, agents, true, selections, FolderEligibility{})
}

// FolderEligibility is what the Worker reports now, not its fixed capabilities.
type FolderEligibility struct {
	NoPublish    bool
	WorkingNotes bool
	// NoteSources and NoteResearch say that the Worker can also give the agent the documents and web pages of a ticket
	// whose notes are in the database.
	NoteSources        bool
	NoteResearch       bool
	TicketSteps        bool
	TicketTasks        bool
	TicketFiles        bool
	TicketStart        bool
	MovedAgents        []string
	ReviewDestinations map[string]RemotePublicationPolicy
	Notebooks          []string
	Names              []string
	ResearchNotebooks  []string
	// Sandboxed is the Worker's word that its agents run in the sandbox, which keeps the projects of two runs apart.
	// Factory trusts the report and has no proof of it. Without it, a Worker gets no run of a limited project.
	Sandboxed  bool
	HandIn     bool
	ContinuePR bool
	// SkipReplies names agents that can run jobs but cannot answer mentions on this Worker.
	SkipReplies []string
	// Replies older than this are claimed only to mark them failed.
	ReplyCutoff time.Time
	// FormerWorkerIDs are the IDs this Worker had before. It still has the files of the runs recorded under them.
	// Factory trusts the report, as it trusts the ID itself.
	FormerWorkerIDs []string
}

// ClaimRemoteAttemptWithFolders applies folder readiness only to new assignments.
func (s *PostgresStore) ClaimRemoteAttemptWithFolders(ctx context.Context, claimID, workerID, bootID string, repositories []string, folders FolderEligibility, threadSessions bool, agents []string, selections []HarnessSelection) (AttemptClaim, error) {
	return s.claimNextContext(ctx, true, workerID, bootID, claimID, repositories, threadSessions, agents, true, selections, folders)
}

func (s *PostgresStore) WaitClaim(ctx context.Context) (Snapshot, error) {
	c, e := s.waitClaim(ctx, false)
	return c.Job, e
}
func (s *PostgresStore) WaitClaimAttempt(ctx context.Context) (AttemptClaim, error) {
	return s.waitClaim(ctx, true)
}
func (s *PostgresStore) waitClaim(ctx context.Context, attempt bool) (AttemptClaim, error) {
	if ctx == nil {
		return AttemptClaim{}, ErrInvalidInput
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return AttemptClaim{}, err
		}
		c, err := s.claimNextContext(ctx, attempt, "", "", "", nil, false, nil, false, nil, FolderEligibility{})
		if err == nil {
			return c, nil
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

func (s *PostgresStore) Close() {
	s.closeOnce.Do(func() {
		s.admitMu.Lock()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.admitMu.Unlock()
		if !s.cancelQueuedOnClose {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return
		}
		defer tx.Rollback()
		rows, err := tx.QueryContext(ctx, `SELECT id FROM factory_jobs WHERE status='queued' ORDER BY queue_sequence FOR UPDATE`)
		if err != nil {
			return
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) != nil {
				_ = rows.Close()
				return
			}
			ids = append(ids, id)
		}
		if rows.Err() != nil {
			_ = rows.Close()
			return
		}
		_ = rows.Close()
		for _, id := range ids {
			threadID, priorStatus, transitionErr := postgresThreadDoneTransition(ctx, tx, id)
			if transitionErr != nil {
				return
			}
			if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='canceled',updated_at=clock_timestamp() WHERE id=$1 AND status='queued'`, id); err != nil {
				return
			}
			if err := insertPostgresEvent(ctx, tx, id, "canceled", "Manager closed before job started", s.config.MaxEventsPerJob); err != nil {
				return
			}
			if transitionErr := s.recordPostgresDoneTransition(ctx, tx, id, threadID, priorStatus); transitionErr != nil {
				return
			}
		}
		_ = tx.Commit()
	})
}
func (s *PostgresStore) CloseStore() error {
	s.Close()
	s.mu.Lock()
	if s.dbClosed {
		s.mu.Unlock()
		return nil
	}
	s.dbClosed = true
	s.mu.Unlock()
	return s.db.Close()
}

func (s *PostgresStore) Get(id string) (Snapshot, error) {
	if err := s.checkOpen(); err != nil {
		return Snapshot{}, err
	}
	snap, err := scanPostgresSnapshot(s.db.QueryRow(pgSnapshotQuery()+`WHERE j.id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, errors.New("read PostgreSQL job")
	}
	return snap, nil
}
func (s *PostgresStore) GetForPrincipal(id, principal string) (Snapshot, error) {
	principal, err := normalizePrincipalID(principal)
	if err != nil {
		return Snapshot{}, err
	}
	if err = s.checkOpen(); err != nil {
		return Snapshot{}, err
	}
	snap, err := scanPostgresSnapshot(s.db.QueryRow(pgSnapshotQuery()+`WHERE j.id=$1 AND `+readsJobByIDSQL("$2", "j.request_json::jsonb"), id, principal))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, errors.New("read PostgreSQL job")
	}
	return snap, nil
}

func (s *PostgresStore) ListJobs(ctx context.Context, after, snapshot uint64, limit int) (JobPage, error) {
	return s.listJobs(ctx, "", OpenProjects{All: true}, after, snapshot, limit)
}
func (s *PostgresStore) ListForPrincipal(ctx context.Context, principal string, open OpenProjects, after, snapshot uint64, limit int) (JobPage, error) {
	principal, err := normalizePrincipalID(principal)
	if err != nil {
		return JobPage{}, err
	}
	return s.listJobs(ctx, principal, open, after, snapshot, limit)
}
func (s *PostgresStore) listJobs(ctx context.Context, principal string, open OpenProjects, after, snapshot uint64, limit int) (JobPage, error) {
	if err := validateJobPageRequest(ctx, after, snapshot, limit); err != nil {
		return JobPage{}, err
	}
	if err := s.checkOpen(); err != nil {
		return JobPage{}, err
	}
	if snapshot == 0 {
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(queue_sequence),0) FROM factory_jobs`).Scan(&snapshot); err != nil {
			return JobPage{}, errors.New("read PostgreSQL listing snapshot")
		}
	}
	q := `SELECT id,status,created_at,updated_at,queue_sequence,submitter,request_json FROM factory_jobs j WHERE queue_sequence>$1 AND queue_sequence<=$2 AND request_json::jsonb->>'reply' IS NULL`
	args := []any{after, snapshot}
	if principal != "" {
		q += ` AND submitter=$3 AND ` + readsJobSQL("j.submitter")
		args = append(args, principal)
	}
	if !open.All {
		aliases, err := open.param()
		if err != nil {
			return JobPage{}, err
		}
		args = append(args, aliases)
		q += ` AND ` + postgresProjectSQL.jobOpen(fmt.Sprintf("$%d", len(args)))
	}
	q += fmt.Sprintf(` ORDER BY queue_sequence LIMIT $%d`, len(args)+1)
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, jobPageRequestSQL(q, strings.ReplaceAll(postgresThreadStatusSQL, "$1", "request.id")), args...)
	if err != nil {
		return JobPage{}, errors.New("read PostgreSQL job listing")
	}
	defer rows.Close()
	page := JobPage{Jobs: make([]JobSummary, 0, limit), SnapshotSequence: snapshot}
	for rows.Next() {
		var summary JobSummary
		var status string
		var sequence uint64
		var raw string
		if err := rows.Scan(&summary.ID, &status, &summary.CreatedAt, &summary.UpdatedAt, &sequence, &summary.Submitter, &raw, &summary.RequestStatus, &summary.RequestClosed); err != nil {
			return JobPage{}, errors.New("decode PostgreSQL job listing")
		}
		if len(page.Jobs) == limit {
			page.HasMore = true
			break
		}
		var request Request
		if err := json.Unmarshal([]byte(raw), &request); err != nil {
			return JobPage{}, errors.New("decode PostgreSQL job listing")
		}
		summary.Status, summary.Title = Status(status), TaskTitle(request.Task)
		page.Jobs = append(page.Jobs, summary)
		page.NextSequence = sequence
	}
	if err := rows.Err(); err != nil {
		return JobPage{}, errors.New("read PostgreSQL job listing")
	}
	if !page.HasMore {
		page.NextSequence = 0
	}
	return page, nil
}

func (s *PostgresStore) History(id string) (History, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, h, e := s.EventStreamState(ctx, id)
	return h, e
}
func (s *PostgresStore) EventStreamState(ctx context.Context, id string) (Snapshot, History, error) {
	if ctx == nil {
		return Snapshot{}, History{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, History{}, err
	}
	if err := s.checkOpen(); err != nil {
		return Snapshot{}, History{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, History{}, errors.New("read PostgreSQL job history")
	}
	defer tx.Rollback()
	snap, err := scanPostgresSnapshot(tx.QueryRowContext(ctx, pgSnapshotQuery()+`WHERE j.id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, History{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, History{}, errors.New("read PostgreSQL job record")
	}
	h := History{JobID: id}
	if err = tx.QueryRowContext(ctx, `SELECT event_sequence,history_truncated FROM factory_jobs WHERE id=$1`, id).Scan(&h.LatestSequence, &h.Truncated); err != nil {
		return Snapshot{}, History{}, errors.New("read PostgreSQL history metadata")
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,at,type,message FROM factory_job_events WHERE job_id=$1 ORDER BY sequence`, id)
	if err != nil {
		return Snapshot{}, History{}, errors.New("read PostgreSQL job history")
	}
	for rows.Next() {
		var e Event
		if err = rows.Scan(&e.Sequence, &e.At, &e.Type, &e.Message); err != nil {
			_ = rows.Close()
			return Snapshot{}, History{}, errors.New("decode PostgreSQL history")
		}
		h.Events = append(h.Events, e)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return Snapshot{}, History{}, errors.New("read PostgreSQL job history")
	}
	_ = rows.Close()
	h.Worker = cloneWorker(snap.Worker)
	h.Progress = cloneProgress(snap.Progress)
	if err = ctx.Err(); err != nil {
		return Snapshot{}, History{}, err
	}
	if err = tx.Commit(); err != nil {
		return Snapshot{}, History{}, errors.New("finish PostgreSQL history read")
	}
	return snap, h, nil
}

func (s *PostgresStore) AddEvent(id, typ, msg string) error {
	typ, msg = strings.TrimSpace(typ), strings.TrimSpace(msg)
	if !validText(typ, 1, 64, false) || !validText(msg, 0, maxEventBytes, true) {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	if err = s.lockPostgresJob(ctx, tx, id); err != nil {
		return err
	}
	var owned bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1)`, id).Scan(&owned); err != nil {
		return errors.New("read PostgreSQL worker ownership")
	}
	if owned {
		return ErrStaleAttempt
	}
	res, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=clock_timestamp() WHERE id=$1`, id)
	if err != nil {
		return errors.New("update PostgreSQL job")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	if err = insertPostgresEvent(ctx, tx, id, typ, msg, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record PostgreSQL job event")
	}
	return tx.Commit()
}
func (s *PostgresStore) AddEventForAttempt(a AttemptHandle, typ, msg string) error {
	typ, msg = strings.TrimSpace(typ), strings.TrimSpace(msg)
	if !validAttemptHandle(a) || !validText(typ, 1, 64, false) || !validText(msg, 0, maxEventBytes, true) {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=clock_timestamp() WHERE id=$1`, a.JobID); err != nil {
		return errors.New("update PostgreSQL job event")
	}
	if err = insertPostgresEvent(ctx, tx, a.JobID, typ, msg, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record PostgreSQL job event")
	}
	return tx.Commit()
}

func (s *PostgresStore) SetAttemptIdentity(a AttemptHandle) error {
	if !validAttemptHandle(a) {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `UPDATE factory_rest_worker_ownership SET worker_id=$4,boot_id=$5 WHERE job_id=$1 AND generation=$2 AND owner_token=$3`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local"))
	if err != nil {
		return errors.New("record PostgreSQL worker identity")
	}
	return tx.Commit()
}

func (s *PostgresStore) RecordProgressForAttempt(a AttemptHandle, progress ProgressSummary) error {
	if !validProgress(progress) {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_progress(job_id,stage,state) VALUES($1,$2,$3) ON CONFLICT(job_id) DO UPDATE SET stage=EXCLUDED.stage,state=EXCLUDED.state,updated_at=clock_timestamp()`, a.JobID, progress.Stage, progress.State); err != nil {
		return errors.New("record PostgreSQL stage progress")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=clock_timestamp() WHERE id=$1`, a.JobID); err != nil {
		return errors.New("update PostgreSQL progress timestamp")
	}
	return tx.Commit()
}

func (s *PostgresStore) HeartbeatAttempt(a AttemptHandle) error {
	if !validAttemptHandle(a) {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()+interval '1 minute' WHERE job_id=$1 AND generation=$2 AND owner_token=$3 AND worker_id=$4 AND boot_id=$5 AND lease_until>clock_timestamp()`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local"))
	if err != nil {
		return errors.New("renew PostgreSQL worker lease")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleAttempt
	}
	return tx.Commit()
}

// HeartbeatRemoteAttempt renews a live attempt and reports cancellation as
// successful state, separate from transport or database errors.
func (s *PostgresStore) HeartbeatRemoteAttempt(a AttemptHandle) (bool, error) {
	if !validAttemptHandle(a) {
		return false, ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE factory_rest_worker_ownership o SET lease_until=clock_timestamp()+interval '1 minute' WHERE o.job_id=$1 AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5 AND o.lease_until>clock_timestamp() AND EXISTS (SELECT 1 FROM factory_rest_remote_claims c WHERE c.job_id=o.job_id AND c.generation=o.generation AND c.worker_id=o.worker_id AND c.boot_id=o.boot_id AND c.owner_token=o.owner_token)`, a.JobID, a.Generation, a.OwnerToken, a.WorkerID, a.BootID)
	if err != nil {
		return false, errors.New("renew PostgreSQL worker lease")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, ErrStaleAttempt
	}
	var cancellationRequested bool
	if err := tx.QueryRowContext(ctx, `SELECT cancellation_requested FROM factory_jobs WHERE id=$1`, a.JobID).Scan(&cancellationRequested); err != nil {
		return false, errors.New("read PostgreSQL cancellation request")
	}
	if err := tx.Commit(); err != nil {
		return false, errors.New("commit PostgreSQL worker heartbeat")
	}
	return cancellationRequested, nil
}

func (s *PostgresStore) beginAttempt(ctx context.Context, a AttemptHandle) (*sql.Tx, error) {
	if !validAttemptHandle(a) {
		return nil, ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errors.New("PostgreSQL job store unavailable")
	}
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND j.status='running' AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5 AND o.lease_until>clock_timestamp())`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local")).Scan(&valid)
	if err != nil {
		_ = tx.Rollback()
		return nil, errors.New("read PostgreSQL worker ownership")
	}
	if !valid {
		var running, expired bool
		checkErr := tx.QueryRowContext(ctx, `SELECT j.status='running', (o.job_id IS NULL OR o.lease_until<=clock_timestamp()) FROM factory_jobs j LEFT JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1`, a.JobID).Scan(&running, &expired)
		_ = tx.Rollback()
		if checkErr == nil && running && expired {
			s.recoveryMu.Lock()
			s.recoveryNeeded[a.JobID] = struct{}{}
			s.recoveryMu.Unlock()
		}
		return nil, ErrStaleAttempt
	}
	var lockedID string
	if err = tx.QueryRowContext(ctx, `SELECT j.id FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND j.status='running' AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5 AND o.lease_until>clock_timestamp() FOR UPDATE OF j,o`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local")).Scan(&lockedID); errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return nil, ErrStaleAttempt
	} else if err != nil {
		_ = tx.Rollback()
		return nil, errors.New("lock PostgreSQL worker ownership")
	}
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND j.status='running' AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5 AND o.lease_until>clock_timestamp())`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local")).Scan(&valid); err != nil {
		_ = tx.Rollback()
		return nil, errors.New("revalidate PostgreSQL worker lease")
	}
	if !valid {
		_ = tx.Rollback()
		return nil, ErrStaleAttempt
	}
	return tx, nil
}
func (s *PostgresStore) lockPostgresJob(ctx context.Context, tx *sql.Tx, id string) error {
	var status string
	err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1 FOR UPDATE`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return errors.New("read PostgreSQL job state")
	}
	return nil
}

func (s *PostgresStore) RecordProviderAttemptForAttempt(a AttemptHandle, p ProviderAttempt) error {
	if !validAttemptHandle(a) || p.Generation != a.Generation || validateProviderAttempt(p) != nil || p.Branch != "factory/job/"+a.JobID || !validCommitID(p.Commit) {
		return ErrInvalidInput
	}
	return s.recordProviderAttempt(a.JobID, &a, p)
}
func (s *PostgresStore) RecordRemoteProviderIntent(a AttemptHandle, p ProviderAttempt) error {
	if !validAttemptHandle(a) || p.Generation != a.Generation || validateProviderAttempt(p) != nil || p.Branch != "factory/job/"+a.JobID || !validCommitID(p.Commit) || p.Uncertain {
		return ErrInvalidInput
	}
	return s.recordProviderIntent(a.JobID, &a, p, true, nil)
}

func (s *PostgresStore) recordProviderAttempt(id string, a *AttemptHandle, p ProviderAttempt) error {
	return s.recordProviderIntent(id, a, p, false, nil)
}

func (s *PostgresStore) recordProviderIntent(id string, a *AttemptHandle, p ProviderAttempt, remote bool, description []byte) error {
	encoded, _ := json.Marshal(p)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tx *sql.Tx
	var err error
	if a != nil {
		tx, err = s.beginAttempt(ctx, *a)
	} else {
		if err = s.checkAccepting(); err != nil {
			return err
		}
		tx, err = s.db.BeginTx(ctx, nil)
		if err == nil {
			err = s.lockPostgresJob(ctx, tx, id)
		}
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := rejectReplyWrite(ctx, tx, id); err != nil {
		return err
	}
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1`, id).Scan(&status); err != nil {
		return ErrNotFound
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	if remote {
		var claimed, canceled bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_remote_claims WHERE job_id=$1 AND generation=$2 AND worker_id=$3 AND boot_id=$4 AND owner_token=$5),cancellation_requested FROM factory_jobs WHERE id=$1`, id, a.Generation, a.WorkerID, a.BootID, a.OwnerToken).Scan(&claimed, &canceled); err != nil {
			return errors.New("validate PostgreSQL remote publication intent")
		}
		if !claimed {
			return ErrStaleAttempt
		}
		if canceled {
			return ErrCancellationPending
		}
		var policyJSON string
		err = tx.QueryRowContext(ctx, `SELECT policy_json FROM factory_rest_remote_publication_policy WHERE job_id=$1 AND generation=$2`, id, a.Generation).Scan(&policyJSON)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidTransition
		}
		if err != nil {
			return errors.New("read remote publication intent policy")
		}
		var policy RemotePublicationPolicy
		if json.Unmarshal([]byte(policyJSON), &policy) != nil || !policy.valid() || policy.Provider == "" {
			return ErrInvalidInput
		}
		if p.Provider == "" && p.Repository == "" {
			p.Provider, p.Repository = policy.Provider, policy.Repository
			p.Branch = policy.TargetBranch(id)
		}
		if policy.Provider != p.Provider || policy.Repository != p.Repository || policy.TargetBranch(id) != p.Branch {
			return ErrInvalidInput
		}
		encoded, _ = json.Marshal(p)
	}
	var prior string
	err = tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=$1`, id).Scan(&prior)
	if err == nil {
		if prior != string(encoded) {
			return ErrInvalidTransition
		}
		return tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return errors.New("read PostgreSQL provider attempt")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_provider_attempts(job_id,attempt_json,updated_at) VALUES($1,$2,clock_timestamp())`, id, string(encoded)); err != nil {
		return errors.New("record PostgreSQL provider attempt")
	}
	if len(description) > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO factory_deliveries(job_id,worker_id,generation,commit_id,description) VALUES($1,$2,$3,$4,$5)`, id, a.WorkerID, a.Generation, p.Commit, string(description)); err != nil {
			return errors.New("record PostgreSQL delivery intent")
		}
	}
	return tx.Commit()
}
func (s *PostgresStore) MarkProviderAttemptUncertainForAttempt(a AttemptHandle) error {
	return s.markProviderUncertain(a.JobID, &a)
}
func (s *PostgresStore) markProviderUncertain(id string, a *AttemptHandle) error {
	if a == nil {
		if err := s.checkAccepting(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tx *sql.Tx
	var err error
	if a != nil {
		tx, err = s.beginAttempt(ctx, *a)
	} else {
		tx, err = s.db.BeginTx(ctx, nil)
		if err == nil {
			err = s.lockPostgresJob(ctx, tx, id)
		}
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if a == nil {
		var status string
		if err = tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return errors.New("read PostgreSQL job state")
		}
		if status != string(StatusRunning) {
			return ErrInvalidTransition
		}
		var owned bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1)`, id).Scan(&owned); err != nil {
			return errors.New("read PostgreSQL worker ownership")
		}
		if owned {
			return ErrStaleAttempt
		}
	}
	var raw string
	if err = tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=$1`, id).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidTransition
	} else if err != nil {
		return errors.New("read PostgreSQL provider attempt")
	}
	var p ProviderAttempt
	if json.Unmarshal([]byte(raw), &p) != nil || validateProviderAttempt(p) != nil || !matchesStoredBranch(ctx, tx, id, p) || !validCommitID(p.Commit) {
		return errors.New("PostgreSQL provider attempt is invalid")
	}
	p.Uncertain = true
	encoded, _ := json.Marshal(p)
	if _, err = tx.ExecContext(ctx, `UPDATE factory_job_provider_attempts SET attempt_json=$2,updated_at=clock_timestamp() WHERE job_id=$1`, id, string(encoded)); err != nil {
		return errors.New("mark PostgreSQL provider attempt uncertain")
	}
	return tx.Commit()
}
func (s *PostgresStore) RecordProviderOutcomeForAttempt(a AttemptHandle, p ProviderOutcome) error {
	if !validAttemptHandle(a) || validateProviderOutcome(p) != nil {
		return ErrInvalidInput
	}
	return s.recordOutcome(a.JobID, &a, p)
}
func (s *PostgresStore) RecordProviderOutcome(id string, p ProviderOutcome) error {
	if validateProviderOutcome(p) != nil {
		return ErrInvalidInput
	}
	return s.recordOutcome(id, nil, p)
}
func (s *PostgresStore) recordOutcome(id string, a *AttemptHandle, p ProviderOutcome) error {
	encoded, _ := json.Marshal(p)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tx *sql.Tx
	var err error
	if a != nil {
		tx, err = s.beginAttempt(ctx, *a)
	} else {
		if err = s.checkAccepting(); err != nil {
			return err
		}
		tx, err = s.db.BeginTx(ctx, nil)
		if err == nil {
			err = s.lockPostgresJob(ctx, tx, id)
		}
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := rejectReplyWrite(ctx, tx, id); err != nil {
		return err
	}
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read PostgreSQL job state")
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	if a == nil {
		var owned bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1)`, id).Scan(&owned); err != nil {
			return errors.New("read PostgreSQL worker ownership")
		}
		if owned {
			return ErrStaleAttempt
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_provider_outcomes(job_id,provider_json,updated_at) VALUES($1,$2,clock_timestamp()) ON CONFLICT(job_id) DO UPDATE SET provider_json=EXCLUDED.provider_json,updated_at=EXCLUDED.updated_at`, id, string(encoded)); err != nil {
		return errors.New("record PostgreSQL provider outcome")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=clock_timestamp() WHERE id=$1`, id); err != nil {
		return errors.New("update PostgreSQL job timestamp")
	}
	return tx.Commit()
}
func (s *PostgresStore) RecordVerificationEvidenceForAttempt(a AttemptHandle, e VerificationEvidence) error {
	if !validAttemptHandle(a) || validateVerificationEvidence(e) != nil {
		return ErrInvalidInput
	}
	return s.recordEvidence(a.JobID, &a, e)
}
func (s *PostgresStore) RecordVerificationEvidence(id string, e VerificationEvidence) error {
	if validateVerificationEvidence(e) != nil {
		return ErrInvalidInput
	}
	return s.recordEvidence(id, nil, e)
}
func (s *PostgresStore) recordEvidence(id string, a *AttemptHandle, e VerificationEvidence) error {
	encoded, _ := json.Marshal(e)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tx *sql.Tx
	var err error
	if a != nil {
		tx, err = s.beginAttempt(ctx, *a)
	} else {
		if err = s.checkAccepting(); err != nil {
			return err
		}
		tx, err = s.db.BeginTx(ctx, nil)
		if err == nil {
			err = s.lockPostgresJob(ctx, tx, id)
		}
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if invalidReplyEvidence(e) {
		if err := rejectReplyWrite(ctx, tx, id); err != nil {
			return err
		}
	}
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read PostgreSQL job state")
	}
	if status != string(StatusRunning) {
		return ErrInvalidTransition
	}
	if a == nil {
		var owned bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1)`, id).Scan(&owned); err != nil {
			return errors.New("read PostgreSQL worker ownership")
		}
		if owned {
			return ErrStaleAttempt
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES($1,$2,clock_timestamp()) ON CONFLICT(job_id) DO UPDATE SET evidence_json=EXCLUDED.evidence_json,updated_at=EXCLUDED.updated_at`, id, string(encoded)); err != nil {
		return errors.New("record PostgreSQL verification evidence")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET updated_at=clock_timestamp() WHERE id=$1`, id); err != nil {
		return errors.New("update PostgreSQL job timestamp")
	}
	return tx.Commit()
}

// FinishRemoteAttempt atomically persists a bounded worker outcome and its
// evidence with the terminal job and attempt-history transition. Exact retries
// succeed after commit; conflicting or stale retries are rejected.
func (s *PostgresStore) FinishRemoteAttempt(a AttemptHandle, status Status, evidence VerificationEvidence) error {
	return s.finishRemoteAttempt(a, status, evidence, nil, nil)
}

func (s *PostgresStore) finishRemoteAttempt(a AttemptHandle, status Status, evidence VerificationEvidence, publication *RemotePublicationResult, plan *HandInPlan) error {
	if publication != nil {
		if publication.Outcome != nil && (validateProviderOutcome(*publication.Outcome) != nil || status != StatusSucceeded || publication.Uncertain) {
			return ErrInvalidInput
		}
		if publication.Uncertain && status != StatusFailed {
			return ErrInvalidInput
		}
	}
	if !validAttemptHandle(a) || !status.Terminal() || validateVerificationEvidence(evidence) != nil {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	taskRun, err := lockTaskAdmission(ctx, tx, a.JobID)
	if err == nil && plan != nil && plan.Tasks != nil {
		_, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1)
	}
	if err != nil {
		return err
	}
	// Match beginAttempt's job-then-ownership lock order, but do not require a
	// live lease yet: an exact retry arrives after the first result releases it.
	var replyJob, ticket, noPublish bool
	err = tx.QueryRowContext(ctx, `SELECT j.request_json::jsonb->>'reply' IS NOT NULL,EXISTS(SELECT FROM factory_thread_jobs t WHERE t.job_id=j.id),COALESCE(j.request_json::jsonb->>'no_publish'='true',false) FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5 FOR UPDATE OF j,o`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local")).Scan(&replyJob, &ticket, &noPublish)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStaleAttempt
	}
	if err != nil {
		return errors.New("lock PostgreSQL remote result ownership")
	}
	held := evidence.Failure == FailureSecret
	if held != (publication != nil && publication.Held != nil) {
		return ErrInvalidInput
	}
	// A moved review lookup can fail before intent. A description edit always follows a send.
	refused := held || evidence.Failure.PushRefused() || evidence.Failure.DescriptionRefused() || publication != nil && evidence.Failure.ReviewRefused()
	if publication != nil && publication.NotSent && (refused || publication.Uncertain || publication.Outcome != nil || status != StatusFailed && status != StatusCanceled) {
		return ErrInvalidInput
	}
	if refused && (publication == nil || publication.Uncertain || publication.Outcome != nil) {
		return ErrInvalidInput
	}
	if evidence.Failure != "" && status != StatusFailed || evidence.AwaitingAnswer != nil && status != StatusSucceeded {
		return ErrInvalidInput
	}
	if noPublish && publication != nil || replyJob && (publication != nil || invalidReplyEvidence(evidence)) {
		return ErrInvalidInput
	}
	// Bind the Worker's mode to the original Controller selection, even on a retry after settings changed.
	var saved string
	err = tx.QueryRowContext(ctx, `SELECT harness_json FROM factory_rest_remote_claims WHERE job_id=$1 AND generation=$2 AND worker_id=$3 AND boot_id=$4 AND owner_token=$5`, a.JobID, a.Generation, a.WorkerID, a.BootID, a.OwnerToken).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStaleAttempt
	}
	if err != nil {
		return errors.New("validate PostgreSQL remote claim")
	}
	var settings claimSettings
	if json.Unmarshal([]byte(saved), &settings) != nil {
		return ErrInvalidInput
	}
	if evidence.Run != nil {
		evidence.Run = &RunSummary{Isolation: evidence.Run.Isolation, Service: settings.Provider, Model: settings.Model, Usage: evidence.Run.Usage, RunFacts: settings.RunFacts}
	}
	// Preserve exact retry identity without saving the private block.
	retry := evidence
	if r := settings.Review; r != nil && status == StatusSucceeded && (r.PendingBuild != "" || r.Branch != "" && r.Commit == "") {
		return ErrInvalidTransition
	}
	if settings.Review != nil && (publication != nil || plan != nil || len(evidence.Changes) > 0 || evidence.ChangesTruncated) {
		return ErrInvalidInput
	}
	if r := settings.Criteria; r != nil && settings.Review == nil {
		r.done = r.report(&evidence, splitCriteria(evidence.Reply, r.format(), evidence.ReplyTruncated))
		retry.Reply = hashedReply(retry.Reply)
	}
	noTicket := settings.WorkingNotes && !ticket && !replyJob
	if noTicket {
		// Workers send the agent's last words with all work on these notes. Without a ticket nobody would read them.
		retry.Reply, retry.Report = hashedReply(retry.Reply), nil
		evidence.Reply, evidence.ReplyTruncated, evidence.Report = "", false, nil
	}
	encoded, err := json.Marshal(retry)
	if err != nil {
		return ErrInvalidInput
	}
	if err := s.checkRemoteResultTx(ctx, tx, a, status, string(encoded), publication); err == nil {
		return tx.Commit()
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var active, cancellationRequested bool
	if err = tx.QueryRowContext(ctx, `SELECT j.status='running' AND o.lease_until>clock_timestamp(),j.cancellation_requested FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND o.generation=$2 AND o.owner_token=$3 AND o.worker_id=$4 AND o.boot_id=$5`, a.JobID, a.Generation, a.OwnerToken, pgIdentityOrDefault(a.WorkerID, "worker-local"), pgIdentityOrDefault(a.BootID, "boot-local")).Scan(&active, &cancellationRequested); err != nil {
		return errors.New("validate PostgreSQL remote result ownership")
	}
	if !active {
		return ErrStaleAttempt
	}
	if cancellationRequested && status != StatusCanceled && (publication == nil || status != StatusFailed || (!publication.Uncertain && !refused)) {
		// Stop and send also accepts a result that won the race with the stop.
		// So does a run whose hand-in began: its notes and tickets can be there already.
		// Plain cancellation still requires the Worker to acknowledge it.
		var redirect bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_thread_entries WHERE steer_job_id=$1 AND delivery='pending') OR $2 AND EXISTS(SELECT 1 FROM factory_rest_hand_ins WHERE job_id=$1)`, a.JobID, status == StatusSucceeded).Scan(&redirect); err != nil {
			return err
		}
		if !redirect {
			return ErrCancellationPending
		}
	}
	if status == StatusCanceled && !cancellationRequested {
		return ErrCancellationNotRequested
	}
	// Legacy finishes cannot carry a provider outcome. Keep possible external
	// writes inspectable instead of accepting an incomplete terminal result.
	var providerSideEffects bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_job_provider_attempts WHERE job_id=$1) OR EXISTS(SELECT 1 FROM factory_job_provider_outcomes WHERE job_id=$1)`, a.JobID).Scan(&providerSideEffects); err != nil {
		return errors.New("check PostgreSQL remote provider state")
	}
	if providerSideEffects && publication == nil {
		return ErrInvalidTransition
	}
	if publication != nil {
		if publication.Outcome != nil {
			if _, err = tx.ExecContext(ctx, "DELETE FROM factory_deliveries WHERE job_id=$1", a.JobID); err != nil {
				return err
			}
		} else if held {
			if providerSideEffects {
				return ErrInvalidTransition
			}
			if err := holdPublication(ctx, tx, a, *publication.Held); err != nil {
				return err
			}
		} else if refused || publication.Uncertain {
			state := "check1"
			if refused {
				state = "refused"
			}
			if _, err = tx.ExecContext(ctx, "UPDATE factory_deliveries SET state=$2,changed_at=clock_timestamp() WHERE job_id=$1", a.JobID, state); err != nil {
				return err
			}
		}
		if err := recordRemotePublicationResult(ctx, tx, a, status, *publication, refused); err != nil {
			return err
		}
	}
	if settings.Step != nil || plan != nil && len(plan.Assignments) > 0 {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
			return err
		}
	}
	threadID, priorStatus, err := postgresThreadDoneTransition(ctx, tx, a.JobID)
	if err != nil {
		return err
	}
	// A ticket can receive a question, a hand-in or a text answer instead of a published change.
	unpublished := threadID != "" && evidence.AwaitingAnswer != nil
	if threadID != "" && !unpublished {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_hand_ins WHERE job_id=$1) OR EXISTS(SELECT 1 FROM factory_returned_files WHERE job_id=$1 AND media<>'' AND deleted=0)`, a.JobID).Scan(&unpublished); err != nil {
			return errors.New("read PostgreSQL hand-in")
		}
	}
	if status == StatusSucceeded && !unpublished && (publication == nil || publication.Outcome == nil) {
		var policyJSON string
		err = tx.QueryRowContext(ctx, `SELECT policy_json FROM factory_rest_remote_publication_policy WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&policyJSON)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return errors.New("read required remote publication policy")
		}
		if err == nil {
			var policy RemotePublicationPolicy
			if json.Unmarshal([]byte(policyJSON), &policy) != nil || !policy.valid() {
				return ErrInvalidTransition
			}
			if policy.Provider != "" {
				if threadID == "" || !evidence.AnswerOnly() {
					return ErrInvalidTransition
				}
				if err := refuseUnsettledAnswer(ctx, tx, a.JobID, postgresSentAgain, ticketRuns); err != nil {
					return err
				}
			}
		}
	}
	if evidence.Reply != "" && (threadID == "" && !replyJob || status == StatusCanceled) {
		return ErrInvalidInput
	}
	if r := settings.Criteria; r != nil && !cancellationRequested && status == StatusSucceeded && len(r.done) > 0 {
		if replyJob {
			if _, err = tx.ExecContext(ctx, `SELECT id FROM factory_threads WHERE id=$1 FOR UPDATE`, r.Thread); err != nil {
				return errCriteria
			}
		}
		if err = r.finish(ctx, tx, status); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_rest_remote_results(job_id,generation,worker_id,boot_id,owner_token,status,evidence_json) VALUES($1,$2,$3,$4,$5,$6,$7)`, a.JobID, a.Generation, a.WorkerID, a.BootID, a.OwnerToken, status, string(encoded)); err != nil {
		return errors.New("record PostgreSQL remote result")
	}
	if err := recordProjectChecks(ctx, tx, a.WorkerID, evidence.Checks); err != nil {
		return errors.New("record PostgreSQL project check problems")
	}
	if publication != nil {
		data, _ := json.Marshal(publication)
		if _, err = tx.ExecContext(ctx, `UPDATE factory_rest_remote_results SET publication_json=$3 WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation, string(data)); err != nil {
			return errors.New("record remote publication retry identity")
		}
	}
	var proposal bool
	// A check reads a copy of the notes and hands none back.
	if threadID != "" && status == StatusSucceeded && !replyJob && settings.Review == nil && publication == nil {
		proposal, err = proposalEvidence(ctx, tx, a, &evidence)
		if err != nil {
			return err
		}
	}
	if settings.Criteria != nil || proposal || noTicket {
		encoded, err = json.Marshal(evidence)
		if err != nil {
			return ErrInvalidInput
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES($1,$2,clock_timestamp()) ON CONFLICT(job_id) DO UPDATE SET evidence_json=EXCLUDED.evidence_json,updated_at=EXCLUDED.updated_at`, a.JobID, string(encoded)); err != nil {
		return errors.New("record PostgreSQL remote result evidence")
	}
	res, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status=$2,cancellation_requested=false,updated_at=clock_timestamp() WHERE id=$1 AND status='running'`, a.JobID, status)
	if err != nil {
		return errors.New("finish PostgreSQL remote job")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStaleAttempt
	}
	if err := settleSendingTx(ctx, tx, a.JobID); err != nil {
		return err
	}
	if err = insertPostgresEvent(ctx, tx, a.JobID, string(status), "Job finished", s.config.MaxEventsPerJob); err != nil {
		return errors.New("record PostgreSQL remote job completion")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_rest_attempt_history SET finished_at=clock_timestamp(),status=$3 WHERE job_id=$1 AND generation=$2 AND finished_at IS NULL`, a.JobID, a.Generation, status); err != nil {
		return errors.New("finish PostgreSQL remote attempt history")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp() WHERE job_id=$1 AND generation=$2 AND owner_token=$3`, a.JobID, a.Generation, a.OwnerToken); err != nil {
		return errors.New("release PostgreSQL remote worker ownership")
	}
	// Keep the original Worker evidence for retry comparison. Only the answer people read includes the list.
	if plan != nil {
		if err := s.assignHandInTx(ctx, tx, a.JobID, noPublish, plan); err != nil {
			return err
		}
		if plan.Tasks != nil {
			if err := s.addHandInTasksTx(ctx, tx, a.JobID, plan, taskRun); err != nil {
				return err
			}
		}
		plan.AddList(&evidence, plan.Results)
		encoded, err = json.Marshal(evidence)
		if err != nil || validateVerificationEvidence(evidence) != nil {
			return ErrInvalidInput
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_job_verification_evidence SET evidence_json=$2 WHERE job_id=$1`, a.JobID, string(encoded)); err != nil {
			return err
		}
	}
	if taskRun {
		if err := s.finishTask(ctx, tx, threadID, a.JobID, status, evidence); err != nil {
			return err
		}
	}
	if settings.Step != nil {
		if err := s.advanceStep(ctx, tx, threadID, a.JobID, settings, status, &evidence, cancellationRequested); err != nil {
			return err
		}
	}
	if err := s.recordPostgresDoneTransition(ctx, tx, a.JobID, threadID, priorStatus); err != nil {
		return err
	}
	return tx.Commit()
}

// hashedReply lets a Worker send the same result again without keeping the words that nobody may read.
func hashedReply(reply string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(reply))) }

func (s *PostgresStore) checkRemoteResultTx(ctx context.Context, tx *sql.Tx, a AttemptHandle, status Status, evidenceJSON string, publication *RemotePublicationResult) error {
	var workerID, bootID, ownerToken, storedStatus, storedEvidence string
	err := tx.QueryRowContext(ctx, `SELECT worker_id,boot_id,owner_token,status,evidence_json FROM factory_rest_remote_results WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&workerID, &bootID, &ownerToken, &storedStatus, &storedEvidence)
	if err != nil {
		return err
	}
	if workerID != a.WorkerID || bootID != a.BootID || ownerToken != a.OwnerToken {
		return ErrStaleAttempt
	}
	var storedPublication string
	if err := tx.QueryRowContext(ctx, `SELECT publication_json FROM factory_rest_remote_results WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&storedPublication); err != nil {
		return err
	}
	encodedPublication := ""
	if publication != nil {
		data, _ := json.Marshal(publication)
		encodedPublication = string(data)
	}
	if storedPublication != encodedPublication {
		return ErrInvalidTransition
	}
	if storedStatus != string(status) || storedEvidence != evidenceJSON && !slices.Contains(olderEvidence(evidenceJSON), storedEvidence) {
		return ErrInvalidTransition
	}
	return nil
}

// olderEvidence is the evidence as servers stored it from before they recorded the facts of a run, and from before they
// recorded its model. A result that one of them accepted still matches its retry.
func olderEvidence(evidenceJSON string) []string {
	var evidence VerificationEvidence
	if json.Unmarshal([]byte(evidenceJSON), &evidence) != nil || evidence.Run == nil {
		return nil
	}
	evidence.Run.RunFacts = RunFacts{}
	withoutFacts, err := json.Marshal(evidence)
	if err != nil {
		return nil
	}
	evidence.Run.Model = ""
	withoutModel, err := json.Marshal(evidence)
	if err != nil {
		return nil
	}
	return []string{string(withoutFacts), string(withoutModel)}
}

func (s *PostgresStore) FinishAttempt(a AttemptHandle, status Status) error {
	if !validAttemptHandle(a) || !status.Terminal() {
		return ErrInvalidInput
	}
	return s.finish(a.JobID, &a, status)
}
func (s *PostgresStore) Finish(id string, status Status) error {
	if !status.Terminal() {
		return ErrInvalidTransition
	}
	return s.finish(id, nil, status)
}
func (s *PostgresStore) finish(id string, a *AttemptHandle, status Status) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var tx *sql.Tx
	var err error
	if a != nil {
		tx, err = s.beginAttempt(ctx, *a)
	} else {
		if err = s.checkOpen(); err != nil {
			return err
		}
		tx, err = s.db.BeginTx(ctx, nil)
		if err == nil {
			err = s.lockPostgresJob(ctx, tx, id)
		}
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	threadID, priorStatus, err := postgresThreadDoneTransition(ctx, tx, id)
	if err != nil {
		return err
	}
	if a == nil {
		var exists int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_jobs WHERE id=$1`, id).Scan(&exists); err != nil {
			return errors.New("read PostgreSQL job")
		}
		if exists == 0 {
			return ErrNotFound
		}
		var owned bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1)`, id).Scan(&owned); err != nil {
			return errors.New("read PostgreSQL worker ownership")
		}
		if owned {
			return ErrStaleAttempt
		}
		s.recoveryMu.RLock()
		_, interrupted := s.recoveryNeeded[id]
		s.recoveryMu.RUnlock()
		if interrupted {
			return ErrInvalidTransition
		}
	}
	if a != nil {
		if err := refuseLocalAnswer(ctx, tx, a.JobID, status, postgresSentAgain); err != nil {
			return err
		}
		if err := a.criteria.finishLocal(ctx, tx, a.JobID, status); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status=$2,cancellation_requested=false,updated_at=clock_timestamp() WHERE id=$1 AND status='running'`, id, status)
	if err != nil {
		return errors.New("finish PostgreSQL job")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrInvalidTransition
	}
	if err := settleSendingTx(ctx, tx, id); err != nil {
		return err
	}
	if err = insertPostgresEvent(ctx, tx, id, string(status), "Job finished", s.config.MaxEventsPerJob); err != nil {
		return errors.New("record PostgreSQL job completion")
	}
	if a != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE factory_rest_attempt_history SET finished_at=clock_timestamp(),status=$3 WHERE job_id=$1 AND generation=$2 AND finished_at IS NULL`, id, a.Generation, status); err != nil {
			return errors.New("finish PostgreSQL attempt history")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp() WHERE job_id=$1 AND generation=$2 AND owner_token=$3`, id, a.Generation, a.OwnerToken); err != nil {
			return errors.New("release PostgreSQL worker ownership")
		}
	}
	if err := s.recordPostgresDoneTransition(ctx, tx, id, threadID, priorStatus); err != nil {
		return err
	}
	return tx.Commit()
}

// Stop holds admission and the ticket before canceling the job. Never wait
// for either while holding a task job. Other finishes still lock the job first.
func lockTaskAdmission(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var task bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_ticket_task_runs WHERE job_id=$1)`, id).Scan(&task)
	if err == nil && task {
		_, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1)
	}
	return task, err
}

func (s *PostgresStore) Cancel(id string) (Snapshot, error) {
	if err := s.checkAccepting(); err != nil {
		return Snapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	if _, err := lockTaskAdmission(ctx, tx, id); err != nil {
		return Snapshot{}, err
	}
	if err := s.cancelTx(ctx, tx, id); err != nil {
		return Snapshot{}, err
	}
	snap, err := scanPostgresSnapshot(tx.QueryRowContext(ctx, pgSnapshotQuery()+`WHERE j.id=$1`, id))
	if err != nil {
		return Snapshot{}, errors.New("read canceled PostgreSQL job")
	}
	if err = tx.Commit(); err != nil {
		return Snapshot{}, errors.New("commit PostgreSQL cancellation")
	}
	return snap, nil
}

func (s *PostgresStore) cancelTx(ctx context.Context, tx *sql.Tx, id string) error {
	var status string
	var requested bool
	err := tx.QueryRowContext(ctx, `SELECT status,cancellation_requested FROM factory_jobs WHERE id=$1 FOR UPDATE`, id).Scan(&status, &requested)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return errors.New("read PostgreSQL job state")
	}
	switch Status(status) {
	case StatusQueued:
		threadID, priorStatus, transitionErr := postgresThreadDoneTransition(ctx, tx, id)
		if transitionErr != nil {
			return transitionErr
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET status='canceled',updated_at=clock_timestamp() WHERE id=$1`, id); err != nil {
			return errors.New("cancel PostgreSQL queued job")
		}
		if err = insertPostgresEvent(ctx, tx, id, "canceled", "Job canceled before start", s.config.MaxEventsPerJob); err != nil {
			return errors.New("record PostgreSQL cancellation")
		}
		if err := s.recordPostgresDoneTransition(ctx, tx, id, threadID, priorStatus); err != nil {
			return err
		}
	case StatusRunning:
		s.recoveryMu.Lock()
		_, interrupted := s.recoveryNeeded[id]
		var owned, activeLease bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1), EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1 AND lease_until>clock_timestamp())`, id).Scan(&owned, &activeLease); err != nil {
			s.recoveryMu.Unlock()
			return errors.New("check PostgreSQL worker lease")
		}
		if owned && !activeLease {
			interrupted = true
			s.recoveryNeeded[id] = struct{}{}
		}
		s.recoveryMu.Unlock()
		if interrupted {
			return ErrInvalidTransition
		}
		if !requested {
			if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET cancellation_requested=true,updated_at=clock_timestamp() WHERE id=$1`, id); err != nil {
				return errors.New("request PostgreSQL cancellation")
			}
			if err = insertPostgresEvent(ctx, tx, id, "cancel_requested", "Cancellation requested", s.config.MaxEventsPerJob); err != nil {
				return errors.New("record PostgreSQL cancellation request")
			}
		}
	default:
		return ErrInvalidTransition
	}
	return nil
}

// refuseOldCombines ends the runs that were to combine a result with notes that have since moved to the database. Only
// the old folder has that result, and the Controller combines changes to database notes itself, so none can ever start.
func (s *PostgresStore) refuseOldCombines(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT j.id FROM factory_jobs j JOIN factory_notebook_homes home ON home.notebook=j.request_json::jsonb->>'repository'
 WHERE j.status='queued' AND home.home='database' AND home.state='ready' AND j.request_json::jsonb->>'combine' IS NOT NULL
 ORDER BY j.queue_sequence FOR UPDATE OF j SKIP LOCKED`)
	if err != nil {
		return postgresClaimContextError(ctx, "read old combines")
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return postgresClaimContextError(ctx, "read old combines")
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		return postgresClaimContextError(ctx, "read old combines")
	}
	for _, id := range ids {
		if err := s.refuseQueuedRun(ctx, tx, id, FailureOldCombine); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) refuseRunTx(ctx context.Context, tx *sql.Tx, id string) error {
	return s.refuseQueuedRun(ctx, tx, id, FailureAccess)
}

func (s *PostgresStore) refuseQueuedRun(ctx context.Context, tx *sql.Tx, id string, failure Failure) error {
	evidence, event := refusedRunEvidence, refusedRunEvent
	if failure != FailureAccess {
		data, _ := json.Marshal(VerificationEvidence{Failure: failure, Checks: []VerificationCheck{}, Limitations: []string{}})
		evidence, event = string(data), failure.Reason()
	}
	threadID, priorStatus, err := postgresThreadDoneTransition(ctx, tx, id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET status='failed',updated_at=clock_timestamp() WHERE id=$1 AND status='queued'`, id); err != nil {
		return errors.New("refuse PostgreSQL queued job")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES($1,$2,clock_timestamp())`, id, evidence); err != nil {
		return errors.New("record PostgreSQL job refusal")
	}
	if err := insertPostgresEvent(ctx, tx, id, string(StatusFailed), event, s.config.MaxEventsPerJob); err != nil {
		return errors.New("record PostgreSQL job refusal")
	}
	return s.recordPostgresDoneTransition(ctx, tx, id, threadID, priorStatus)
}

func (s *PostgresStore) ResolveInterrupted(id string, d InterruptedDisposition) error {
	if d != InterruptedDispositionFailed && d != InterruptedDispositionCanceled {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("PostgreSQL job store unavailable")
	}
	defer tx.Rollback()
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	_, needed := s.recoveryNeeded[id]
	var status string
	if err = tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1 FOR UPDATE`, id).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return errors.New("read PostgreSQL job state")
	}
	if status == string(StatusRunning) {
		var activeLease bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_worker_ownership WHERE job_id=$1 AND lease_until>clock_timestamp())`, id).Scan(&activeLease); err != nil {
			return errors.New("check PostgreSQL interrupted lease")
		}
		if !activeLease {
			needed = true
			s.recoveryNeeded[id] = struct{}{}
		}
	}
	var previous string
	pe := tx.QueryRowContext(ctx, `SELECT disposition FROM factory_job_operator_dispositions WHERE job_id=$1`, id).Scan(&previous)
	if pe == nil {
		if status != string(d) || previous != string(d) {
			return ErrInvalidTransition
		}
		if err = tx.Commit(); err != nil {
			return errors.New("confirm PostgreSQL disposition")
		}
		delete(s.recoveryNeeded, id)
		return nil
	}
	if !errors.Is(pe, sql.ErrNoRows) {
		return errors.New("read PostgreSQL disposition")
	}
	if status != string(StatusRunning) || !needed {
		return ErrInvalidTransition
	}
	threadID, priorStatus, transitionErr := postgresThreadDoneTransition(ctx, tx, id)
	if transitionErr != nil {
		return transitionErr
	}
	var sideEffects int
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM factory_job_provider_attempts WHERE job_id=$1)+(SELECT COUNT(*) FROM factory_job_provider_outcomes WHERE job_id=$1)`, id).Scan(&sideEffects); err != nil {
		return errors.New("check PostgreSQL provider side effects")
	}
	if sideEffects != 0 {
		return ErrInvalidTransition
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET status=$2,updated_at=clock_timestamp() WHERE id=$1`, id, d); err != nil {
		return errors.New("record PostgreSQL disposition")
	}
	if d == InterruptedDispositionFailed {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES($1,jsonb_build_object('checks','[]'::jsonb,'limitations','[]'::jsonb,'failure',$2::text)::text,clock_timestamp()) ON CONFLICT(job_id) DO UPDATE SET evidence_json=(factory_job_verification_evidence.evidence_json::jsonb || jsonb_build_object('failure',$2::text))::text,updated_at=excluded.updated_at`, id, FailureWorker); err != nil {
			return errors.New("record PostgreSQL interrupted reason")
		}
	}
	if err = insertPostgresEvent(ctx, tx, id, "operator_disposition", string(d), s.config.MaxEventsPerJob); err != nil {
		return errors.New("record PostgreSQL disposition history")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO factory_job_operator_dispositions(job_id,disposition,updated_at) VALUES($1,$2,clock_timestamp())`, id, d); err != nil {
		return errors.New("persist PostgreSQL disposition")
	}
	if err := s.recordPostgresDoneTransition(ctx, tx, id, threadID, priorStatus); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return errors.New("commit PostgreSQL disposition")
	}
	delete(s.recoveryNeeded, id)
	return nil
}

func (s *PostgresStore) Recover(ctx context.Context) (RecoveryReport, error) {
	if ctx == nil {
		return RecoveryReport{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return RecoveryReport{}, err
	}
	if err := s.checkOpen(); err != nil {
		return RecoveryReport{}, err
	}
	rows, err := s.db.QueryContext(ctx, pgSnapshotQuery()+`ORDER BY j.queue_sequence`)
	if err != nil {
		return RecoveryReport{}, errors.New("recover PostgreSQL jobs")
	}
	defer rows.Close()
	var report RecoveryReport
	for rows.Next() {
		snap, e := scanPostgresSnapshot(rows)
		if e != nil {
			return RecoveryReport{}, errors.New("decode PostgreSQL recovery record")
		}
		switch RecoveryDispositionFor(snap.Status) {
		case RecoveryResume:
			report.Resume = append(report.Resume, snap)
		case RecoveryNeedsOperator:
			report.NeedsOperator = append(report.NeedsOperator, snap)
		case RecoveryRetainTerminal:
			report.Terminal = append(report.Terminal, snap)
		}
	}
	if err = rows.Err(); err != nil {
		return RecoveryReport{}, errors.New("recover PostgreSQL jobs")
	}
	return report, nil
}
func (s *PostgresStore) OperationalSummary(ctx context.Context) (OperationalSummary, error) {
	if ctx == nil {
		return OperationalSummary{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return OperationalSummary{}, err
	}
	if err := s.checkOpen(); err != nil {
		return OperationalSummary{}, err
	}
	out := OperationalSummary{QueueCapacity: s.config.QueueCapacity}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(*) FILTER(WHERE status='queued'),COUNT(*) FILTER(WHERE status='running'),COUNT(*) FILTER(WHERE status='succeeded'),COUNT(*) FILTER(WHERE status='failed'),COUNT(*) FILTER(WHERE status='canceled') FROM factory_jobs`).Scan(&out.RetainedRecords, &out.Queued, &out.Running, &out.Succeeded, &out.Failed, &out.Canceled); err != nil {
		return OperationalSummary{}, errors.New("read PostgreSQL operational summary")
	}
	s.recoveryMu.RLock()
	out.RecoveryNeeded = len(s.recoveryNeeded)
	s.recoveryMu.RUnlock()
	out.QueueSaturated = out.Queued >= out.QueueCapacity
	return out, nil
}
func (s *PostgresStore) Ping(ctx context.Context) error {
	if ctx == nil {
		return ErrInvalidInput
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	if err := s.db.PingContext(ctx); err != nil {
		return errors.New("PostgreSQL job store is unavailable")
	}
	return nil
}

func insertPostgresEvent(ctx context.Context, tx *sql.Tx, id, typ, msg string, limit int) error {
	var seq int64
	if err := tx.QueryRowContext(ctx, `UPDATE factory_jobs SET event_sequence=event_sequence+1 WHERE id=$1 RETURNING event_sequence`, id).Scan(&seq); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_events(job_id,sequence,at,type,message) VALUES($1,$2,clock_timestamp(),$3,$4)`, id, seq, typ, msg); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_job_events WHERE job_id=$1`, id).Scan(&count); err != nil {
		return err
	}
	if count > limit {
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_job_events WHERE job_id=$1 AND sequence IN (SELECT sequence FROM factory_job_events WHERE job_id=$1 ORDER BY sequence LIMIT $2)`, id, count-limit); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_jobs SET history_truncated=true WHERE id=$1`, id); err != nil {
			return err
		}
	}
	return nil
}
