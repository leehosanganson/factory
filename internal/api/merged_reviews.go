package restapi

import (
	"context"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

func (h *Handler) RunMergedReviews(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	store, ok := h.manager.(restjobs.ThreadStore)
	if !ok || h.config.GitHubReviewer == nil && h.config.GitLabReviewer == nil && h.github == nil {
		return
	}
	h.checkMergedReviews(ctx, store)
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case id := <-h.reviewWake:
			if snapshot, err := store.GetThread(id); err == nil {
				h.checkMergedResult(ctx, store, restjobs.SummarizeThread(snapshot))
			}
		case <-timer.C:
			h.checkMergedReviews(ctx, store)
			timer.Reset(time.Minute)
		}
	}
}

func (h *Handler) checkMergedReviews(ctx context.Context, store restjobs.ThreadStore) {
	reviews, ok := store.(restjobs.ReviewStore)
	if !ok {
		return
	}
	now := h.now()
	if claimed, err := reviews.ClaimReview(ctx, "", restjobs.ReviewSweep, now, now.Add(time.Minute)); err != nil || !claimed {
		return
	}
	var before, sequence uint64
	for ctx.Err() == nil {
		page, err := reviews.ListPendingReviews(ctx, before, sequence)
		if err != nil {
			return
		}
		for _, row := range page.Threads {
			if ctx.Err() != nil {
				return
			}
			h.checkMergedResult(ctx, store, row)
		}
		if !page.HasMore {
			return
		}
		before, sequence = page.NextSequence, page.SnapshotSequence
	}
}

func (h *Handler) checkMergedResult(ctx context.Context, store restjobs.ThreadStore, row restjobs.ThreadSummary) {
	job := row.Result
	if job == nil || job.Provider == nil || job.ID != row.LatestJob || restjobs.DeriveThreadState(row) != restjobs.ThreadStateReview {
		return
	}
	if row.BlockedCount > 0 || row.LatestStatus != restjobs.StatusSucceeded || row.CriteriaSummary != nil && row.CriteriaSummary.Open > 0 {
		return
	}
	reviews := h.readResultReviews(ctx, *job, true)
	if reviews[0].MergeBlocked != "" || ctx.Err() != nil {
		return
	}
	if release, ok := h.beginMerge(row.ID); ok {
		defer release()
		_, _ = store.CompleteMergedThread(row.ID, job.ID)
	}
}

func (h *Handler) resultReviews(ctx context.Context, job restjobs.Snapshot) []ownerPullRequest {
	return h.readResultReviews(ctx, job, false)
}

func (h *Handler) readResultReviews(ctx context.Context, job restjobs.Snapshot, background bool) []ownerPullRequest {
	published := job.Provider
	requests := []ownerPullRequest{{branch: published.Branch, URL: published.URL, Number: published.Number, Commit: published.Commit}}
	for _, other := range published.Additional {
		requests = append(requests, ownerPullRequest{branch: other.Branch, URL: other.URL, Number: other.Number, Commit: other.Commit})
	}
	for index := range requests {
		request := &requests[index]
		if !restprovider.ValidHeadSHA(request.Commit) {
			request.Commit = ""
		}
		h.loadReview(ctx, job, request, background)
	}
	requests[0].MergeBlocked = mergeBlocker(requests)
	return requests
}

func mergeBlocker(requests []ownerPullRequest) string {
	pending := false
	for _, request := range requests {
		switch {
		case request.Review == nil:
			pending = true
		case request.Review.State == "closed":
			return "closed"
		case request.Review.State != "merged":
			pending = true
		case request.Head == "" || request.Commit == "":
			return "unknown"
		case !strings.EqualFold(request.Head, request.Commit):
			return "changed"
		}
	}
	if pending {
		return "pending"
	}
	return ""
}

func (h *Handler) savedReview(ctx context.Context, job restjobs.Snapshot, pr *ownerPullRequest, background bool) *restprovider.PullRequestReview {
	github := h.githubPublisherFor(job)
	if github == nil && (job.Provider.Provider != restjobs.ProviderGitLab || h.config.GitLabReviewer == nil) {
		return nil
	}
	store, ok := h.manager.(restjobs.ReviewStore)
	var saved restjobs.ReviewRecord
	if ok {
		var err error
		saved, err = store.SavedReview(ctx, job.ID, pr.Number)
		if err != nil {
			return nil
		}
	}
	if saved.State != "merged" || saved.Head == "" {
		var poll restprovider.ReviewPoll
		if background {
			if !ok || saved.State == "closed" || pr.Commit == "" {
				return nil
			}
			now := h.now()
			claimed, err := store.ClaimReview(ctx, job.Provider.Provider, pr.URL, now, now.Add(5*time.Minute))
			if err != nil || !claimed {
				return nil
			}
			ctx = poll.Context(ctx)
		}
		var review *restprovider.PullRequestReview
		switch job.Provider.Provider {
		case restjobs.ProviderGitHub:
			review = github.Review(ctx, job.Provider.Repository, pr.Number, job.ID)
		case restjobs.ProviderGitLab:
			review = h.config.GitLabReviewer.Review(ctx, job.Provider.Repository, pr.Number, pr.URL, job.ID)
		}
		if !poll.RetryAt.IsZero() {
			_, _ = store.ClaimReview(ctx, job.Provider.Provider, "", h.now(), poll.RetryAt)
		}
		if review.MatchesDelivery(job.Provider.Repository, pr.Number, pr.branch) && (saved.State != "merged" || review.State == "merged") {
			record := restjobs.ReviewRecord{State: review.State, By: review.By, At: review.At, Head: review.Head, Base: review.Base}
			if ok && (saved.State != record.State || saved.Head != record.Head || saved.By != record.By || saved.Base != record.Base || !sameReviewTime(saved.At, record.At)) {
				if err := store.SaveReview(ctx, job.ID, pr.Number, record); err != nil && review.State == "merged" {
					return nil
				}
			}
			return review
		}
	}
	if saved.State != "merged" && saved.State != "closed" {
		// Keep Changed stable without allowing approval from a stale review.
		pr.lastOpen = saved.State != ""
		return nil
	}
	return &restprovider.PullRequestReview{State: saved.State, By: saved.By, At: saved.At, Head: saved.Head, Base: saved.Base}
}

func sameReviewTime(first, second *time.Time) bool {
	return first == second || first != nil && second != nil && first.Equal(*second)
}
