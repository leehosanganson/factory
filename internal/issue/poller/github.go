package poller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	issuepkg "github.com/leehosanganson/factory/internal/issue"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

const (
	githubRequestTimeout = 20 * time.Second
	githubResponseLimit  = 2 << 20
)

type GitHub struct {
	token  string
	origin string
	client *http.Client
}

// NewGitHub reads issues from the provider's fixed GitHub REST API origin.
func NewGitHub(token string) (*GitHub, error) {
	return NewGitHubAt(restprovider.GitHubAPIOrigin, token)
}

// NewGitHubAt reads issues from origin, the connected GitHub API base the Controller already uses for its other calls.
func NewGitHubAt(origin, token string) (*GitHub, error) {
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\r\n\x00") {
		return nil, errors.New("GitHub issue-poller token is invalid")
	}
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" {
		return nil, errors.New("GitHub API origin is invalid")
	}
	client := &http.Client{Timeout: githubRequestTimeout, CheckRedirect: refuseRedirect}
	return newGitHub(token, origin, client), nil
}

func newGitHub(token, origin string, client *http.Client) *GitHub {
	return &GitHub{token: token, origin: origin, client: client}
}

// refuseRedirect keeps the bearer token on the configured origin.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (g *GitHub) Candidates(ctx context.Context, repository, label string, limit, page int) (CandidatePage, error) {
	if !validSourceRepository(repository) || !labelPattern.MatchString(label) || limit < 1 || limit > maxCandidates || page < 1 {
		return CandidatePage{}, errors.New("invalid GitHub candidate query")
	}
	query := url.Values{"state": {"open"}, "labels": {label}, "per_page": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}}
	data, err := g.do(ctx, http.MethodGet, "/repos/"+repository+"/issues", query)
	if err != nil {
		return CandidatePage{}, providerError("GitHub candidate query failed", err)
	}
	var entries []githubIssue
	if json.Unmarshal(data, &entries) != nil {
		return CandidatePage{}, errors.New("GitHub candidate response is invalid")
	}
	result := make([]issuepkg.IssueSnapshot, 0, len(entries))
	for _, entry := range entries {
		if hasPullRequest(entry.PullRequest) || !hasGitHubLabel(entry.Labels, label) {
			continue
		}
		snapshot, err := entry.snapshot(repository, true)
		if err != nil {
			return CandidatePage{}, errors.New("GitHub candidate identity is invalid")
		}
		result = append(result, snapshot)
	}
	return CandidatePage{Issues: result, HasNext: len(entries) == limit}, nil
}

func (g *GitHub) GetIssue(ctx context.Context, repository string, number int) (issuepkg.IssueSnapshot, []string, bool, error) {
	if !validSourceRepository(repository) || number < 1 {
		return issuepkg.IssueSnapshot{}, nil, false, errors.New("invalid GitHub issue identity")
	}
	data, err := g.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d", repository, number), nil)
	if err != nil {
		return issuepkg.IssueSnapshot{}, nil, false, providerError("GitHub issue re-fetch failed", err)
	}
	var entry githubIssue
	if json.Unmarshal(data, &entry) != nil {
		return issuepkg.IssueSnapshot{}, nil, false, errors.New("GitHub issue response is invalid")
	}
	if hasPullRequest(entry.PullRequest) {
		return issuepkg.IssueSnapshot{}, nil, true, nil
	}
	snapshot, err := entry.snapshot(repository, true)
	if err != nil {
		return issuepkg.IssueSnapshot{}, nil, false, err
	}
	labels := make([]string, 0, len(entry.Labels))
	for _, item := range entry.Labels {
		labels = append(labels, item.Name)
	}
	return snapshot, labels, false, nil
}

func (g *GitHub) RemoveLabel(ctx context.Context, repository string, number int, label string) error {
	if !validSourceRepository(repository) || number < 1 || !labelPattern.MatchString(label) {
		return errors.New("invalid GitHub label removal request")
	}
	endpoint := fmt.Sprintf("/repos/%s/issues/%d/labels/%s", repository, number, urlPathEscape(label))
	if _, err := g.do(ctx, http.MethodDelete, endpoint, nil); err != nil {
		return errors.New("GitHub trigger-label removal failed")
	}
	return nil
}

// do sends one authenticated request to the configured GitHub API origin and returns a bounded body on success.
func (g *GitHub) do(ctx context.Context, method, endpoint string, query url.Values) ([]byte, error) {
	target := g.origin + endpoint
	if query != nil {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, errors.New("build GitHub request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, errors.New("GitHub request transport failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, githubResponseLimit+1))
	if err != nil {
		return nil, errors.New("GitHub response could not be read")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, githubStatusError(resp)
	}
	if len(data) > githubResponseLimit {
		return nil, errors.New("GitHub response too large")
	}
	return data, nil
}

type rateLimit struct {
	error
	until time.Time
}

func (e rateLimit) Unwrap() error { return e.error }

// RetryAt respects both the secondary delay and the primary reset time.
func RetryAt(err error, now time.Time) time.Time {
	var limit rateLimit
	if errors.As(err, &limit) && limit.until.After(now) {
		return limit.until
	}
	return now.Add(5 * time.Minute)
}
func githubRateLimit(headers http.Header) error {
	var until time.Time
	retry := headers.Get("Retry-After")
	if seconds, err := strconv.ParseInt(retry, 10, 32); err == nil && seconds > 0 {
		until = time.Now().Add(time.Duration(seconds) * time.Second)
	} else {
		until, _ = http.ParseTime(retry)
	}
	if reset, err := strconv.ParseInt(headers.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(reset, 0).After(until) {
		until = time.Unix(reset, 0)
	}
	return rateLimit{ErrGitHubRateLimited, until}
}

// githubStatusError keeps only the permission and rate-limit classes. A rate-limited 403 is not a permission failure.
func githubStatusError(resp *http.Response) error {
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusMovedPermanently:
		return ErrIssueUnavailable
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrGitHubUnauthorized
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusForbidden && (resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0"):
		return githubRateLimit(resp.Header)
	case resp.StatusCode == http.StatusForbidden:
		return ErrIssuesForbidden
	default:
		return fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}
}

func hasPullRequest(value json.RawMessage) bool {
	return len(value) != 0 && !bytes.Equal(bytes.TrimSpace(value), []byte("null"))
}

type githubIssue struct {
	ID          int64           `json:"id"`
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	State       string          `json:"state"`
	URL         string          `json:"html_url"`
	UpdatedAt   time.Time       `json:"updated_at"`
	PullRequest json.RawMessage `json:"pull_request"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (entry githubIssue) snapshot(repository string, includeTime bool) (issuepkg.IssueSnapshot, error) {
	if entry.ID <= 0 || entry.Number <= 0 || entry.Title == "" || entry.UpdatedAt.IsZero() || (entry.State != "open" && entry.State != "closed") {
		return issuepkg.IssueSnapshot{}, errors.New("GitHub issue identity or state is invalid")
	}
	if !validIssueURL(entry.URL, repository, entry.Number) {
		return issuepkg.IssueSnapshot{}, errors.New("GitHub issue URL is invalid")
	}
	snapshot := issuepkg.IssueSnapshot{Repository: repository, Number: entry.Number, Title: entry.Title, Body: entry.Body, State: entry.State, URL: entry.URL}
	// The automatic poller tracks updates. A comment alone must not invalidate a manual review.
	if includeTime {
		snapshot.UpdatedAt = entry.UpdatedAt.UTC()
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return issuepkg.IssueSnapshot{}, errors.New("fingerprint GitHub issue")
	}
	hash := sha256.Sum256(encoded)
	snapshot.Version = hex.EncodeToString(hash[:])
	return snapshot, nil
}

func hasGitHubLabel(labels []struct {
	Name string `json:"name"`
}, expected string) bool {
	for _, label := range labels {
		if label.Name == expected {
			return true
		}
	}
	return false
}

func validSourceRepository(repository string) bool {
	parts := strings.Split(repository, "/")
	return len(parts) == 2 && repoPattern.MatchString(repository) && parts[1] != "." && parts[1] != ".."
}

func validIssueURL(value, repository string, number int) bool {
	path, ok := strings.CutPrefix(value, "https://github.com/")
	name, issue := strings.CutSuffix(path, "/issues/"+strconv.Itoa(number))
	return ok && issue && validSourceRepository(name) && strings.EqualFold(name, repository)
}

func urlPathEscape(value string) string {
	return strings.ReplaceAll(url.PathEscape(value), "+", "%20")
}
