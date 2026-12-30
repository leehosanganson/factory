package restprovider

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

// ReviewPoll is one background status read. It skips review history and never
// puts an incomplete review into the interactive approval cache.
type ReviewPoll struct{ RetryAt time.Time }
type pollKey struct{}

func (p *ReviewPoll) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, pollKey{}, p)
}

func reviewPoll(ctx context.Context) *ReviewPoll {
	p, _ := ctx.Value(pollKey{}).(*ReviewPoll)
	return p
}

func observeReviewLimit(ctx context.Context, resp *http.Response) {
	poll := reviewPoll(ctx)
	if poll == nil {
		return
	}
	h := resp.Header
	now := time.Now()
	retry := h.Get("Retry-After")
	if delay, err := strconv.ParseUint(retry, 10, 32); err == nil {
		poll.RetryAt = now.Add(time.Duration(delay) * time.Second)
	} else if date, err := http.ParseTime(retry); err == nil {
		poll.RetryAt = date
	}
	for _, prefix := range []string{"X-RateLimit-", "RateLimit-"} {
		if h.Get(prefix+"Remaining") != "0" && resp.StatusCode != http.StatusTooManyRequests {
			continue
		}
		if reset, err := strconv.ParseInt(h.Get(prefix+"Reset"), 10, 64); err == nil && time.Unix(reset, 0).After(poll.RetryAt) {
			poll.RetryAt = time.Unix(reset, 0)
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests && !poll.RetryAt.After(now) {
		poll.RetryAt = now.Add(5 * time.Minute)
	}
}
