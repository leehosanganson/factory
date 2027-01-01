package restprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type GitHubPublisher struct {
	reviews       reviewCache
	token         string
	client        *http.Client
	apiURL        string
	push          func(context.Context, string, string, string) error
	pushWithToken func(context.Context, string, string, string, string, string) error
}

type PullRequest struct {
	Title  string `json:"title"`
	Merged bool   `json:"merged"`
	Number int    `json:"number"`
	State  string `json:"state"`
	Body   string `json:"body"`
	URL    string `json:"html_url"`
	Head   struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

func newGitHubPublisher(token string, client *http.Client, apiURL string, push func(context.Context, string, string, string) error) *GitHubPublisher {
	if client == nil {
		client = http.DefaultClient
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &GitHubPublisher{token: token, client: &clientCopy, apiURL: strings.TrimRight(apiURL, "/"), push: push}
}

func NewGitHubPublisher(token string, client *http.Client, push func(context.Context, string, string, string) error) *GitHubPublisher {
	return newGitHubPublisher(token, client, GitHubAPIOrigin, push)
}

func NewGitHubPublisherWithTokenPush(token string, client *http.Client, push func(context.Context, string, string, string, string, string) error) *GitHubPublisher {
	return NewGitHubPublisherWithTokenPushAt(GitHubAPIOrigin, token, client, push)
}

// NewGitHubPublisherWithTokenPushAt is NewGitHubPublisherWithTokenPush for a
// given API origin. Production passes api.github.com; the origin must still
// pass the provider URL check.
func NewGitHubPublisherWithTokenPushAt(apiURL, token string, client *http.Client, push func(context.Context, string, string, string, string, string) error) *GitHubPublisher {
	publisher := newGitHubPublisher(token, client, apiURL, nil)
	publisher.pushWithToken = push
	return publisher
}

func (g *GitHubPublisher) Reconcile(ctx context.Context, request PublishRequest) (Outcome, error) {
	if ctx == nil || ctx.Err() != nil || validateRequest(request) != nil || g == nil || g.client == nil || g.token == "" || validateProviderURL(g.apiURL) != nil {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	endpoint, err := url.JoinPath(g.apiURL, "repos", request.Repository, "pulls")
	if err != nil {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	if request.PullNumber > 0 {
		pr, err := g.readContinuation(ctx, request)
		if err != nil {
			return Outcome{}, err
		}
		// A delayed head can exhaust the read budget before the description
		// edit. The pinned review and exact new commit prove arrival even
		// then. An unchanged commit still needs the managed run marker.
		if pr.Head.SHA != request.Commit || (request.PreviousCommit == request.Commit && managedReview(pr.Body) && !strings.Contains(pr.Body, jobMarker(request.JobID))) {
			return Outcome{}, ErrPublicationAbsent
		}
		return outcomeFor(pr, request, request.Branch), nil
	}
	pr, found, err := g.findJobPR(ctx, endpoint, request)
	if err != nil {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	if !found {
		return Outcome{}, ErrPublicationAbsent
	}
	return outcomeFor(pr, request, JobBranch(request.JobID)), nil
}

func (g *GitHubPublisher) Publish(ctx context.Context, request PublishRequest) (Outcome, error) {
	if ctx == nil || ctx.Err() != nil {
		return Outcome{}, ErrNotSent
	}
	if err := validateRequest(request); err != nil {
		return Outcome{}, errors.Join(ErrNotSent, err)
	}
	if g == nil || g.client == nil || g.token == "" || (g.push == nil && g.pushWithToken == nil) || validateProviderURL(g.apiURL) != nil {
		return Outcome{}, ErrNotSent
	}
	branch := JobBranch(request.JobID)
	if request.PullNumber > 0 {
		branch = request.Branch
		pr, err := g.readContinuation(ctx, request)
		if err != nil {
			return Outcome{}, err
		}
		if pr.Head.SHA == request.Commit {
			return g.updateContinuation(ctx, request, pr, time.Now().Add(confirmWindow))
		}
		if pr.Head.SHA != request.PreviousCommit {
			return Outcome{}, reviewChanged
		}
		if request.reviewBase != "" && request.reviewBase != pr.Base.SHA {
			return Outcome{}, ReviewRefusal(restjobs.FailureReviewMoved)
		}
	}
	var pushErr error
	if g.pushWithToken != nil {
		pushErr = g.pushWithToken(ctx, g.token, request.Repository, request.Worktree, branch, request.Commit)
	} else {
		pushErr = g.push(ctx, request.Repository, request.Worktree, branch)
	}
	if pushErr != nil {
		if errors.Is(pushErr, ErrNotSent) {
			return Outcome{}, ErrNotSent
		}
		if errors.Is(pushErr, ErrWorkflowPermission) {
			return Outcome{}, ErrWorkflowPermission
		}
		if errors.Is(pushErr, ErrPushRefused) {
			if request.PullNumber > 0 {
				pr, err := g.readContinuation(ctx, request)
				if err == nil && pr.Head.SHA != request.PreviousCommit {
					return Outcome{}, reviewChanged
				}
				if err != nil {
					return Outcome{}, err
				}
				return Outcome{}, reviewPermission
			}
			return Outcome{}, ErrPushRefused
		}
		return Outcome{}, fmt.Errorf("%w: push job branch", ErrUncertain)
	}
	if request.PullNumber > 0 {
		// Read again after the push so edits made during it survive.
		deadline := time.Now().Add(confirmWindow)
		pr, err := g.confirmedContinuation(ctx, request, deadline)
		if err != nil {
			return Outcome{}, ErrUncertain
		}
		return g.updateContinuation(ctx, request, pr, deadline)
	}
	endpoint, err := url.JoinPath(g.apiURL, "repos", request.Repository, "pulls")
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: invalid GitHub PR endpoint", ErrUncertain)
	}
	payload, err := json.Marshal(map[string]string{
		"title": request.Title,
		"head":  branch,
		"base":  request.BaseBranch,
		"body":  reviewBody(request.Title, request.Summary, request.JobID),
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: encode GitHub pull request", ErrUncertain)
	}
	created, found, err := g.findJobPR(ctx, endpoint, request)
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: find GitHub pull request", ErrUncertain)
	}
	if !found {
		if err := g.doJSON(ctx, http.MethodPost, endpoint, payload, &created); err != nil {
			return Outcome{}, fmt.Errorf("%w: create GitHub pull request", ErrUncertain)
		}
		if !validPullRequest(created, request, branch) {
			return Outcome{}, fmt.Errorf("%w: GitHub pull request response identity mismatch", ErrUncertain)
		}
	}
	outcome := outcomeFor(created, request, branch)
	if found || request.needsNumber() {
		patch := request.reviewPatch(created)
		if patch == nil {
			return outcome, nil
		}
		var updated PullRequest
		status, _, err := g.callJSON(ctx, http.MethodPatch, endpoint+"/"+fmt.Sprint(outcome.Number), patch, &updated)
		if err != nil {
			return Outcome{}, descriptionError(status, err)
		}
		if updated.Number != outcome.Number || !validPullRequest(updated, request, branch) {
			return Outcome{}, fmt.Errorf("%w: GitHub pull request update identity mismatch", ErrUncertain)
		}
	}
	return outcome, nil
}

func (g *GitHubPublisher) findJobPR(ctx context.Context, endpoint string, request PublishRequest) (PullRequest, bool, error) {
	var match *PullRequest
	for page := 1; page <= 10; page++ {
		query := url.Values{"head": {strings.Split(request.Repository, "/")[0] + ":" + JobBranch(request.JobID)}, "state": {"all"}, "per_page": {"100"}, "page": {fmt.Sprint(page)}}
		var existing []PullRequest
		if err := g.doJSON(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil, &existing); err != nil {
			return PullRequest{}, false, fmt.Errorf("reconcile GitHub pull request: %w", err)
		}
		for index := range existing {
			pr := &existing[index]
			if pr.Number <= 0 || pr.Head.Ref == "" || pr.Head.SHA == "" || pr.Base.Ref == "" || pr.Base.Repo.FullName == "" || pr.State == "" || pr.URL == "" {
				return PullRequest{}, false, errors.New("incomplete GitHub pull request identity")
			}
			if pr.Head.Ref != JobBranch(request.JobID) {
				continue
			}
			if match != nil || !validPullRequest(*pr, request, JobBranch(request.JobID)) {
				return PullRequest{}, false, errors.New("existing GitHub pull request is ambiguous or does not match job identity")
			}
			copy := *pr
			match = &copy
		}
		if len(existing) < 100 {
			break
		}
		if page == 10 {
			return PullRequest{}, false, errors.New("GitHub pull request lookup exceeded its safe page bound")
		}
	}
	if match == nil {
		return PullRequest{}, false, nil
	}
	return *match, true, nil
}

func validPullRequest(pr PullRequest, request PublishRequest, branch string) bool {
	marker := "<!-- factory-job:" + request.JobID + " -->"
	return pr.Number > 0 && pr.URL == fmt.Sprintf("https://github.com/%s/pull/%d", request.Repository, pr.Number) && pr.Head.Ref == branch && pr.Head.SHA == request.Commit && pr.Base.Ref == request.BaseBranch && pr.Base.Repo.FullName == request.Repository && pr.State == "open" && strings.Contains(pr.Body, marker)
}

func outcomeFor(pr PullRequest, request PublishRequest, branch string) Outcome {
	return Outcome{Provider: "github", Repository: request.Repository, Number: pr.Number, URL: pr.URL, Branch: branch, Commit: request.Commit, State: pr.State}
}

// CloneReview fetches only the reviewed branch, outside the ticket copy.
func (g *GitHubPublisher) CloneReview(ctx context.Context, repository, branch, commit, directory string) (string, error) {
	if ctx == nil || !ValidRepository(repository) || !IsJobBranch(branch) || g == nil || g.token == "" {
		return "", errors.New("invalid review source")
	}
	origin := GitHubWebOrigin + "/" + repository + ".git"
	filtered := filepath.Join(directory, "filtered")
	history, cancel := historyContext(ctx)
	err := fetchReview(history, g.token, origin, branch, commit, filtered, "", true)
	cancel()
	if err == nil {
		return filtered, nil
	}
	fallback := filepath.Join(directory, "fallback")
	if err := fetchReview(ctx, g.token, origin, branch, commit, fallback, "", false); err != nil {
		return "", err
	}
	return fallback, nil
}

// CloneUpdate fetches both histories without exposing credentials to the workspace.
func (g *GitHubPublisher) CloneUpdate(ctx context.Context, r PublishRequest, pr PullRequest, directory string) (string, error) {
	if !ValidRepository(r.Repository) || !IsJobBranch(r.Branch) || g == nil || g.token == "" {
		return "", errors.New("invalid review source")
	}
	if pr.Number == 0 {
		var err error
		pr, err = g.readContinuation(ctx, r)
		if err != nil {
			return "", err
		}
	}
	if !isGitObjectID(pr.Base.SHA) {
		return "", ReviewRefusal(restjobs.FailureReviewLookup)
	}
	if err := fetchReview(ctx, g.token, GitHubWebOrigin+"/"+r.Repository+".git", r.Branch, pr.Head.SHA, directory, r.BaseBranch, false); err != nil {
		return "", err
	}
	tips, err := gitOutput(ctx, directory, "rev-parse", "HEAD", "refs/factory/base")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(tips) != pr.Head.SHA+"\n"+pr.Base.SHA {
		return "", ReviewRefusal(restjobs.FailureReviewMoved)
	}
	return pr.Base.SHA, nil
}

func (g *GitHubPublisher) Ping(ctx context.Context) error {
	if ctx == nil || ctx.Err() != nil || g == nil || g.client == nil || g.token == "" || validateProviderURL(g.apiURL) != nil {
		return errors.New("GitHub provider is not configured")
	}
	var user struct {
		Login string `json:"login"`
	}
	endpoint, err := url.JoinPath(g.apiURL, "user")
	if err != nil {
		return errors.New("GitHub identity endpoint is invalid")
	}
	if err := g.doJSON(ctx, http.MethodGet, endpoint, nil, &user); err != nil {
		return err
	}
	if strings.TrimSpace(user.Login) == "" {
		return errors.New("GitHub provider identity response is incomplete")
	}
	return nil
}

func (g *GitHubPublisher) doJSON(ctx context.Context, method, endpoint string, body []byte, target any) error {
	_, _, err := g.callJSON(ctx, method, endpoint, body, target)
	return err
}

var errGitHubThrottle = errors.New("GitHub rate limit")

// callJSON is doJSON that also reports the HTTP status (0 when no response
// arrived) and, for a non-2xx response, GitHub's short "message" field.
func (g *GitHubPublisher) callJSON(ctx context.Context, method, endpoint string, body []byte, target any) (int, string, error) {
	status, message, _, err := g.call(ctx, method, endpoint, body, target)
	return status, message, err
}

// call also returns where GitHub points to. It never goes there, so the token stays with GitHub.
func (g *GitHubPublisher) call(ctx context.Context, method, endpoint string, body []byte, target any) (int, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", "", errors.New("build GitHub request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, "", "", errors.New("GitHub request transport failed")
	}
	defer resp.Body.Close()
	observeReviewLimit(ctx, resp)
	status := resp.StatusCode
	if status < 200 || status >= 300 {
		var failure struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&failure)
		if status == http.StatusTooManyRequests || status == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" || strings.Contains(strings.ToLower(failure.Message), "rate limit")) {
			return status, failure.Message, resp.Header.Get("Location"), errGitHubThrottle
		}
		return status, failure.Message, resp.Header.Get("Location"), fmt.Errorf("GitHub API returned HTTP %d", status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if len(data) > 1<<20 {
		return status, "", "", errors.New("GitHub API response too large")
	}
	if err != nil || len(bytes.TrimSpace(data)) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return status, "", "", errors.New("GitHub API response was malformed")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return status, "", "", errors.New("GitHub API response was malformed")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return status, "", "", errors.New("GitHub API response was malformed")
	}
	return status, "", "", nil
}

var _ Publisher = (*GitHubPublisher)(nil)
