package runtime

import (
	"context"
	"errors"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

func publishRemoteChanges(ctx context.Context, publisher restprovider.Publisher, claim remoteWorkerClaim, worktree, commit string, change restprovider.Change, recordIntent func(context.Context, string) error) (restjobs.RemotePublicationResult, error) {
	result := restjobs.RemotePublicationResult{}
	policy := claim.Publication
	if ctx == nil || publisher == nil || policy == nil || (policy.Provider != restjobs.ProviderGitHub && policy.Provider != restjobs.ProviderGitLab) || recordIntent == nil {
		return result, errors.New("remote publication is unavailable")
	}
	if err := recordIntent(ctx, commit); err != nil {
		if ctx.Err() != nil {
			// A stopped run says so, and the ticket shows the stop.
			return result, ctx.Err()
		}
		return result, errors.New("remote publication intent was not acknowledged")
	}
	// A recorded intent requires explicit recovery even if cancellation prevents the call.
	result.Uncertain = true
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// The publisher may push before its PR request fails. Never retry this call.
	outcome, err := publisher.Publish(ctx, restprovider.PublishRequest{JobID: claim.Job.ID, Repository: policy.Repository, BaseBranch: policy.BaseBranch, Worktree: worktree, Branch: restprovider.JobBranch(claim.Job.ID), Commit: commit, Title: change.Title(), Summary: change.Summary()})
	if errors.Is(err, restprovider.ErrPushRefused) {
		return restjobs.RemotePublicationResult{}, restprovider.ErrPushRefused
	}
	if err != nil {
		return result, errors.New("remote publication failed after possible write")
	}
	if outcome.Provider != policy.Provider || outcome.Repository != policy.Repository || outcome.Branch != restprovider.JobBranch(claim.Job.ID) || outcome.Commit != commit || outcome.State != "open" || outcome.Number < 1 {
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
		return restprovider.Outcome{}, err
	}
	if err := p.count(request.Commit); err != nil {
		return restprovider.Outcome{}, err
	}
	if err := ctx.Err(); err != nil {
		// Stopped before the provider was called, so nothing was sent.
		return restprovider.Outcome{}, errors.Join(err, p.count(before))
	}
	outcome, err := p.Publisher.Publish(ctx, request)
	if errors.Is(err, restprovider.ErrPushRefused) {
		// A refusal is also proof that the commit can be sent on Start again.
		if restoreErr := p.count(before); restoreErr != nil {
			return restprovider.Outcome{}, restoreErr
		}
	}
	return outcome, err
}
