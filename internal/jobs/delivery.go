package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DeliveryTask contains no credentials. Only the Worker holding this workspace can take it.
type DeliveryTask struct {
	JobID   string                  `json:"job_id"`
	Version int64                   `json:"version"`
	Check   bool                    `json:"check"`
	Commit  string                  `json:"commit"`
	Text    json.RawMessage         `json:"text"`
	Policy  RemotePublicationPolicy `json:"policy"`
}

type Delivery struct {
	Worker   string
	Provider string
	State    string
	Tries    int
	At       time.Time
}

func (s *PostgresStore) SaveDelivery(ctx context.Context, a AttemptHandle, commit string, text []byte) error {
	if !json.Valid(text) || !validCommitID(commit) {
		return ErrInvalidInput
	}
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_deliveries(job_id,worker_id,generation,commit_id,description)
 SELECT job_id,$2,$3,$4,$5 FROM factory_job_provider_attempts WHERE job_id=$1 AND attempt_json::json->>'commit'=$4 ON CONFLICT DO NOTHING`, a.JobID, a.WorkerID, a.Generation, commit, string(text))
	if err != nil {
		return err
	}
	return tx.Commit()
}

const latestDelivery = `NOT EXISTS (SELECT 1 FROM factory_thread_jobs a JOIN factory_thread_jobs b ON b.thread_id=a.thread_id AND b.position>a.position WHERE a.job_id=d.job_id)`

// Once dispatched, a lost answer becomes uncertain, never queued again. The Worker bounds each call to one minute.
const deliveryState = `CASE WHEN d.state IN ('checking','sending') AND d.changed_at < now()-interval '2 minutes' THEN 'uncertain' ELSE d.state END`

func (s *PostgresStore) Delivery(ctx context.Context, id string) (Delivery, error) {
	var d Delivery
	err := s.db.QueryRowContext(ctx, `SELECT worker_id,policy_json::json->>'provider',`+deliveryState+`,tries,changed_at FROM factory_deliveries d JOIN factory_rest_remote_publication_policy p USING(job_id,generation) WHERE job_id=$1 AND d.state<>'initial' AND `+latestDelivery, id).Scan(&d.Worker, &d.Provider, &d.State, &d.Tries, &d.At)
	return d, err
}
func (s *PostgresStore) QueueDelivery(ctx context.Context, id string, check bool) error {
	from, to := "refused", "send"
	if check {
		from, to = "uncertain", "check"
	}
	res, err := s.db.ExecContext(ctx, `UPDATE factory_deliveries d SET state=$2,version=version+1,changed_at=clock_timestamp(),tries=tries+CASE WHEN $2='send' THEN 1 ELSE 0 END WHERE job_id=$1 AND `+deliveryState+`=$3 AND `+latestDelivery, id, to, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrInvalidTransition
	}
	return nil
}
func (s *PostgresStore) TakeDelivery(ctx context.Context, worker string) (*DeliveryTask, error) {
	var d DeliveryTask
	var policy, description string
	err := s.db.QueryRowContext(ctx, `UPDATE factory_deliveries AS q SET state=CASE q.state WHEN 'send' THEN 'sending' ELSE 'checking' END,changed_at=clock_timestamp()
 FROM factory_rest_remote_publication_policy p WHERE p.job_id=q.job_id AND p.generation=q.generation AND q.job_id=(SELECT d.job_id FROM factory_deliveries d WHERE worker_id=$1 AND state IN ('send','check') AND `+latestDelivery+` ORDER BY changed_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING q.job_id,q.version,q.state='checking',q.commit_id,q.description,p.policy_json`, worker).Scan(&d.JobID, &d.Version, &d.Check, &d.Commit, &description, &policy)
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
	return &d, nil
}
func (s *PostgresStore) ResolveDelivery(ctx context.Context, id, worker string, version int64, out *ProviderOutcome, absent bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var a AttemptHandle
	a.JobID = id
	if err = tx.QueryRowContext(ctx, `SELECT generation FROM factory_deliveries WHERE job_id=$1 AND worker_id=$2 AND version=$3 AND state IN ('sending','checking') FOR UPDATE`, id, worker, version).Scan(&a.Generation); err != nil {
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
		if absent {
			state = "refused"
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_deliveries SET state=$2,changed_at=clock_timestamp() WHERE job_id=$1`, id, state); err != nil {
			return err
		}
	}
	failure := FailurePublish
	if absent {
		failure = FailurePushRefused
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_job_provider_attempts SET attempt_json=jsonb_set(attempt_json::jsonb,'{uncertain}',to_jsonb($2::boolean))::text,updated_at=clock_timestamp() WHERE job_id=$1`, id, out == nil && !absent); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE factory_job_verification_evidence SET evidence_json=(CASE WHEN $2 THEN evidence_json::jsonb-'failure' ELSE jsonb_set(evidence_json::jsonb,'{failure}',to_jsonb($3::text)) END)::text,updated_at=clock_timestamp() WHERE job_id=$1`, id, out != nil, failure); err != nil {
		return err
	}
	return tx.Commit()
}
