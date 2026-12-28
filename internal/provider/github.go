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
		Ref string `json:"ref"`
		SHA string `json:"sha"`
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
	outcome, found, err := g.findJobPR(ctx, endpoint, request)
	if err != nil {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	if !found {
		return Outcome{}, errors.New("provider reconciliation is unresolved")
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
	} else if found && request.numbered == nil {
		updatePayload, err := json.Marshal(map[string]string{"title": request.Title})
		if err != nil {
			return Outcome{}, fmt.Errorf("%w: encode GitHub pull request update", ErrUncertain)
		}
		var updated PullRequest
		updateEndpoint, err := url.JoinPath(g.apiURL, "repos", request.Repository, "pulls", fmt.Sprint(outcome.Number))
		if err != nil {
			return Outcome{}, fmt.Errorf("%w: invalid GitHub PR endpoint", ErrUncertain)
		}
		if err := g.doJSON(ctx, http.MethodPatch, updateEndpoint, updatePayload, &updated); err != nil {
			return Outcome{}, fmt.Errorf("%w: update GitHub pull request", ErrUncertain)
		}
		if !validPullRequest(updated, request, branch) {
			return Outcome{}, fmt.Errorf("%w: GitHub pull request update identity mismatch", ErrUncertain)
		}
		return outcomeFor(updated, request, branch), nil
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
	if request.numbered != nil {
		var updated PullRequest
		_ = g.doJSON(ctx, http.MethodPatch, endpoint+"/"+fmt.Sprint(outcome.Number), request.numberedUpdate(outcome.Number, "body"), &updated)
	}
	return outcome, nil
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
