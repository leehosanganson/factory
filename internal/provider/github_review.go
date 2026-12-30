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
	Behind    bool       `json:"behind,omitempty"`
	Unchecked bool       `json:"unchecked,omitempty"`
}

type reviewCache struct {
	sync.Mutex
	entries map[string]*cachedReview
}

type cachedReview struct {
	run     string
	ready   chan struct{}
	review  *PullRequestReview
	expires time.Time
}

// The dashboard adds viewer-specific attribution. Never share that mutation.
func (entry *cachedReview) copy() *PullRequestReview {
	if entry.review == nil {
		return nil
	}
	review := *entry.review
	return &review
}

// Review reads GitHub without publishing or reconciling. A new run may have
// updated the same pull request, so it cannot reuse the previous run's head.
func (g *GitHubPublisher) Review(ctx context.Context, repository string, number int, run string) *PullRequestReview {
	return g.review(ctx, repository, number, run, false)
}

// ReviewFresh always starts a new read for an approval decision.
func (g *GitHubPublisher) ReviewFresh(ctx context.Context, repository string, number int, run string) *PullRequestReview {
	return g.review(ctx, repository, number, run, true)
}

func (g *GitHubPublisher) review(ctx context.Context, repository string, number int, run string, fresh bool) *PullRequestReview {
	if g == nil || g.client == nil || g.token == "" || validateProviderURL(g.apiURL) != nil || !ValidRepository(repository) || number < 1 {
		return nil
	}
	return g.reviews.lookup(ctx, g.pullEndpoint(repository, number), run, fresh, g.readReview)
}

func (c *reviewCache) lookup(ctx context.Context, endpoint, run string, fresh bool, read func(context.Context, string) *PullRequestReview) *PullRequestReview {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c.Lock()
	entry := c.entries[endpoint]
	if !fresh && entry != nil && entry.run == run && (entry.expires.IsZero() || time.Now().Before(entry.expires)) {
		c.Unlock()
		select {
		case <-entry.ready:
			return entry.copy()
		case <-ctx.Done():
			return nil
		}
	}
	if c.entries == nil {
		c.entries = make(map[string]*cachedReview)
	}
	if entry == nil && len(c.entries) >= 500 {
		for key := range c.entries {
			delete(c.entries, key)
			break
		}
	}
	// Install before reading. A superseded or forgotten read finishes only
	// its own entry, never overwriting the newer one in the map.
	entry = &cachedReview{run: run, ready: make(chan struct{})}
	c.entries[endpoint] = entry
	c.Unlock()

	entry.review = read(ctx, endpoint)
	ttl := time.Minute
	if entry.review == nil {
		ttl = 5 * time.Second
	}
	c.Lock()
	entry.expires = time.Now().Add(ttl)
	close(entry.ready)
	c.Unlock()
	return entry.copy()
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
		Mergeable *bool      `json:"mergeable"`
		State     string     `json:"state"`
		Merged    *bool      `json:"merged"`
		MergedAt  *time.Time `json:"merged_at"`
		MergedBy  reviewUser `json:"merged_by"`
		Head      struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Base struct {
			SHA string `json:"sha"`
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
			if pr.Base.SHA != "" {
				review.Behind, review.Unchecked = g.needsUpdate(ctx, endpoint, pr.Base.SHA, pr.Head.SHA, pr.Mergeable)
			}
			return review
		}
	}
	return nil // Never report approval from a partial review history.
}

type comparisonFile struct {
	Name     string `json:"filename"`
	Previous string `json:"previous_filename"`
	Status   string `json:"status"`
}

// Each direction of GitHub's three-dot comparison lists changes from the
// common ancestor. Only page one includes files, capped at 300 without a total.
func (g *GitHubPublisher) needsUpdate(ctx context.Context, endpoint, base, head string, mergeable *bool) (update, unchecked bool) {
	repo, _, ok := strings.Cut(endpoint, "/pulls/")
	if !ok || !isGitObjectID(base) || !isGitObjectID(head) {
		return true, true
	}
	type comparison struct {
		Behind *int             `json:"behind_by"`
		Files  []comparisonFile `json:"files"`
	}
	read := func(from, to string, result *comparison) bool {
		return g.doJSON(ctx, http.MethodGet, repo+"/compare/"+from+"..."+to+"?per_page=1", nil, result) == nil
	}
	var ticket, project comparison
	if !read(base, head, &ticket) || ticket.Behind == nil || *ticket.Behind < 0 {
		return true, true
	}
	if *ticket.Behind == 0 {
		return false, false
	}
	if mergeable == nil || !*mergeable {
		return true, mergeable == nil
	}
	if !read(head, base, &project) {
		return true, true
	}
	paths := make(map[string]bool)
	for side, files := range [][]comparisonFile{ticket.Files, project.Files} {
		if files == nil || len(files) >= 300 {
			return true, true
		}
		for _, file := range files {
			if file.Name == "" || (file.Status == "renamed" && file.Previous == "") {
				return true, true
			}
			for _, name := range []string{file.Name, file.Previous} {
				if name == "" {
					continue
				}
				if side == 0 {
					paths[name] = true
				} else if paths[name] {
					return true, false
				}
			}
		}
	}
	return false, false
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
