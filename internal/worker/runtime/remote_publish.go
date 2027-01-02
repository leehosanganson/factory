package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
)

// The description can itself contain a finding. Keep it in the private
// workspace and bind its digest to the hold instead of uploading it.
func (c *remoteWorkerClient) holdChanges(ctx context.Context, claim remoteWorkerClaim, worktree, commit string, change restprovider.Change, report secretscan.Result) (*restjobs.RemotePublicationResult, error) {
	if !c.secretCheck.Load() {
		// An old Controller cannot bind consent to this commit. Do not give
		// it a replayable description that an old Worker could send unchecked.
		if err := c.recordPublicationIntent(ctx, claim.Attempt, commit); err != nil {
			return nil, err
		}
		return &restjobs.RemotePublicationResult{}, restprovider.ErrPushRefused
	}
	text, err := json.Marshal(change)
	if err != nil {
		return nil, errors.New("cannot retain publication")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(text))
	file, err := os.CreateTemp(filepath.Dir(worktree), ".held-")
	if err != nil {
		return nil, errors.New("cannot retain publication")
	}
	defer os.Remove(file.Name())
	_, err = file.Write(text)
	closeErr := file.Close()
	if err != nil || closeErr != nil || os.Rename(file.Name(), filepath.Join(filepath.Dir(worktree), "held-"+digest)) != nil {
		return nil, errors.New("cannot retain publication")
	}
	return &restjobs.RemotePublicationResult{Held: &restjobs.HeldPublication{Commit: commit, Digest: digest, ReviewHead: change.ReviewHead, ReviewBase: change.ReviewBase, Result: report}}, errors.New(restjobs.FailureSecret.Reason())
}

// A newer run of the ticket replaces every earlier hold, which can then no
// longer be sent.
func removeHeldDescriptions(worktree string) {
	dir := filepath.Dir(worktree)
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		if strings.HasPrefix(file.Name(), "held-") || strings.HasPrefix(file.Name(), ".held-") {
			_ = os.Remove(filepath.Join(dir, file.Name()))
		}
	}
}

func refusalReason(err error) restjobs.Failure {
	if errors.Is(err, restprovider.ErrWorkflowPermission) {
		return restjobs.FailureWorkflowPermission
	}
	var reason restprovider.ReviewRefusal
	if errors.As(err, &reason) {
		return restjobs.Failure(reason)
	}
	return restjobs.FailurePushRefused
}

func publishRemoteChanges(ctx context.Context, publisher restprovider.Publisher, claim remoteWorkerClaim, worktree, commit string, change restprovider.Change, recordIntent func(context.Context, string) error) (restjobs.RemotePublicationResult, error) {
	result := restjobs.RemotePublicationResult{}
	policy := claim.Publication
	if ctx == nil || publisher == nil || policy == nil || (policy.Provider != restjobs.ProviderGitHub && policy.Provider != restjobs.ProviderGitLab) || recordIntent == nil {
		return result, errors.New("remote publication is unavailable")
	}
	result.NotSent = true
	if err := recordIntent(ctx, commit); err != nil {
		if ctx.Err() != nil {
			// A stopped run says so, and the ticket shows the stop.
			return result, ctx.Err()
		}
		return result, errors.New("remote publication intent was not acknowledged")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// The publisher may push before its PR request fails. Never retry this call.
	outcome, err := publisher.Publish(ctx, change.Describe(restprovider.PublishRequest{JobID: claim.Job.ID, Repository: policy.Repository, BaseBranch: policy.BaseBranch, Worktree: worktree, Branch: policy.TargetBranch(claim.Job.ID), PullNumber: policy.PullNumber, PreviousCommit: policy.PreviousCommit, Commit: commit}))
	if errors.Is(err, restprovider.ErrNotSent) {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, err
	}
	result.NotSent = false
	result.Uncertain = true
	if errors.Is(err, restprovider.ErrWorkflowPermission) {
		return restjobs.RemotePublicationResult{}, restprovider.ErrWorkflowPermission
	}
	if errors.Is(err, restprovider.ErrPushRefused) || errors.Is(err, restprovider.ErrDescriptionRefused) {
		var reason restprovider.ReviewRefusal
		if errors.As(err, &reason) {
			return restjobs.RemotePublicationResult{}, reason
		}
		return restjobs.RemotePublicationResult{}, restprovider.ErrPushRefused
	}
	if err != nil {
		return result, errors.New("remote publication failed after possible write")
	}
	if outcome.Provider != policy.Provider || outcome.Repository != policy.Repository || outcome.Branch != policy.TargetBranch(claim.Job.ID) || policy.PullNumber != 0 && outcome.Number != policy.PullNumber || outcome.Commit != commit || outcome.State != "open" || outcome.Number < 1 {
		return result, errors.New("remote publication outcome did not match intent")
	}
	result.Uncertain = false
	result.Outcome = &restjobs.ProviderOutcome{Provider: outcome.Provider, Repository: outcome.Repository, Branch: outcome.Branch, Commit: outcome.Commit, Number: outcome.Number, URL: outcome.URL, State: outcome.State}
	return result, nil
}

// countedPublisher counts a commit as sent before it can leave this computer, so a lost answer never leads to a second
// pull request. When that cannot be saved, nothing is sent and Start again may send the commit.
type countedPublisher struct {
	restprovider.Publisher
	count   func(commit string) error
	counted func() (string, error)
}

func (p countedPublisher) Publish(ctx context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
	before, err := p.counted()
	if err != nil {
		return restprovider.Outcome{}, errors.Join(restprovider.ErrNotSent, err)
	}
	if err := p.count(request.Commit); err != nil {
		return restprovider.Outcome{}, errors.Join(restprovider.ErrNotSent, err)
	}
	if err := ctx.Err(); err != nil {
		// Stopped before the provider was called, so nothing was sent.
		return restprovider.Outcome{}, errors.Join(restprovider.ErrNotSent, err, p.count(before))
	}
	outcome, err := p.Publisher.Publish(ctx, request)
	if errors.Is(err, restprovider.ErrPushRefused) || errors.Is(err, restprovider.ErrNotSent) {
		// A refusal is also proof that the commit can be sent on Start again.
		if restoreErr := p.count(before); restoreErr != nil {
			return restprovider.Outcome{}, errors.Join(err, restoreErr)
		}
	}
	return outcome, err
}
