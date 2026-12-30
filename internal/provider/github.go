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
	"strings"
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
		if !validPullRequest(pr, request, request.Branch) {
			return Outcome{}, ErrPublicationAbsent
		}
		return outcomeFor(pr, request, request.Branch), nil
	}
	outcome, found, err := g.findJobPR(ctx, endpoint, request)
	if err != nil {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	if !found {
		return Outcome{}, ErrPublicationAbsent
	}
	return outcome, nil
}

func (g *GitHubPublisher) Publish(ctx context.Context, request PublishRequest) (Outcome, error) {
	if ctx == nil || ctx.Err() != nil {
		return Outcome{}, errors.New("provider request canceled")
	}
	if err := validateRequest(request); err != nil {
		return Outcome{}, err
	}
	if g == nil || g.client == nil || g.token == "" || (g.push == nil && g.pushWithToken == nil) || validateProviderURL(g.apiURL) != nil {
		return Outcome{}, errors.New("GitHub provider is not configured")
	}
	branch := JobBranch(request.JobID)
	if request.PullNumber > 0 {
		branch = request.Branch
		pr, err := g.readContinuation(ctx, request)
		if err != nil {
			return Outcome{}, err
		}
		if pr.Head.SHA == request.Commit {
			return g.updateContinuation(ctx, request)
		}
	}
	var pushErr error
	if g.pushWithToken != nil {
		pushErr = g.pushWithToken(ctx, g.token, request.Repository, request.Worktree, branch, request.Commit)
	} else {
		pushErr = g.push(ctx, request.Repository, request.Worktree, branch)
	}
	if pushErr != nil {
		if errors.Is(pushErr, ErrPushRefused) {
			return Outcome{}, ErrPushRefused
		}
		return Outcome{}, fmt.Errorf("%w: push job branch", ErrUncertain)
	}
	if request.PullNumber > 0 {
		return g.updateContinuation(ctx, request)
	}
	endpoint, err := url.JoinPath(g.apiURL, "repos", request.Repository, "pulls")
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: invalid GitHub PR endpoint", ErrUncertain)
	}
	payload, err := json.Marshal(map[string]string{
		"title": request.Title,
		"head":  branch,
		"base":  request.BaseBranch,
		"body":  request.Summary + "\n\n<!-- factory-job:" + request.JobID + " -->",
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: encode GitHub pull request", ErrUncertain)
	}
	outcome, found, err := g.findJobPR(ctx, endpoint, request)
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: find GitHub pull request", ErrUncertain)
	}
	if !found {
		var created PullRequest
		if err := g.doJSON(ctx, http.MethodPost, endpoint, payload, &created); err != nil {
			return Outcome{}, fmt.Errorf("%w: create GitHub pull request", ErrUncertain)
		}
		if !validPullRequest(created, request, branch) {
			return Outcome{}, fmt.Errorf("%w: GitHub pull request response identity mismatch", ErrUncertain)
		}
		outcome = outcomeFor(created, request, branch)
	}
	// The request is confirmed. A failed edit cannot undo that publication, but an answer that shows another state can.
	if found || request.needsNumber() {
		var updated PullRequest
		err := g.doJSON(ctx, http.MethodPatch, endpoint+"/"+fmt.Sprint(outcome.Number), request.updateText(outcome.Number, "body"), &updated)
		if err == nil && (updated.Number != outcome.Number || !validPullRequest(updated, request, branch)) {
			return Outcome{}, fmt.Errorf("%w: GitHub pull request update identity mismatch", ErrUncertain)
		}
	}
	return outcome, nil
}

// Only the confirmed head and this run's own push are safe retry points.
func (g *GitHubPublisher) readContinuation(ctx context.Context, r PublishRequest) (PullRequest, error) {
	var pr PullRequest
	err := g.doJSON(ctx, http.MethodGet, g.pullEndpoint(r.Repository, r.PullNumber), nil, &pr)
	if err != nil || pr.Number != r.PullNumber || pr.State != "open" || pr.URL != fmt.Sprintf("https://github.com/%s/pull/%d", r.Repository, r.PullNumber) || pr.Head.Repo.FullName != r.Repository || pr.Head.Ref != r.Branch || pr.Base.Repo.FullName != r.Repository || pr.Base.Ref != r.BaseBranch || (pr.Head.SHA != r.PreviousCommit && pr.Head.SHA != r.Commit) {
		return PullRequest{}, errors.New("cannot confirm the original pull request and head")
	}
	return pr, nil
}

func (g *GitHubPublisher) updateContinuation(ctx context.Context, r PublishRequest) (Outcome, error) {
	var updated PullRequest
	endpoint := g.pullEndpoint(r.Repository, r.PullNumber)
	err := g.doJSON(ctx, http.MethodPatch, endpoint, r.updateText(r.PullNumber, "body"), &updated)
	g.forgetReview(r.Repository, r.PullNumber)
	if err != nil || updated.Number != r.PullNumber || updated.Head.Repo.FullName != r.Repository || !validPullRequest(updated, r, r.Branch) {
		return Outcome{}, fmt.Errorf("%w: update GitHub pull request", ErrUncertain)
	}
	return outcomeFor(updated, r, r.Branch), nil
}

func (g *GitHubPublisher) findJobPR(ctx context.Context, endpoint string, request PublishRequest) (Outcome, bool, error) {
	var match *PullRequest
	for page := 1; page <= 10; page++ {
		query := url.Values{"head": {strings.Split(request.Repository, "/")[0] + ":" + JobBranch(request.JobID)}, "state": {"all"}, "per_page": {"100"}, "page": {fmt.Sprint(page)}}
		var existing []PullRequest
		if err := g.doJSON(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil, &existing); err != nil {
			return Outcome{}, false, fmt.Errorf("reconcile GitHub pull request: %w", err)
		}
		for index := range existing {
			pr := &existing[index]
			if pr.Number <= 0 || pr.Head.Ref == "" || pr.Head.SHA == "" || pr.Base.Ref == "" || pr.Base.Repo.FullName == "" || pr.State == "" || pr.URL == "" {
				return Outcome{}, false, errors.New("incomplete GitHub pull request identity")
			}
			if pr.Head.Ref != JobBranch(request.JobID) {
				continue
			}
			if match != nil || !validPullRequest(*pr, request, JobBranch(request.JobID)) {
				return Outcome{}, false, errors.New("existing GitHub pull request is ambiguous or does not match job identity")
			}
			copy := *pr
			match = &copy
		}
		if len(existing) < 100 {
			break
		}
		if page == 10 {
			return Outcome{}, false, errors.New("GitHub pull request lookup exceeded its safe page bound")
		}
	}
	if match == nil {
		return Outcome{}, false, nil
	}
	return outcomeFor(*match, request, JobBranch(request.JobID)), true, nil
}

func validPullRequest(pr PullRequest, request PublishRequest, branch string) bool {
	marker := "<!-- factory-job:" + request.JobID + " -->"
	return pr.Number > 0 && pr.URL == fmt.Sprintf("https://github.com/%s/pull/%d", request.Repository, pr.Number) && pr.Head.Ref == branch && pr.Head.SHA == request.Commit && pr.Base.Ref == request.BaseBranch && pr.Base.Repo.FullName == request.Repository && pr.State == "open" && strings.Contains(pr.Body, marker)
}

func outcomeFor(pr PullRequest, request PublishRequest, branch string) Outcome {
	return Outcome{Provider: "github", Repository: request.Repository, Number: pr.Number, URL: pr.URL, Branch: branch, Commit: request.Commit, State: pr.State}
}

// CloneReview starts an absent ticket copy without exposing credentials to the workspace.
func (g *GitHubPublisher) CloneReview(ctx context.Context, repository, branch, directory string) error {
	if !ValidRepository(repository) || !IsJobBranch(branch) || g == nil || g.token == "" {
		return errors.New("invalid review source")
	}
	return GitCloneBranch(ctx, g.token, GitHubWebOrigin+"/"+repository+".git", branch, directory, false)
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

// callJSON is doJSON that also reports the HTTP status (0 when no response
// arrived) and, for a non-2xx response, GitHub's short "message" field.
func (g *GitHubPublisher) callJSON(ctx context.Context, method, endpoint string, body []byte, target any) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", errors.New("build GitHub request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, "", errors.New("GitHub request transport failed")
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status < 200 || status >= 300 {
		var failure struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&failure)
		return status, failure.Message, fmt.Errorf("GitHub API returned HTTP %d", status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || len(bytes.TrimSpace(data)) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return status, "", errors.New("GitHub API response was malformed")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return status, "", errors.New("GitHub API response was malformed")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return status, "", errors.New("GitHub API response was malformed")
	}
	return status, "", nil
}

var _ Publisher = (*GitHubPublisher)(nil)
