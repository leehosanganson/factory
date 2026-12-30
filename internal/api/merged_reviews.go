package restapi

import (
	"context"
	"sort"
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
	checks := time.NewTicker(3 * time.Second)
	defer checks.Stop()
	h.pollGitHubChecks(ctx)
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
		case <-checks.C:
			h.pollGitHubChecks(ctx)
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
	defer h.checkGitHubIssues(ctx, store)
	var queue []pendingReview
	var before, sequence uint64
	for ctx.Err() == nil {
		page, err := reviews.ListPendingReviews(ctx, before, sequence)
		if err != nil {
			return
		}
		for _, row := range page.Threads {
			queue = appendPendingReviews(ctx, reviews, queue, row, now)
		}
		if !page.HasMore {
			h.pollReviews(ctx, store, queue)
			return
		}
		before, sequence = page.NextSequence, page.SnapshotSequence
	}
}

type pendingReview struct {
	threadID  string
	job       *restjobs.Snapshot
	requests  []ownerPullRequest
	index     int
	checkedMS int64
}

func (h *Handler) checkMergedResult(ctx context.Context, store restjobs.ThreadStore, row restjobs.ThreadSummary) {
	if reviews, ok := store.(restjobs.ReviewStore); ok {
		h.pollReviews(ctx, store, appendPendingReviews(ctx, reviews, nil, row, h.now()))
	}
}

func appendPendingReviews(ctx context.Context, reviews restjobs.ReviewStore, queue []pendingReview, row restjobs.ThreadSummary, now time.Time) []pendingReview {
	job := row.Result
	if job == nil || job.Provider == nil || job.ID != row.LatestJob || restjobs.DeriveThreadState(row) != restjobs.ThreadStateReview {
		return queue
	}
	if row.BlockedCount > 0 || row.LatestStatus != restjobs.StatusSucceeded || row.CriteriaSummary != nil && row.CriteriaSummary.Open > 0 {
		return queue
	}
	requests := deliveredReviews(*job)
	for i, request := range requests {
		saved, err := reviews.SavedReview(ctx, job.ID, request.Number)
		if err != nil {
			continue
		}
		if saved.State != "merged" && saved.CheckedMS != 0 && now.Before(time.UnixMilli(saved.CheckedMS).Add(reviewInterval(saved.State))) {
			continue
		}
		queue = append(queue, pendingReview{row.ID, job, requests, i, saved.CheckedMS})
	}
	return queue
}

func reviewInterval(state string) time.Duration {
	if state == "closed" {
		return 30 * time.Minute
	}
	return 5 * time.Minute
}

func (h *Handler) pollReviews(ctx context.Context, store restjobs.ThreadStore, queue []pendingReview) {
	// Sort across pages and individual deliveries, not just within a ticket.
	sort.SliceStable(queue, func(i, j int) bool { return queue[i].checkedMS < queue[j].checkedMS })
	for _, item := range queue {
		if ctx.Err() != nil {
			return
		}
		h.loadReview(ctx, *item.job, &item.requests[item.index], true)
		if mergeBlocker(item.requests) != "" || ctx.Err() != nil {
			continue
		}
		if release, ok := h.beginMerge(item.threadID); ok {
			_, _ = store.CompleteMergedThread(item.threadID, item.job.ID)
			release()
		}
	}
}

func deliveredReviews(job restjobs.Snapshot) []ownerPullRequest {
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
	}
	return requests
}

func (h *Handler) resultReviews(ctx context.Context, job restjobs.Snapshot) []ownerPullRequest {
	requests := deliveredReviews(job)
	for i := range requests {
		h.loadReview(ctx, job, &requests[i], false)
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

func reviewRecord(review *restprovider.PullRequestReview) restjobs.ReviewRecord {
	return restjobs.ReviewRecord{State: review.State, By: review.By, At: review.At, Head: review.Head, Base: review.Base}
}

func (h *Handler) savedReview(ctx context.Context, job restjobs.Snapshot, pr *ownerPullRequest, background bool) *restprovider.PullRequestReview {
	store, ok := h.manager.(restjobs.ReviewStore)
	var saved restjobs.ReviewRecord
	if ok {
		var err error
		saved, err = store.SavedReview(ctx, job.ID, pr.Number)
		if err != nil {
			return nil
		}
	}
	github := h.githubPublisherFor(job)
	connected := github != nil || job.Provider.Provider == restjobs.ProviderGitLab && h.config.GitLabReviewer != nil
	if background && !connected {
		return nil
	}
	// Time alone is not needed for background completion. A later page read
	// can recover it under the same shared limits as a background poll.
	if connected && (saved.State != "merged" || saved.Head == "" || !background && saved.At == nil) {
		var poll restprovider.ReviewPoll
		if background || saved.State == "merged" {
			if !ok || background && pr.Commit == "" {
				return storedReview(saved, pr)
			}
			now := h.now()
			claimed, err := store.ClaimReview(ctx, job.Provider.Provider, pr.URL, now, now.Add(reviewInterval(saved.State)))
			if err != nil || !claimed || store.MarkReviewChecked(ctx, job.ID, pr.Number, now) != nil {
				return storedReview(saved, pr)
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
			record := reviewRecord(review)
			if ok && (saved.State != record.State || saved.Head != record.Head || saved.By != record.By || saved.Base != record.Base || !sameReviewTime(saved.At, record.At)) {
				if err := store.SaveReview(ctx, job.ID, pr.Number, record); err != nil && review.State == "merged" {
					return storedReview(saved, pr)
				}
				if record.State == "merged" {
					// A concurrent write may have confirmed different details first.
					if updated, err := store.SavedReview(ctx, job.ID, pr.Number); err == nil && updated.State == "merged" {
						return storedReview(updated, pr)
					}
					return storedReview(saved, pr)
				}
			}
			return review
		}
	}
	return storedReview(saved, pr)
}

func storedReview(saved restjobs.ReviewRecord, pr *ownerPullRequest) *restprovider.PullRequestReview {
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
