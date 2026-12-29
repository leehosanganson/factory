package restprovider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PullRequestReview contains the decision shown to the request owner and the
// branch the pull request merges into.
type PullRequestReview struct {
	FactoryBy string     `json:"factory_by,omitempty"`
	State     string     `json:"state"`
	By        string     `json:"by,omitempty"`
	At        *time.Time `json:"at,omitempty"`
	Base      string     `json:"base,omitempty"`
	Head      string     `json:"-"`
}

type reviewCache struct {
	sync.Mutex
	entries map[string]cachedReview
}

type cachedReview struct {
	review  PullRequestReview
	expires time.Time
}

// Review reads GitHub without publishing or reconciling. Unavailable data is
// distinct from a successful lookup that found no decisions.
func (g *GitHubPublisher) Review(ctx context.Context, repository string, number int) *PullRequestReview {
	if g == nil || g.client == nil || g.token == "" || validateProviderURL(g.apiURL) != nil || !ValidRepository(repository) || number < 1 {
		return nil
	}
	return g.reviews.lookup(ctx, g.pullEndpoint(repository, number), g.readReview)
}

func (c *reviewCache) lookup(ctx context.Context, endpoint string, read func(context.Context, string) *PullRequestReview) *PullRequestReview {
	c.Lock()
	entry := c.entries[endpoint]
	c.Unlock()
	if time.Now().Before(entry.expires) {
		return &entry.review
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	review := read(ctx, endpoint)
	if review == nil {
		return nil
	}
	c.Lock()
	defer c.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]cachedReview)
	}
	if len(c.entries) >= 500 {
		for key := range c.entries {
			delete(c.entries, key)
			break
		}
	}
	c.entries[endpoint] = cachedReview{*review, time.Now().Add(time.Minute)}
	return review
}

// ReviewFresh reads the review from GitHub, skipping any cached answer, for a
// decision such as a merge that must not act on a stale review.
func (g *GitHubPublisher) ReviewFresh(ctx context.Context, repository string, number int) *PullRequestReview {
	if g == nil {
		return nil
	}
	g.forgetReview(repository, number)
	return g.Review(ctx, repository, number)
}

// pullEndpoint is the pull request URL, which is also the review cache key.
func (g *GitHubPublisher) pullEndpoint(repository string, number int) string {
	return fmt.Sprintf("%s/repos/%s/pulls/%d", g.apiURL, repository, number)
}

func (g *GitHubPublisher) forgetReview(repository string, number int) {
	g.reviews.Lock()
	defer g.reviews.Unlock()
	delete(g.reviews.entries, g.pullEndpoint(repository, number))
}

type reviewUser struct {
	Login string `json:"login"`
}

func (g *GitHubPublisher) readReview(ctx context.Context, endpoint string) *PullRequestReview {
	var pr struct {
		State    string     `json:"state"`
		Merged   *bool      `json:"merged"`
		MergedAt *time.Time `json:"merged_at"`
		MergedBy reviewUser `json:"merged_by"`
		Head     struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if g.doJSON(ctx, http.MethodGet, endpoint, nil, &pr) != nil || pr.Merged == nil {
		return nil
	}
	if *pr.Merged {
		return &PullRequestReview{State: "merged", By: pr.MergedBy.Login, At: pr.MergedAt, Base: pr.Base.Ref}
	}
	if pr.State == "closed" {
		return &PullRequestReview{State: "closed", Base: pr.Base.Ref}
	}
	if pr.State != "open" {
		return nil
	}
	latest := make(map[string]PullRequestReview)
	for page := 1; page <= 10; page++ {
		var reviews []struct {
			State       string     `json:"state"`
			User        reviewUser `json:"user"`
			SubmittedAt *time.Time `json:"submitted_at"`
		}
		url := fmt.Sprintf("%s/reviews?per_page=100&page=%d", endpoint, page)
		if g.doJSON(ctx, http.MethodGet, url, nil, &reviews) != nil {
			return nil
		}
		for _, r := range reviews {
			if r.State != "APPROVED" && r.State != "CHANGES_REQUESTED" {
				continue
			}
			login := strings.ToLower(r.User.Login)
			if login == "" || r.SubmittedAt == nil {
				return nil
			}
			if prev := latest[login]; prev.At == nil || !r.SubmittedAt.Before(*prev.At) {
				latest[login] = PullRequestReview{State: strings.ToLower(r.State), By: r.User.Login, At: r.SubmittedAt}
			}
		}
		if len(reviews) < 100 {
			review := overallReview(latest)
			review.Base = pr.Base.Ref
			if ValidHeadSHA(pr.Head.SHA) {
				review.Head = pr.Head.SHA
			}
			return review
		}
	}
	return nil // Never report approval from a partial review history.
}

// One outstanding request for changes takes precedence over other approvals.
func overallReview(latest map[string]PullRequestReview) *PullRequestReview {
	result := PullRequestReview{State: "waiting"}
	for _, review := range latest {
		if result.State == "changes_requested" && review.State != result.State {
			continue
		}
		if review.State != result.State || review.At.After(*result.At) || review.At.Equal(*result.At) && review.By < result.By {
			result = review
		}
	}
	return &result
}
