package restprovider

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const maxGitLabResponseBytes = 1 << 20

// GitLabConfig is a GitLab server Factory publishes merge requests to.
type GitLabConfig struct {
	// BaseURL is the server's HTTPS origin, such as https://gitlab.com.
	BaseURL string
	Token   string
	// RootCAs is the trust pool for API calls; nil uses the system roots.
	RootCAs *x509.CertPool
	// CAFile is the CA bundle git uses for pushes; empty uses the system roots.
	CAFile  string
	Timeout time.Duration
}

// GitLabPublisher pushes the job branch and creates or updates one merge
// request for it. The token is sent only in the PRIVATE-TOKEN header and to git
// through its credential helper.
type GitLabPublisher struct {
	reviews reviewCache
	baseURL string
	host    string
	token   string
	client  *http.Client
	push    func(ctx context.Context, token, repository, worktree, branch, commit string) (string, error)
}

type gitLabMergeRequest struct {
	IID             int    `json:"iid"`
	ProjectID       int64  `json:"project_id"`
	State           string `json:"state"`
	Description     string `json:"description"`
	WebURL          string `json:"web_url"`
	SourceBranch    string `json:"source_branch"`
	TargetBranch    string `json:"target_branch"`
	SHA             string `json:"sha"`
	SourceProjectID int64  `json:"source_project_id"`
	TargetProjectID int64  `json:"target_project_id"`
}

// NewGitLabPublisher returns a publisher for config. API calls trust the
// system roots plus RootCAs and never follow redirects.
func NewGitLabPublisher(config GitLabConfig) (*GitLabPublisher, error) {
	if _, err := gitLabHost(config.BaseURL); err != nil || config.Token == "" {
		return nil, errors.New("GitLab provider is not configured")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: config.RootCAs}
	remote := GitLabRemote{BaseURL: config.BaseURL, CAFile: config.CAFile}
	push := func(ctx context.Context, token, repository, worktree, branch, commit string) (string, error) {
		return pushGitLabBranch(ctx, remote, token, repository, worktree, branch, commit)
	}
	return newGitLabPublisher(config.BaseURL, config.Token, &http.Client{Timeout: config.Timeout, Transport: transport}, push), nil
}

func newGitLabPublisher(baseURL, token string, client *http.Client, push func(context.Context, string, string, string, string, string) (string, error)) *GitLabPublisher {
	if client == nil {
		client = http.DefaultClient
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	host, _ := gitLabHost(baseURL)
	return &GitLabPublisher{baseURL: baseURL, host: host, token: token, client: &clientCopy, push: push}
}

type gitLabReviewUser struct {
	Username string `json:"username"`
}

// Review reads only the published project on this server, never a
// fork or the address in a link. GitLab approval stays on GitLab.
func (g *GitLabPublisher) Review(ctx context.Context, repository string, number int, link, run string) *PullRequestReview {
	return g.review(ctx, repository, number, link, run, false)
}

func (g *GitLabPublisher) ReviewFresh(ctx context.Context, repository string, number int, link, run string) *PullRequestReview {
	return g.review(ctx, repository, number, link, run, true)
}

func (g *GitLabPublisher) review(ctx context.Context, repository string, number int, link, run string, fresh bool) *PullRequestReview {
	if !g.configured() || !restjobs.ValidGitLabProjectPath(repository) || number < 1 || link != g.baseURL+"/"+repository+"/-/merge_requests/"+fmt.Sprint(number) {
		return nil
	}
	endpoint := g.projectEndpoint(repository, "merge_requests", fmt.Sprint(number))
	return g.reviews.lookup(ctx, endpoint, run, fresh, func(ctx context.Context, endpoint string) *PullRequestReview {
		var mr struct {
			gitLabMergeRequest
			MergeUser gitLabReviewUser `json:"merge_user"`
			MergedBy  gitLabReviewUser `json:"merged_by"`
			MergedAt  *time.Time       `json:"merged_at"`
		}
		if g.doJSON(ctx, http.MethodGet, endpoint, nil, &mr) != nil || mr.IID != number || mr.WebURL != link || mr.ProjectID <= 0 || mr.ProjectID != mr.TargetProjectID || mr.SourceProjectID != mr.ProjectID {
			return nil
		}
		review := &PullRequestReview{Base: mr.TargetBranch, number: mr.IID, project: repository, sourceProject: repository, branch: mr.SourceBranch}
		if ValidHeadSHA(mr.SHA) {
			review.Head = mr.SHA
		}
		switch mr.State {
		case "opened":
			review.State = "waiting"
		case "closed":
			review.State = "closed"
		case "merged":
			review.State = "merged"
			review.At = mr.MergedAt
			review.By = mr.MergeUser.Username
			if review.By == "" {
				review.By = mr.MergedBy.Username
			}
		default:
			return nil
		}
		return review
	})
}

func (g *GitLabPublisher) MergeRequestHead(ctx context.Context, repository string, number int, link, run string) string {
	review := g.Review(ctx, repository, number, link, run)
	if review == nil || review.State != "waiting" {
		return ""
	}
	return review.Head
}

func (g *GitLabPublisher) configured() bool {
	return g != nil && g.client != nil && g.token != "" && g.host != ""
}

func validateGitLabRequest(request PublishRequest) error {
	return validateRequestFor(request, restjobs.ValidGitLabProjectPath(request.Repository))
}

func (g *GitLabPublisher) Publish(ctx context.Context, request PublishRequest) (Outcome, error) {
	if ctx == nil || ctx.Err() != nil {
		return Outcome{}, ErrNotSent
	}
	if err := validateGitLabRequest(request); err != nil {
		return Outcome{}, errors.Join(ErrNotSent, err)
	}
	if !g.configured() || g.push == nil {
		return Outcome{}, ErrNotSent
	}
	branch := JobBranch(request.JobID)
	previous, err := g.push(ctx, g.token, request.Repository, request.Worktree, branch, request.Commit)
	if err != nil {
		if errors.Is(err, ErrNotSent) {
			return Outcome{}, ErrNotSent
		}
		if errors.Is(err, ErrPushRefused) {
			return Outcome{}, ErrPushRefused
		}
		return Outcome{}, fmt.Errorf("%w: push job branch", ErrUncertain)
	}
	// Until the request is confirmed, a failure after the push is uncertain.
	var existing gitLabMergeRequest
	var found bool
	request.PreviousCommit = previous
	var pinned int
	err = confirmPush(ctx, time.Now().Add(confirmWindow), func(ctx context.Context) error {
		var lookupErr error
		existing, found, lookupErr = g.findJobMergeRequest(ctx, request)
		// Once seen, a disappearing or replaced request is not a reason to create another.
		if pinned != 0 && existing.IID != pinned {
			return ErrUncertain
		}
		pinned = existing.IID
		return lookupErr
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("%w: find GitLab merge request", ErrUncertain)
	}
	result := existing
	if !found {
		payload, _ := json.Marshal(map[string]string{
			"source_branch": branch,
			"target_branch": request.BaseBranch,
			"title":         request.Title,
			"description":   request.Summary + "\n\n" + jobMarker(request.JobID),
		})
		if err := g.doJSON(ctx, http.MethodPost, g.projectEndpoint(request.Repository, "merge_requests"), payload, &result); err != nil {
			return Outcome{}, fmt.Errorf("%w: create GitLab merge request", ErrUncertain)
		}
	}
	if !g.validMergeRequest(result, request) {
		return Outcome{}, fmt.Errorf("%w: GitLab merge request identity mismatch", ErrUncertain)
	}
	if found || request.needsNumber() {
		var updated gitLabMergeRequest
		err := g.doJSON(ctx, http.MethodPut, g.projectEndpoint(request.Repository, "merge_requests", fmt.Sprint(result.IID)), request.updateText(result.IID, "description"), &updated)
		if errors.Is(err, ErrDescriptionRefused) {
			return Outcome{}, err
		}
		if err != nil || updated.IID != result.IID || !g.validMergeRequest(updated, request) {
			return Outcome{}, fmt.Errorf("%w: GitLab merge request update identity mismatch", ErrUncertain)
		}
	}
	return g.outcomeFor(result, request), nil
}

// Reconcile looks up the job's merge request without writing anything.
func (g *GitLabPublisher) Reconcile(ctx context.Context, request PublishRequest) (Outcome, error) {
	if ctx == nil || ctx.Err() != nil || validateGitLabRequest(request) != nil || !g.configured() {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	match, found, err := g.findJobMergeRequest(ctx, request)
	if err != nil {
		return Outcome{}, errors.New("provider reconciliation is unavailable")
	}
	if !found {
		return Outcome{}, ErrPublicationAbsent
	}
	return g.outcomeFor(match, request), nil
}

// Ping checks that the token is accepted by reading its user.
func (g *GitLabPublisher) Ping(ctx context.Context) error {
	if ctx == nil || ctx.Err() != nil || !g.configured() {
		return errors.New("GitLab provider is not configured")
	}
	var user struct {
		Username string `json:"username"`
	}
	if err := g.doJSON(ctx, http.MethodGet, g.baseURL+"/api/v4/user", nil, &user); err != nil {
		return err
	}
	if strings.TrimSpace(user.Username) == "" {
		return errors.New("GitLab provider identity response is incomplete")
	}
	return nil
}

func (g *GitLabPublisher) findJobMergeRequest(ctx context.Context, request PublishRequest) (gitLabMergeRequest, bool, error) {
	branch := JobBranch(request.JobID)
	var match *gitLabMergeRequest
	for page := 1; page <= 10; page++ {
		query := url.Values{"source_branch": {branch}, "state": {"all"}, "per_page": {"100"}, "page": {fmt.Sprint(page)}}
		var listed []gitLabMergeRequest
		if err := g.doJSON(ctx, http.MethodGet, g.projectEndpoint(request.Repository, "merge_requests")+"?"+query.Encode(), nil, &listed); err != nil {
			return gitLabMergeRequest{}, false, err
		}
		for index := range listed {
			mr := listed[index]
			if mr.IID <= 0 || strings.TrimSpace(mr.SourceBranch) == "" {
				return gitLabMergeRequest{}, false, errors.New("GitLab merge request lookup is incomplete")
			}
			if mr.SourceBranch != branch {
				continue
			}
			expected := request
			if isGitObjectID(request.PreviousCommit) && mr.SHA == request.PreviousCommit {
				expected.Commit = request.PreviousCommit
			}
			if match != nil || !g.validMergeRequest(mr, expected) {
				return gitLabMergeRequest{}, false, errors.New("existing GitLab merge request is ambiguous or does not match job identity")
			}
			match = &mr
		}
		if len(listed) < 100 {
			break
		}
		if page == 10 {
			return gitLabMergeRequest{}, false, errors.New("GitLab merge request lookup exceeded its safe page bound")
		}
	}
	if match == nil {
		return gitLabMergeRequest{}, false, nil
	}
	if match.SHA != request.Commit {
		return *match, false, errPreviousHead
	}
	return *match, true, nil
}

// validMergeRequest accepts only an open merge request from the job branch to
// the base branch in the same project (not a fork), at the job's commit,
// carrying the job marker, whose web address is on the configured server.
func (g *GitLabPublisher) validMergeRequest(mr gitLabMergeRequest, request PublishRequest) bool {
	webURL := g.baseURL + "/" + request.Repository + "/-/merge_requests/" + fmt.Sprint(mr.IID)
	return mr.IID > 0 && mr.State == "opened" && mr.SourceBranch == JobBranch(request.JobID) && mr.TargetBranch == request.BaseBranch && mr.SHA == request.Commit &&
		mr.SourceProjectID > 0 && mr.SourceProjectID == mr.TargetProjectID && mr.ProjectID == mr.TargetProjectID &&
		strings.Contains(mr.Description, jobMarker(request.JobID)) && mr.WebURL == webURL &&
		restjobs.ProviderOutcomeURLMatches(restjobs.ProviderGitLab, request.Repository, mr.IID, mr.WebURL)
}

func (g *GitLabPublisher) outcomeFor(mr gitLabMergeRequest, request PublishRequest) Outcome {
	return Outcome{Provider: restjobs.ProviderGitLab, Repository: request.Repository, Number: mr.IID, URL: mr.WebURL, Branch: JobBranch(request.JobID), Commit: request.Commit, State: "open"}
}

func jobMarker(jobID string) string { return "<!-- factory-job:" + jobID + " -->" }

// projectEndpoint names a project by its URL-encoded full path, as GitLab
// requires, so a nested path stays one segment (group%2Fsub%2Fproject).
func (g *GitLabPublisher) projectEndpoint(repository string, parts ...string) string {
	suffix := ""
	if len(parts) > 0 {
		suffix = "/" + strings.Join(parts, "/")
	}
	endpoint := url.URL{Scheme: "https", Host: g.host, Path: "/api/v4/projects/" + repository + suffix, RawPath: "/api/v4/projects/" + url.PathEscape(repository) + suffix}
	return endpoint.String()
}

// doJSON sends one request and decodes exactly one bounded JSON value. Errors
// never include the token, the response body, or the request URL.
func (g *GitLabPublisher) doJSON(ctx context.Context, method, endpoint string, body []byte, target any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("build GitLab request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("PRIVATE-TOKEN", g.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return errors.New("GitLab request transport failed")
	}
	defer resp.Body.Close()
	observeReviewLimit(ctx, resp)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if method == http.MethodPut {
			return descriptionError(resp.StatusCode, nil)
		}
		return fmt.Errorf("GitLab API returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxGitLabResponseBytes+1))
	if err != nil || len(data) > maxGitLabResponseBytes {
		return errors.New("GitLab API response was malformed")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errors.New("GitLab API response was malformed")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return errors.New("GitLab API response was malformed")
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("GitLab API response was malformed")
	}
	return nil
}

var (
	_ Publisher  = (*GitLabPublisher)(nil)
	_ Reconciler = (*GitLabPublisher)(nil)
)
