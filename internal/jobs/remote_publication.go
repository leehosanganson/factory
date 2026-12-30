package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// RemotePublicationPolicy is Controller-selected, never derived from task text.
// An empty policy records that publication is disabled for this attempt.
type RemotePublicationPolicy struct {
	BaseURL        string `json:"base_url,omitempty"`
	Provider       string `json:"provider,omitempty"`
	Repository     string `json:"repository,omitempty"`
	BaseBranch     string `json:"base_branch,omitempty"`
	Branch         string `json:"branch,omitempty"`
	PullNumber     int    `json:"pull_number,omitempty"`
	PreviousCommit string `json:"previous_commit,omitempty"`
	Moved          bool   `json:"moved,omitempty"`
}

func (p RemotePublicationPolicy) Destination() RemotePublicationPolicy {
	p.Branch, p.PullNumber, p.PreviousCommit, p.Moved = "", 0, "", false
	return p
}

func (p RemotePublicationPolicy) TargetBranch(id string) string {
	if p.Branch != "" {
		return p.Branch
	}
	return "factory/job/" + id
}

func (p RemotePublicationPolicy) ValidContinuation() bool {
	return p.Provider == ProviderGitHub && p.PullNumber > 0 && strings.HasPrefix(p.Branch, "factory/job/") && validJobID(strings.TrimPrefix(p.Branch, "factory/job/")) && (len(p.PreviousCommit) == 40 || len(p.PreviousCommit) == 64) && validCommitID(p.PreviousCommit)
}

var ErrReviewChanged = errors.New("review destination changed")

// Even a confirmed fresh start may leave behind only local files, never the review.
func savedMoveReview(ctx context.Context, tx postgresRecoveryQueryer, job string, p RemotePublicationPolicy) (RemotePublicationPolicy, error) {
	var repository, base string
	err := tx.QueryRowContext(ctx, `SELECT o.provider_json::jsonb->>'repository', p.policy_json::jsonb->>'base_branch',
 o.provider_json::jsonb->>'branch', o.provider_json::jsonb->>'number', o.provider_json::jsonb->>'commit'
 FROM factory_thread_jobs j JOIN factory_thread_jobs prev ON prev.thread_id=j.thread_id AND prev.position<j.position
 JOIN factory_job_provider_outcomes o ON o.job_id=prev.job_id
 JOIN factory_rest_worker_ownership owner ON owner.job_id=prev.job_id
 JOIN factory_rest_remote_publication_policy p ON p.job_id=prev.job_id AND p.generation=owner.generation
 WHERE j.job_id=$1 AND o.provider_json::jsonb->>'provider'='github'
 ORDER BY prev.position DESC LIMIT 1`, job).Scan(&repository, &base, &p.Branch, &p.PullNumber, &p.PreviousCommit)
	if err == nil && (!p.ValidContinuation() || p.Repository != repository || p.BaseBranch != base) {
		err = ErrReviewChanged
	}
	return p, err
}

func movedReview(ctx context.Context, tx *sql.Tx, job string, destination RemotePublicationPolicy) (RemotePublicationPolicy, Failure, error) {
	p, err := savedMoveReview(ctx, tx, job, destination)
	if errors.Is(err, sql.ErrNoRows) {
		// An unanswered first send could already have opened a review on either host.
		err = refuseUnsettledAnswer(ctx, tx, job, postgresSentAgain)
		if errors.Is(err, ErrInvalidTransition) {
			return p, FailurePublish, nil
		}
	} else if errors.Is(err, ErrReviewChanged) {
		return p, FailureReviewChanged, nil
	} else if err == nil {
		p.Moved = true
	}
	return p, "", err
}

type RemotePublicationResult struct {
	NotSent   bool             `json:"not_sent,omitempty"`
	Held      *HeldPublication `json:"held,omitempty"`
	Outcome   *ProviderOutcome `json:"outcome,omitempty"`
	Uncertain bool             `json:"uncertain,omitempty"`
}

func (s *PostgresStore) FinishRemotePublicationAttempt(a AttemptHandle, status Status, evidence VerificationEvidence, result RemotePublicationResult) error {
	return s.finishRemoteAttempt(a, status, evidence, &result, nil)
}

func recordRemotePublicationResult(ctx context.Context, tx *sql.Tx, a AttemptHandle, status Status, result RemotePublicationResult, refused bool) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT attempt_json FROM factory_job_provider_attempts WHERE job_id=$1`, a.JobID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		if result.Outcome != nil || result.Uncertain || refused {
			return ErrInvalidInput
		}
		return nil
	}
	if err != nil {
		return errors.New("read remote provider intent")
	}
	var intent ProviderAttempt
	if json.Unmarshal([]byte(raw), &intent) != nil || validateProviderAttempt(intent) != nil || intent.Generation != a.Generation {
		return ErrInvalidInput
	}
	var policyJSON string
	if err := tx.QueryRowContext(ctx, `SELECT policy_json FROM factory_rest_remote_publication_policy WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&policyJSON); err != nil {
		return ErrInvalidTransition
	}
	var policy RemotePublicationPolicy
	if json.Unmarshal([]byte(policyJSON), &policy) != nil || !policy.valid() || policy.Provider == "" || policy.Repository != intent.Repository || policy.Provider != intent.Provider {
		return ErrInvalidInput
	}
	if result.NotSent {
		// The Worker stopped before dispatch. Clear only this live attempt's unused intent.
		if intent.Uncertain {
			return ErrInvalidTransition
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM factory_deliveries WHERE job_id=$1 AND generation=$2 AND state='initial'", a.JobID, a.Generation); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM factory_job_provider_attempts WHERE job_id=$1", a.JobID)
		return err
	}
	if result.Outcome != nil {
		p := result.Outcome
		if !policy.matchesOutcome(*p) || p.Commit != intent.Commit || p.Branch != intent.Branch {
			return ErrInvalidInput
		}
		data, _ := json.Marshal(p)
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_provider_outcomes(job_id,provider_json,updated_at) VALUES($1,$2,clock_timestamp())`, a.JobID, string(data)); err != nil {
			return errors.New("record remote provider outcome")
		}
		return nil
	}
	if refused {
		// The intent is still the audit record. There is no write to mark uncertain.
		if intent.Uncertain {
			return ErrInvalidTransition
		}
		return nil
	}
	if !result.Uncertain || status != StatusFailed {
		return ErrInvalidTransition
	}
	intent.Uncertain = true
	data, _ := json.Marshal(intent)
	if _, err := tx.ExecContext(ctx, `UPDATE factory_job_provider_attempts SET attempt_json=$2,updated_at=clock_timestamp() WHERE job_id=$1`, a.JobID, string(data)); err != nil {
		return errors.New("record remote provider uncertainty")
	}
	return nil
}

func (p RemotePublicationPolicy) matchesOutcome(outcome ProviderOutcome) bool {
	for _, request := range outcome.Additional {
		if p.Provider == ProviderGitLab && request.URL != p.BaseURL+"/"+p.Repository+"/-/merge_requests/"+strconv.Itoa(request.Number) {
			return false
		}
	}
	if p.PullNumber != 0 && (outcome.Number != p.PullNumber || outcome.Branch != p.Branch) {
		return false
	}
	if outcome.Provider != p.Provider || outcome.Repository != p.Repository {
		return false
	}
	return p.Provider != ProviderGitLab || outcome.URL == p.BaseURL+"/"+p.Repository+"/-/merge_requests/"+strconv.Itoa(outcome.Number)
}

var remotePublicationBranchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

func (p RemotePublicationPolicy) valid() bool {
	if p == (RemotePublicationPolicy{}) {
		return true
	}
	if p != p.Destination() && !p.ValidContinuation() {
		return false
	}
	if p.Provider == ProviderGitLab {
		if !ValidGitLabOrigin(p.BaseURL) {
			return false
		}
	} else if p.BaseURL != "" {
		return false
	}
	return ValidProviderRepository(p.Provider, p.Repository) && remotePublicationBranchPattern.MatchString(p.BaseBranch) && !strings.Contains(p.BaseBranch, "..") && !strings.Contains(p.BaseBranch, "//") && !strings.HasSuffix(p.BaseBranch, "/")
}

// RecordRemotePublicationCommit derives the target from the saved policy;
// the Worker cannot choose a provider repository through this operation.
func (s *PostgresStore) RecordRemotePublicationCommit(a AttemptHandle, commit string) error {
	if !validAttemptHandle(a) || !validCommitID(commit) {
		return ErrInvalidInput
	}
	return s.recordProviderIntent(a.JobID, &a, ProviderAttempt{Generation: a.Generation, Branch: "factory/job/" + a.JobID, Commit: commit}, true, nil)
}

func saveRemotePolicy(ctx context.Context, tx *sql.Tx, id string, generation int64, policy RemotePublicationPolicy) error {
	encoded, _ := json.Marshal(policy)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_rest_remote_publication_policy(job_id,generation,policy_json) VALUES($1,$2,$3)`, id, generation, string(encoded)); err != nil {
		return errors.New("record remote publication policy")
	}
	return nil
}

// BindRemotePublicationPolicy returns the original policy on claim retries,
// even if the operator has since changed Controller configuration.
func (s *PostgresStore) BindRemotePublicationPolicy(a AttemptHandle, policy RemotePublicationPolicy) (RemotePublicationPolicy, error) {
	if !policy.valid() || policy != policy.Destination() {
		return RemotePublicationPolicy{}, ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return RemotePublicationPolicy{}, err
	}
	defer tx.Rollback()
	var claimed, canceled bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_rest_remote_claims WHERE job_id=$1 AND generation=$2 AND worker_id=$3 AND boot_id=$4 AND owner_token=$5),cancellation_requested FROM factory_jobs WHERE id=$1`, a.JobID, a.Generation, a.WorkerID, a.BootID, a.OwnerToken).Scan(&claimed, &canceled); err != nil {
		return RemotePublicationPolicy{}, errors.New("validate remote publication policy ownership")
	}
	if !claimed {
		return RemotePublicationPolicy{}, ErrStaleAttempt
	}
	if canceled {
		return RemotePublicationPolicy{}, ErrCancellationPending
	}
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT policy_json FROM factory_rest_remote_publication_policy WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&raw)
	if err == nil {
		var stored RemotePublicationPolicy
		if json.Unmarshal([]byte(raw), &stored) != nil || !stored.valid() {
			return RemotePublicationPolicy{}, errors.New("invalid stored remote publication policy")
		}
		if err := tx.Commit(); err != nil {
			return RemotePublicationPolicy{}, err
		}
		return stored, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RemotePublicationPolicy{}, errors.New("read remote publication policy")
	}
	if policy.Provider == ProviderGitHub {
		// Use the last confirmed result, even across failed and answer-only runs.
		err = tx.QueryRowContext(ctx, `SELECT o.provider_json::json->>'branch', o.provider_json::json->>'number', o.provider_json::json->>'commit'
		 FROM factory_thread_jobs j JOIN factory_thread_jobs prev ON prev.thread_id=j.thread_id AND prev.position<j.position
		 JOIN factory_job_provider_outcomes o ON o.job_id=prev.job_id
		 JOIN factory_rest_remote_publication_policy p ON p.job_id=prev.job_id
		 WHERE j.job_id=$1 AND o.provider_json::json->>'provider'='github' AND o.provider_json::json->>'repository'=$2 AND p.policy_json::json->>'base_branch'=$3
		 ORDER BY prev.position DESC LIMIT 1`, a.JobID, policy.Repository, policy.BaseBranch).Scan(&policy.Branch, &policy.PullNumber, &policy.PreviousCommit)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return RemotePublicationPolicy{}, err
		}
		if !policy.valid() {
			return RemotePublicationPolicy{}, ErrInvalidInput
		}
	}
	if err := saveRemotePolicy(ctx, tx, a.JobID, a.Generation, policy); err != nil {
		return RemotePublicationPolicy{}, err
	}
	if err := tx.Commit(); err != nil {
		return RemotePublicationPolicy{}, err
	}
	return policy, nil
}
