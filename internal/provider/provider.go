package restprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrNotSent means publication stopped before starting Git's push process.
var ErrNotSent = errors.New("publication stopped before dispatch")

// ErrDescriptionRefused means the commit arrived but the service rejected the review edit.
var ErrDescriptionRefused = errors.New("provider refused the description update")

// ErrPushRefused means Git confirmed that it did not update the job branch.
var ErrPushRefused = errors.New("provider refused the push")

// ErrWorkflowPermission is a confirmed refusal, without the remote's diagnostic or file name.
var ErrWorkflowPermission = fmt.Errorf("%w: GitHub Workflows permission required", ErrPushRefused)

var ErrUncertain = errors.New("provider write outcome is uncertain")

var jobIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

type PublishRequest struct {
	JobID          string
	Repository     string
	Worktree       string
	Branch         string
	Commit         string
	Title          string
	Summary        string
	PullNumber     int
	PreviousCommit string
	reviewBase     string
	reviewHeader   string
	agentText      *Change
	BaseBranch     string
}

func (r PublishRequest) needsNumber() bool {
	return r.agentText != nil && (strings.Contains(r.agentText.AgentTitle, numberSlot) || strings.Contains(r.agentText.AgentBody, numberSlot))
}

// A retry without agent text keeps any edits a person made to the description.
func (r PublishRequest) updateText(number int, field string) []byte {
	if r.agentText == nil {
		payload, _ := json.Marshal(map[string]string{"title": r.Title})
		return payload
	}
	c := *r.agentText
	n := fmt.Sprint(number)
	title := strings.ReplaceAll(c.AgentTitle, numberSlot, n)
	c.AgentBody = strings.ReplaceAll(c.AgentBody, numberSlot, n)
	payload, _ := json.Marshal(map[string]string{"title": title, field: c.Summary() + "\n\n" + jobMarker(r.JobID)})
	return payload
}

type Outcome struct {
	Provider   string `json:"provider"`
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	URL        string `json:"url"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	State      string `json:"state"`
}

type Publisher interface {
	Publish(context.Context, PublishRequest) (Outcome, error)
	Ping(context.Context) error
}

type Reconciler interface {
	Reconcile(context.Context, PublishRequest) (Outcome, error)
}

// ErrPublicationAbsent means a complete read found no matching request.
var ErrPublicationAbsent = errors.New("provider reconciliation is unresolved")

func ValidRepository(value string) bool {
	return repositoryPattern.MatchString(value) && !strings.Contains(value, "..")
}

func JobBranch(jobID string) string { return "factory/job/" + jobID }
func JobIDValid(jobID string) bool  { return jobIDPattern.MatchString(jobID) }

func validateRequest(request PublishRequest) error {
	if request.PullNumber != 0 || request.PreviousCommit != "" {
		if request.PullNumber < 1 || !IsJobBranch(request.Branch) || !isGitObjectID(request.PreviousCommit) || !isGitObjectID(request.Commit) {
			return errors.New("invalid pull request continuation")
		}
		request.Branch = ""
	}
	return validateRequestFor(request, ValidRepository(request.Repository))
}

// validateRequestFor checks every request field except the repository, whose
// format depends on the provider and is reported by repositoryValid.
func validateRequestFor(request PublishRequest, repositoryValid bool) error {
	if !JobIDValid(request.JobID) || !repositoryValid || !filepath.IsAbs(request.Worktree) || request.Commit == "" || len(request.Commit) > 64 || !validBranchName(request.BaseBranch) || strings.TrimSpace(request.Title) == "" || len(request.Title) > 256 || len(request.Summary) > maxSummaryBytes {
		return errors.New("invalid provider publish request")
	}
	if request.Branch != "" && request.Branch != JobBranch(request.JobID) {
		return errors.New("provider branch does not match job identity")
	}
	return nil
}

func validBranchName(value string) bool {
	return branchPattern.MatchString(value) && !strings.Contains(value, "..") && !strings.Contains(value, "//") && !strings.HasSuffix(value, "/")
}

func validateProviderURL(raw string) error {
	if raw == GitHubAPIOrigin {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("GitHub API URL must be a clean origin")
	}
	if parsed.Scheme == "https" && parsed.Host != "api.github.com" {
		return errors.New("GitHub API URL host must be api.github.com")
	}
	if parsed.Scheme == "http" && parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost" {
		return errors.New("GitHub API URL must use HTTPS except for loopback tests")
	}
	return nil
}
