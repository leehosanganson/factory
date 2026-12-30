package poller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

var ErrIssueUnavailable = errors.New("GitHub issue is unavailable")

func (g *GitHub) OpenIssues(ctx context.Context, repository string, page int) ([]restjobs.GitHubIssue, bool, error) {
	if !validSourceRepository(repository) || page < 1 {
		return nil, false, errors.New("invalid issue query")
	}
	const size = 20
	data, err := g.do(ctx, http.MethodGet, "/repos/"+repository+"/issues", url.Values{"state": {"open"}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(size)}})
	if err != nil {
		return nil, false, err
	}
	var entries []githubIssue
	if json.Unmarshal(data, &entries) != nil || entries == nil {
		return nil, false, errors.New("invalid GitHub response")
	}
	issues := make([]restjobs.GitHubIssue, 0, len(entries))
	for _, entry := range entries {
		if hasPullRequest(entry.PullRequest) {
			continue
		}
		report, _, err := entry.report(repository)
		if err != nil {
			return nil, false, err
		}
		if report.State == "open" {
			issues = append(issues, report)
		}
	}
	return issues, len(entries) == size, nil
}

func (g *GitHub) ReadReport(ctx context.Context, repository string, number int) (restjobs.GitHubIssue, string, error) {
	if !validSourceRepository(repository) || number < 1 {
		return restjobs.GitHubIssue{}, "", ErrIssueUnavailable
	}
	data, err := g.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d", repository, number), nil)
	if err != nil {
		return restjobs.GitHubIssue{}, "", err
	}
	var entry githubIssue
	if json.Unmarshal(data, &entry) != nil {
		return restjobs.GitHubIssue{}, "", errors.New("invalid GitHub response")
	}
	if entry.Number != number || hasPullRequest(entry.PullRequest) {
		return restjobs.GitHubIssue{}, "", ErrIssueUnavailable
	}
	return entry.report(repository)
}
func (entry githubIssue) report(repository string) (restjobs.GitHubIssue, string, error) {
	s, err := entry.snapshot(repository, false)
	if err != nil {
		return restjobs.GitHubIssue{}, "", err
	}
	// The validated URL has GitHub's spelling, even for older connections.
	name := strings.TrimSuffix(strings.TrimPrefix(s.URL, "https://github.com/"), "/issues/"+strconv.Itoa(s.Number))
	report := restjobs.GitHubIssue{Repository: name, ID: entry.ID, Number: s.Number, Title: s.Title, Body: s.Body, URL: s.URL, State: s.State, Version: s.Version}
	for _, label := range entry.Labels {
		report.Labels = append(report.Labels, label.Name)
	}
	return report, IssueTask(s), nil
}
