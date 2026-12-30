package restjobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/leehosanganson/factory/internal/secretscan"
)

// DeliveryTask includes a one-use acknowledgement token. Never log it.
type DeliveryTask struct {
	Allowed    bool                    `json:"allowed,omitempty"`
	Published  string                  `json:"published,omitempty"`
	OwnerToken string                  `json:"owner_token"`
	JobID      string                  `json:"job_id"`
	Version    int64                   `json:"version"`
	Check      bool                    `json:"check"`
	Commit     string                  `json:"commit"`
	Text       json.RawMessage         `json:"text"`
	Policy     RemotePublicationPolicy `json:"policy"`
}

type Delivery struct {
	Continuation bool
	Failure      Failure
	Commit       string
	Allowed      bool
	Report       *secretscan.Result
	Worker       string
	Provider     string
	State        string
	Tries        int
	At           time.Time
}

// RecordDeliveryIntent saves the exact description in the same transaction as the write intent.
func (s *PostgresStore) RecordDeliveryIntent(a AttemptHandle, commit string, text []byte) error {
	if !validAttemptHandle(a) || !validCommitID(commit) || !json.Valid(text) {
		return ErrInvalidInput
	}
	return s.recordProviderIntent(a.JobID, &a, ProviderAttempt{Generation: a.Generation, Branch: "factory/job/" + a.JobID, Commit: commit}, true, text)
}

// The delivery row is the durable timer. An automatic check is the same task
// as a manual check; only the Controller needs to know which wait comes next.
const autoQueued = `('check1','check2','check3','now1','now2','now3')`
const autoTaken = `('checking1','checking2','checking3')`
const nextCheck = `CASE state WHEN 'checking1' THEN 'check2' WHEN 'checking2' THEN 'check3' ELSE 'uncertain' END`

// RecoverDeliveries releases expired original attempts without replaying their writes.
// Lock the job and lease as finish does; a live heartbeat or finish gets another pass.
func (s *PostgresStore) RecoverDeliveries(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `WITH lost_checks AS (
 UPDATE factory_deliveries SET state=`+nextCheck+`,changed_at=clock_timestamp()
 WHERE state IN `+autoTaken+` AND changed_at < now()-interval '2 minutes'
), expired AS (
 SELECT d.job_id FROM factory_deliveries d JOIN factory_jobs j ON j.id=d.job_id
 JOIN factory_rest_worker_ownership o USING(job_id,generation)
 WHERE d.state='initial' AND j.status='running' AND o.lease_until<=clock_timestamp()
 FOR UPDATE OF j,o SKIP LOCKED
), failed AS (
 UPDATE factory_jobs SET status='failed',updated_at=clock_timestamp() WHERE id IN (SELECT job_id FROM expired) RETURNING id
), uncertain AS (
 UPDATE factory_job_provider_attempts SET attempt_json=jsonb_set(attempt_json::jsonb,'{uncertain}','true')::text,updated_at=clock_timestamp() WHERE job_id IN (SELECT id FROM failed)
), evidence AS (
 INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at)
 SELECT id,jsonb_build_object('failure',$1::text,'checks','[]'::jsonb,'limitations','[]'::jsonb)::text,clock_timestamp() FROM failed
 ON CONFLICT(job_id) DO UPDATE SET evidence_json=jsonb_set(factory_job_verification_evidence.evidence_json::jsonb,'{failure}',to_jsonb($1::text))::text,updated_at=clock_timestamp()
) UPDATE factory_deliveries SET state='uncertain',changed_at=clock_timestamp() WHERE job_id IN (SELECT id FROM failed) RETURNING job_id`, FailurePublish)
	if err != nil {
		return err
	}
	defer rows.Close()
	var settled []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		settled = append(settled, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	for _, id := range settled {
		delete(s.recoveryNeeded, id)
	}
	return nil
}

var ErrDeliveryBusy = errors.New("ticket delivery in progress")

// Callers hold the same ticket lock as QueueDelivery and TakeDelivery.
func cancelQueuedDelivery(ctx context.Context, tx *sql.Tx, thread string) error {
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_thread_jobs j JOIN factory_deliveries d USING(job_id) WHERE j.thread_id=$1 AND `+deliveryState+` IN ('sending','checking'))`, thread).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrDeliveryBusy
	}
	_, err := tx.ExecContext(ctx, `UPDATE factory_deliveries d
 SET state=CASE WHEN d.state='send' AND d.allowed THEN 'held' WHEN d.state='send' THEN 'refused' ELSE 'uncertain' END, allowed=false, changed_at=clock_timestamp()
 FROM factory_thread_jobs j WHERE j.job_id=d.job_id AND j.thread_id=$1 AND `+deliveryState+` IN ('send','check')`, thread)
	return err
}

const latestDelivery = `NOT EXISTS (SELECT 1 FROM factory_thread_jobs a JOIN factory_thread_jobs b ON b.thread_id=a.thread_id AND b.position>a.position WHERE a.job_id=d.job_id)`

// Never requeue a write. A lost automatic read consumes one check, even
// when the Controller restarts before the Worker can acknowledge it.
const deliveryState = `CASE
 WHEN d.state IN ` + autoQueued + ` THEN 'check'
 WHEN d.state IN ` + autoTaken + ` THEN 'checking'
 WHEN d.state IN ('checking','sending') AND d.changed_at < now()-interval '2 minutes' THEN 'uncertain'
 ELSE d.state END`

const deliveryDue = `(d.state IN ('send','check','now1','now2','now3') OR (d.state IN ` + autoQueued + ` AND d.changed_at <= now() -
 CASE d.state WHEN 'check1' THEN interval '5 seconds' WHEN 'check2' THEN interval '15 seconds' ELSE interval '45 seconds' END))`

func (s *PostgresStore) Deliveries(ctx context.Context, ids []string) (map[string]Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT job_id,worker_id,policy_json::json->>'provider',`+deliveryState+`,tries,changed_at,d.commit_id,d.allowed,d.secret_check,
 policy_json::json->>'pull_number' IS NOT NULL,COALESCE(e.evidence_json::json->>'failure','')
 FROM factory_deliveries d JOIN factory_rest_remote_publication_policy p USING(job_id,generation)
 LEFT JOIN factory_job_verification_evidence e USING(job_id) WHERE job_id=ANY($1) AND d.state<>'initial' AND `+latestDelivery, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]Delivery)
	for rows.Next() {
		var id string
		var d Delivery
		var raw []byte
		if err := rows.Scan(&id, &d.Worker, &d.Provider, &d.State, &d.Tries, &d.At, &d.Commit, &d.Allowed, &raw, &d.Continuation, &d.Failure); err != nil {
			return nil, err
		}
		if d.State == "held" && (json.Unmarshal(raw, &d.Report) != nil || d.Report == nil || !d.Report.Valid()) {
			return nil, ErrInvalidInput
		}
		result[id] = d
	}
	return result, rows.Err()
}

func (s *PostgresStore) QueueDelivery(ctx context.Context, id string, check bool) error {
	return s.queueDelivery(ctx, id, check, "", "")
}
func (s *PostgresStore) AllowDelivery(ctx context.Context, id, commit, actor string) error {
	if !validCommitID(commit) || actor == "" {
		return ErrInvalidInput
	}
	return s.queueDelivery(ctx, id, false, commit, actor)
}
func (s *PostgresStore) queueDelivery(ctx context.Context, id string, check bool, commit, actor string) error {
	from, to := "refused", "send"
	if commit != "" {
		from = "held"
	}
	if check {
		from, to = "uncertain", "check"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var thread string
	if err = tx.QueryRowContext(ctx, `SELECT t.id FROM factory_threads t JOIN factory_thread_jobs j ON j.thread_id=t.id WHERE j.job_id=$1 AND t.completed_at IS NULL FOR UPDATE OF t`, id).Scan(&thread); errors.Is(err, sql.ErrNoRows) {
		return ErrThreadClosed
	} else if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE factory_deliveries d SET
 state=CASE WHEN d.state IN `+autoQueued+` THEN 'now'||right(d.state,1) ELSE $2 END,
 allowed=$4<>'',version=version+1,changed_at=clock_timestamp() WHERE job_id=$1 AND (`+deliveryState+`=$3 OR ($2='check' AND d.state IN `+autoQueued+`)) AND ($4='' OR commit_id=$4) AND `+latestDelivery, id, to, from, commit)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrInvalidTransition
	}
	if commit != "" {
		entry := HandInAssignment{ThreadID: thread, Actor: actor}
		if err = entry.commentTx(ctx, tx, "Chose Send anyway for commit "+commit+" after the secret check.", "none"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *PostgresStore) TakeDelivery(ctx context.Context, worker, boot string) (*DeliveryTask, error) {
	return s.TakeWorkerDelivery(ctx, worker, boot, true, true)
}

func (s *PostgresStore) TakeWorkerDelivery(ctx context.Context, worker, boot string, secretCheck, continuePR bool) (*DeliveryTask, error) {
	var d DeliveryTask
	var policy, description string
	token, err := newOwnerToken()
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte(token))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT d.job_id FROM factory_deliveries d JOIN factory_thread_jobs j USING(job_id) JOIN factory_threads t ON t.id=j.thread_id WHERE d.worker_id=$1 AND ($2 OR d.secret_check IS NULL) AND ($3 OR NOT EXISTS (
		SELECT 1 FROM factory_rest_remote_publication_policy p WHERE p.job_id=d.job_id AND p.generation=d.generation AND p.policy_json::json->>'pull_number' IS NOT NULL
	)) AND `+deliveryDue+` AND t.completed_at IS NULL AND `+latestDelivery+` ORDER BY d.changed_at LIMIT 1 FOR UPDATE OF t SKIP LOCKED`, worker, secretCheck, continuePR).Scan(&d.JobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, `UPDATE factory_deliveries AS d SET boot_id=$2,owner_hash=$3,tries=d.tries+CASE WHEN d.state='send' THEN 1 ELSE 0 END,
 version=d.version+CASE WHEN d.state IN `+autoQueued+` THEN 1 ELSE 0 END,
 state=CASE WHEN d.state='send' THEN 'sending' WHEN d.state IN `+autoQueued+` THEN 'checking'||right(d.state,1) ELSE 'checking' END,changed_at=clock_timestamp()
 FROM factory_rest_remote_publication_policy p WHERE p.job_id=d.job_id AND p.generation=d.generation AND d.job_id=$1 AND `+deliveryDue+`
 RETURNING d.job_id,d.version,d.state<>'sending',d.commit_id,d.description,p.policy_json,d.allowed`, d.JobID, boot, hash[:]).Scan(&d.JobID, &d.Version, &d.Check, &d.Commit, &description, &policy, &d.Allowed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.Text = json.RawMessage(description)
	if json.Unmarshal([]byte(policy), &d.Policy) != nil || !d.Policy.valid() {
		return nil, ErrInvalidInput
	}
	d.OwnerToken = token
	return &d, tx.Commit()
}
func (s *PostgresStore) ResolveDelivery(ctx context.Context, id, worker, boot, token string, version int64, out *ProviderOutcome, absent bool) error {
	return s.ResolveCheckedDelivery(ctx, id, worker, boot, token, version, out, absent, nil, "")
}
func (s *PostgresStore) ResolveCheckedDelivery(ctx context.Context, id, worker, boot, token string, version int64, out *ProviderOutcome, absent bool, report *secretscan.Result, reason Failure) error {
	if reason != "" && (!reason.PublicationRefused() || !absent || report != nil || out != nil) {
		return ErrInvalidInput
	}
	if report != nil && (!absent || out != nil || !report.Valid()) {
		return ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var a AttemptHandle
	a.JobID = id
	hash := sha256.Sum256([]byte(token))
	if err = s.lockPostgresJob(ctx, tx, id); err != nil {
		return err
	}
	var current, next string
	if err = tx.QueryRowContext(ctx, `SELECT generation,state,`+nextCheck+` FROM factory_deliveries d WHERE (NOT $7 OR state='sending') AND ($6 OR (state='sending' AND NOT allowed)) AND job_id=$1 AND worker_id=$2 AND version=$3 AND boot_id=$4 AND owner_hash=$5 AND changed_at >= now()-interval '2 minutes' AND `+deliveryState+` IN ('sending','checking') FOR UPDATE`, id, worker, version, boot, hash[:], report == nil, reason != "").Scan(&a.Generation, &current, &next); err != nil {
		return ErrStaleAttempt
	}
	state := "uncertain"
	if out != nil {
		if absent || validateProviderOutcome(*out) != nil {
			return ErrInvalidInput
		}
		if err = recordRemotePublicationResult(ctx, tx, a, StatusSucceeded, RemotePublicationResult{Outcome: out}, false); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_jobs SET status='succeeded',updated_at=clock_timestamp() WHERE id=$1 AND status='failed'`, id); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM factory_deliveries WHERE job_id=$1`, id); err != nil {
			return err
		}
		if err = insertPostgresEvent(ctx, tx, id, string(StatusSucceeded), "Publication confirmed", s.config.MaxEventsPerJob); err != nil {
			return err
		}
	} else {
		switch {
		case next != "uncertain":
			// Even a complete lookup can still reflect the pre-push snapshot.
			state, absent = next, false
		case absent:
			state = "refused"
		case current == "sending":
			state = "check1"
		}
		var raw any
		if report != nil {
			state = "held"
			data, _ := json.Marshal(report)
			raw = string(data)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_deliveries SET state=$2,secret_check=COALESCE($3,secret_check),allowed=false,changed_at=clock_timestamp() WHERE job_id=$1`, id, state, raw); err != nil {
			return err
		}
	}
	failure := FailurePublish
	if absent {
		failure = FailurePushRefused
		if current != "sending" {
			failure = FailureNotFound
		} else if reason != "" {
			failure = reason
		}
		if report != nil {
			failure = FailureSecret
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_job_provider_attempts SET attempt_json=jsonb_set(attempt_json::jsonb,'{uncertain}',to_jsonb($2::boolean))::text,updated_at=clock_timestamp() WHERE job_id=$1`, id, out == nil && !absent); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_job_verification_evidence SET evidence_json=(CASE WHEN $2 THEN evidence_json::jsonb-'failure' ELSE jsonb_set(evidence_json::jsonb,'{failure}',to_jsonb($3::text)) END)::text,updated_at=clock_timestamp() WHERE job_id=$1`, id, out != nil, failure); err != nil {
		return err
	}
	return tx.Commit()
}
