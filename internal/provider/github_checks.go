package restprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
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

func (r *checkResults) record(name string, app int64, state, link string, log int64) {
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
	case "cancelled":
		// Somebody or a newer run stopped it, so it says nothing about the code. Wait for a rerun.
		if required {
			if r.result.State != "failed" {
				r.result.State = "waiting"
			}
			r.list(name, link, restjobs.GitHubFailure{Required: true, Result: state})
		}
	default:
		if required {
			r.result.State = "failed"
		}
		failure := restjobs.GitHubFailure{Required: required, LogID: log}
		if state == "action_required" {
			failure.Result = state
		}
		r.list(name, link, failure)
	}
}

// checkLink accepts a plain address on GitHub. A commit status can carry any text as its address.
func checkLink(link string) bool {
	if len(link) > 2048 || strings.ContainsFunc(link, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune("\"'`\\<>", r) }) {
		return false
	}
	to, err := url.Parse(link)
	return err == nil && to.Scheme == "https" && to.Host == "github.com" && to.User == nil && strings.HasPrefix(to.Path, "/")
}

// rank puts first what decides about a correction: a person's approval forbids it, a failure needs it.
func rank(f restjobs.GitHubFailure) int {
	switch {
	case f.NeedsPerson():
		return 0
	case f.Blocking():
		return 1
	case f.Required:
		return 2
	}
	return 3
}

// Keep the list short enough for a ticket. What is cut off ranks last, so it never changes the decision.
func (r *checkResults) list(name, link string, failure restjobs.GitHubFailure) {
	if !checkLink(link) {
		link = r.link
	}
	if runes := []rune(name); len(runes) > 200 {
		name = string(runes[:199]) + "…"
	}
	failure.Name, failure.URL = name, link
	failed := r.result.Failed
	at := 0
	for at < len(failed) && rank(failed[at]) <= rank(failure) {
		at++
	}
	failed = slices.Insert(failed, at, failure)
	r.result.Failed = failed[:min(len(failed), 20)]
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
				ID                       int64
				App                      struct {
					ID   int64
					Slug string
				}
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
			// A check of GitHub Actions has the number of its job. Other apps keep their logs elsewhere.
			var log int64
			if run.App.Slug == "github-actions" {
				log = run.ID
			}
			r.record(run.Name, run.App.ID, state, run.Link, log)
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
			r.record(status.Context, anyApp, status.State, status.URL, 0)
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
	// A wait looks again in a minute, so the first answer is fresh enough for it.
	latest := pr
	if r.result.State != "waiting" {
		if latest, err = readHead(); err != nil {
			return nil, err
		}
		if latest.Head.SHA != sha {
			return &restjobs.GitHubChecks{State: "stale"}, nil
		}
		if latest.Base.Ref != pr.Base.Ref {
			return nil, errCheckResponse
		}
	}
	// Checks can stay unfinished for ever on a closed pull request, so a person decides, whatever they say.
	// Deleting the branch closes it too. A green one that was merged goes on to its review, which completes it.
	if latest.State == "closed" && !(latest.Merged && r.result.State == "passed") {
		r.result.State, r.result.Reason = "failed", "closed"
	}
	return &r.result, nil
}
