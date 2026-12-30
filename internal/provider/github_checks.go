package restprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Only an explicit permission error opts out. Rate limits and ambiguous
// refusals must not make a red change look ready.
type MissingCheckPermission string

func (p MissingCheckPermission) Error() string { return string(p) + ": read" }

var errCheckResponse = errors.New("incomplete GitHub checks response")

func (g *GitHubPublisher) checkJSON(ctx context.Context, endpoint, permission string, dst any) error {
	status, message, err := g.callJSON(ctx, http.MethodGet, endpoint, nil, dst)
	if status == http.StatusForbidden && !errors.Is(err, errGitHubThrottle) && strings.Contains(strings.ToLower(message), "resource not accessible") {
		return MissingCheckPermission(permission)
	}
	return err
}

type requiredContext struct {
	Context       string
	AppID         int64 `json:"app_id"`
	IntegrationID int64 `json:"integration_id"`
}

// Get a branch includes classic protection without requiring Administration.
// Active repository and organization rulesets can add further requirements.
func (g *GitHubPublisher) requiredChecks(ctx context.Context, root, base string) (map[string]int64, error) {
	var branch struct {
		Protected  *bool
		Protection struct {
			Required struct {
				Contexts []string
				Checks   []requiredContext
			} `json:"required_status_checks"`
		}
	}
	path := url.PathEscape(base)
	if err := g.checkJSON(ctx, root+"/branches/"+path, "Contents", &branch); err != nil {
		return nil, err
	}
	if branch.Protected == nil {
		return nil, errCheckResponse
	}
	required := map[string]int64{}
	for _, name := range branch.Protection.Required.Contexts {
		required[name] = 0
	}
	for _, c := range branch.Protection.Required.Checks {
		required[c.Context] = c.AppID
	}
	if *branch.Protected {
		var rules []struct {
			Type       string
			Parameters struct {
				Checks []requiredContext `json:"required_status_checks"`
			}
		}
		if err := g.checkJSON(ctx, root+"/rules/branches/"+path, "Metadata", &rules); err != nil {
			return nil, err
		}
		for _, rule := range rules {
			if rule.Type == "required_status_checks" {
				if rule.Parameters.Checks == nil {
					return nil, errCheckResponse
				}
				for _, c := range rule.Parameters.Checks {
					if c.IntegrationID > 0 || required[c.Context] == 0 {
						required[c.Context] = c.IntegrationID
					}
				}
			}
		}
	}
	return required, nil
}

// GitHub does not say which app wrote a commit status, so its name decides.
const anyApp = -1

type checkResults struct {
	required map[string]int64
	seen     map[string]bool
	result   restjobs.GitHubChecks
	link     string
}

func (r *checkResults) record(name string, app int64, state, link string) {
	source, required := r.required[name]
	required = required && (source <= 0 || app == anyApp || source == app)
	if required {
		r.seen[name] = true
	}
	switch state {
	case "success", "skipped", "neutral":
		return
	case "pending":
		if required && r.result.State != "failed" {
			r.result.State = "waiting"
		}
	default:
		if required {
			r.result.State = "failed"
		}
		if !strings.HasPrefix(link, "https://github.com/") {
			link = r.link
		}
		r.result.Failed = append(r.result.Failed, restjobs.GitHubFailure{Name: name, URL: link, Required: required})
	}
}

func (g *GitHubPublisher) GitHubChecks(ctx context.Context, repo string, number int, branch, sha string) (*restjobs.GitHubChecks, error) {
	if !g.MergeReady() || !ValidRepository(repo) || number < 1 || !ValidHeadSHA(sha) {
		return nil, errCheckResponse
	}
	readHead := func() (PullRequest, error) {
		var pr PullRequest
		err := g.checkJSON(ctx, g.pullEndpoint(repo, number), "Pull requests", &pr)
		if err == nil && (pr.Number != number || pr.Head.Ref != branch || pr.Head.Repo.FullName != repo || pr.Base.Repo.FullName != repo || pr.Base.Ref == "" || !ValidHeadSHA(pr.Head.SHA)) {
			err = errCheckResponse
		}
		return pr, err
	}
	pr, err := readHead()
	if err != nil {
		return nil, err
	}
	if pr.Head.SHA != sha {
		return &restjobs.GitHubChecks{State: "stale"}, nil
	}
	root := g.apiURL + "/repos/" + repo
	required, err := g.requiredChecks(ctx, root, pr.Base.Ref)
	if err != nil {
		return nil, err
	}
	if len(required) == 0 {
		return nil, nil
	}
	r := checkResults{required: required, seen: map[string]bool{}, link: "https://github.com/" + repo + "/commit/" + sha + "/checks"}
	r.result.State = "passed"
	commit := root + "/commits/" + sha
	for page := 1; ; page++ {
		var list struct {
			Runs []struct {
				Name, Status, Conclusion string
				Head                     string `json:"head_sha"`
				Link                     string `json:"html_url"`
				App                      struct{ ID int64 }
			} `json:"check_runs"`
			Total int `json:"total_count"`
		}
		if err := g.checkJSON(ctx, fmt.Sprintf("%s/check-runs?filter=latest&per_page=50&page=%d", commit, page), "Checks", &list); err != nil {
			return nil, err
		}
		if list.Runs == nil {
			return nil, errCheckResponse
		}
		for _, run := range list.Runs {
			if run.Head != sha || run.Name == "" || run.Status == "" {
				return nil, errCheckResponse
			}
			state := "pending"
			if run.Status == "completed" {
				state = run.Conclusion
				if state == "" {
					return nil, errCheckResponse
				}
			}
			r.record(run.Name, run.App.ID, state, run.Link)
		}
		if page*50 >= list.Total {
			break
		}
		if len(list.Runs) != 50 {
			return nil, errCheckResponse
		}
	}
	// Combined status returns the latest value of each legacy status context.
	for page := 1; ; page++ {
		var list struct {
			SHA      string
			Statuses []struct {
				Context, State string
				URL            string `json:"target_url"`
			}
			Total int `json:"total_count"`
		}
		if err := g.checkJSON(ctx, fmt.Sprintf("%s/status?per_page=100&page=%d", commit, page), "Commit statuses", &list); err != nil {
			return nil, err
		}
		if list.SHA != sha || list.Statuses == nil {
			return nil, errCheckResponse
		}
		for _, status := range list.Statuses {
			if status.Context == "" || status.State == "" {
				return nil, errCheckResponse
			}
			r.record(status.Context, anyApp, status.State, status.URL)
		}
		if page*100 >= list.Total {
			break
		}
		if len(list.Statuses) != 100 {
			return nil, errCheckResponse
		}
	}
	if len(r.seen) < len(required) && r.result.State != "failed" {
		r.result.State = "waiting"
	}
	if r.result.State != "waiting" {
		latest, err := readHead()
		if err != nil {
			return nil, err
		}
		if latest.Head.SHA != sha {
			return &restjobs.GitHubChecks{State: "stale"}, nil
		}
		if latest.Base.Ref != pr.Base.Ref {
			return nil, errCheckResponse
		}
	}
	return &r.result, nil
}
