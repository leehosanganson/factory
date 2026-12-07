package runtime

import (
	"context"
	"errors"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

func publishRemoteChanges(ctx context.Context, publisher restprovider.Publisher, claim remoteWorkerClaim, worktree, commit string, recordIntent func(context.Context, string) error) (restjobs.RemotePublicationResult, error) {
	result := restjobs.RemotePublicationResult{}
	policy := claim.Publication
	if ctx == nil || publisher == nil || policy == nil || policy.Provider != "github" || recordIntent == nil {
		return result, errors.New("remote publication is unavailable")
	}
	if err := recordIntent(ctx, commit); err != nil {
		return result, errors.New("remote publication intent was not acknowledged")
	}
	// A recorded intent requires explicit recovery even if cancellation prevents the call.
	result.Uncertain = true
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// The publisher may push before its PR request fails. Never retry this call.
	outcome, err := publisher.Publish(ctx, restprovider.PublishRequest{JobID: claim.Job.ID, Repository: policy.Repository, BaseBranch: policy.BaseBranch, Worktree: worktree, Branch: restprovider.JobBranch(claim.Job.ID), Commit: commit, Title: "Factory job " + claim.Job.ID, Summary: "Factory completed the configured execution and checks. Independent review remains required."})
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
