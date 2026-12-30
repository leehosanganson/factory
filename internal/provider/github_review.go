package restprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// PullRequestReview contains the decision shown to the request owner and the
// branch the pull request merges into.
type PullRequestReview struct {
	number                         int
	project, sourceProject, branch string
	FactoryBy                      string     `json:"factory_by,omitempty"`
	State                          string     `json:"state"`
	By                             string     `json:"by,omitempty"`
	At                             *time.Time `json:"at,omitempty"`
	Base                           string     `json:"base,omitempty"`
	Head                           string     `json:"-"`
	BaseSHA                        string     `json:"-"`
	Behind                         bool       `json:"behind,omitempty"`
	Unchecked                      bool       `json:"unchecked,omitempty"`
	ComparisonUnavailable          bool       `json:"comparison_unavailable,omitempty"`
}

// MatchesDelivery binds a host response to the branch actually published, which may belong to an earlier run.
func (r *PullRequestReview) MatchesDelivery(repository string, number int, branch string) bool {
	return r != nil && r.number == number && r.project == repository && r.sourceProject == repository && branch != "" && r.branch == branch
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
	if reviewPoll(ctx) != nil {
		return read(ctx, endpoint)
	}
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
	if entry.review == nil || entry.review.ComparisonUnavailable {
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
	type repo struct {
		FullName string `json:"full_name"`
	}
	var pr struct {
		Mergeable *bool      `json:"mergeable"`
		Number    int        `json:"number"`
		State     string     `json:"state"`
		Merged    *bool      `json:"merged"`
		MergedAt  *time.Time `json:"merged_at"`
		MergedBy  reviewUser `json:"merged_by"`
		Head      struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo repo   `json:"repo"`
		} `json:"head"`
		Base struct {
			SHA  string `json:"sha"`
			Repo repo   `json:"repo"`
			Ref  string `json:"ref"`
		} `json:"base"`
	}
	if g.doJSON(ctx, http.MethodGet, endpoint, nil, &pr) != nil || pr.Merged == nil {
		return nil
	}
	head := pr.Head.SHA
	if !ValidHeadSHA(head) {
		head = ""
	}
	result := &PullRequestReview{number: pr.Number, project: pr.Base.Repo.FullName, sourceProject: pr.Head.Repo.FullName, branch: pr.Head.Ref, Base: pr.Base.Ref, Head: head}
	if *pr.Merged {
		result.State, result.By, result.At = "merged", pr.MergedBy.Login, pr.MergedAt
		return result
	}
	if pr.State == "closed" {
		result.State = "closed"
		return result
	}
	if pr.State != "open" {
		return nil
	}
	if reviewPoll(ctx) != nil {
		result.State = "waiting"
		return result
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
			result.State, result.By, result.At = review.State, review.By, review.At
			result.BaseSHA = pr.Base.SHA
			comparison := g.compareReview(ctx, endpoint, pr.Base.SHA, pr.Head.SHA, pr.Mergeable)
			result.ComparisonUnavailable = comparison == unavailable
			result.Behind = comparison == overlap || comparison == tooLarge
			result.Unchecked = comparison == tooLarge
			return result
		}
	}
	return nil // Never report approval from a partial review history.
}

type comparisonFile struct {
	Name     string `json:"filename"`
	Previous string `json:"previous_filename"`
	Status   string `json:"status"`
}

type reviewComparison int

const (
	unavailable reviewComparison = iota
	current
	overlap
	tooLarge
)

// GitHub includes the files only on page one. Page two still reports the
// ancestry counts even when the ticket has no second commit.
func (g *GitHubPublisher) compareReview(ctx context.Context, endpoint, base, head string, mergeable *bool) reviewComparison {
	repo, _, ok := strings.Cut(endpoint, "/pulls/")
	if !ok || !isGitObjectID(base) || !ValidHeadSHA(head) {
		return unavailable
	}
	compare := func(from, to string) string { return repo + "/compare/" + from + "..." + to + "?per_page=1" }
	var ancestry struct {
		Behind *int `json:"behind_by"`
	}
	if g.doJSON(ctx, http.MethodGet, compare(base, head)+"&page=2", nil, &ancestry) != nil || ancestry.Behind == nil || *ancestry.Behind < 0 {
		return unavailable
	}
	if *ancestry.Behind == 0 {
		return current
	}
	if mergeable == nil {
		return unavailable
	}
	if !*mergeable {
		return overlap
	}
	// The two directions give the files since the common ancestor. GitHub
	// caps each list at 300 without a total.
	paths := make(map[string]bool)
	comparison := current
	for side, url := range []string{compare(base, head), compare(head, base)} {
		var result struct {
			Files []comparisonFile `json:"files"`
		}
		err := g.doJSON(ctx, http.MethodGet, url, nil, &result)
		if errors.Is(err, errResponseTooLarge) || len(result.Files) >= 300 {
			return tooLarge
		}
		if err != nil || result.Files == nil {
			return unavailable
		}
		for _, file := range result.Files {
			if file.Name == "" {
				return unavailable
			}
			switch file.Status {
			case "added", "removed", "modified", "copied", "changed", "unchanged":
			case "renamed":
				if file.Previous == "" {
					return unavailable
				}
			default:
				return unavailable
			}
			for _, name := range []string{file.Name, file.Previous} {
				if name == "" {
					continue
				}
				if side == 0 {
					paths[name] = true
				} else if paths[name] {
					comparison = overlap
				}
			}
		}
	}
	return comparison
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
