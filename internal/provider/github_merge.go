package restprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Merge refusals. Callers match them with errors.Is to explain why GitHub did
// not merge; the wrapped text adds at most GitHub's short message.
var (
	ErrMergeChecksPending    = errors.New("required checks have not finished")
	ErrMergeChecksFailed     = errors.New("required checks failed")
	ErrMergeReviewRequired   = errors.New("a required review is missing")
	ErrComparisonUnavailable = errors.New("Factory cannot compare this with main right now.")
	ErrMergeBehind           = errors.New("the branch is behind its base and must be updated")
	ErrMergeConflict         = errors.New("the pull request has merge conflicts")
	ErrMergeHeadChanged      = errors.New("the pull request head changed")
	ErrMergeNotPermitted     = errors.New("the GitHub token may not merge this pull request")
	ErrMergeClosed           = errors.New("the pull request is closed without merging")
	ErrMergeRefused          = errors.New("GitHub refused the merge")
	// ErrMergeUnavailable may hide a merge that went through; call Merge again, which reports AlreadyMerged.
	ErrMergeUnavailable = errors.New("GitHub is unavailable")
)

// MergeResult reports a merged pull request. AlreadyMerged means it was merged
// before this call, so Factory sent no merge request.
type MergeResult struct {
	AlreadyMerged bool   `json:"already_merged"`
	Method        string `json:"method,omitempty"`
	SHA           string `json:"sha,omitempty"`
}

var headSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// MergeReady reports whether Merge has a client, a token and a valid API URL
// to work with. It makes no GitHub call.
func (g *GitHubPublisher) MergeReady() bool {
	return g != nil && g.client != nil && g.token != "" && validateProviderURL(g.apiURL) == nil
}

// ValidHeadSHA reports whether sha has the shape Merge accepts as an expected head.
func ValidHeadSHA(sha string) bool {
	return headSHAPattern.MatchString(sha)
}

// Merge merges one pull request, squash first, falling back once to a method
// the repository allows. A non-empty expectedHeadSHA makes GitHub refuse the
// merge when the head moved. It never deletes branches or bypasses protection.
func (g *GitHubPublisher) Merge(ctx context.Context, repository string, number int, expectedHeadSHA string) (MergeResult, error) {
	return g.MergeIf(ctx, repository, number, expectedHeadSHA, nil)
}

// MergeIf reads the pull request and calls authorize before each merge PUT, with
// the base branch and commit GitHub just reported.
func (g *GitHubPublisher) MergeIf(ctx context.Context, repository string, number int, expectedHeadSHA string, authorize func(base, commit string) error) (MergeResult, error) {
	if ctx == nil || !g.MergeReady() {
		return MergeResult{}, errors.New("GitHub provider is not configured")
	}
	if !ValidRepository(repository) || number < 1 || expectedHeadSHA != "" && !ValidHeadSHA(expectedHeadSHA) {
		return MergeResult{}, errors.New("invalid GitHub merge request")
	}
	endpoint := g.pullEndpoint(repository, number)
	method := "squash"
	for attempt := 0; ; attempt++ {
		// Read again before a second attempt: the base can change meanwhile.
		var pr struct {
			State          string  `json:"state"`
			Merged         *bool   `json:"merged"`
			MergeCommitSHA *string `json:"merge_commit_sha"`
			Head           struct {
				SHA string `json:"sha"`
			} `json:"head"`
			Mergeable      *bool  `json:"mergeable"`
			MergeableState string `json:"mergeable_state"`
			Base           struct {
				SHA string `json:"sha"`
				Ref string `json:"ref"`
			} `json:"base"`
		}
		if status, message, err := g.callJSON(ctx, http.MethodGet, endpoint, nil, &pr); err != nil {
			return MergeResult{}, g.mergeError(status, message, "")
		}
		if pr.Merged == nil {
			return MergeResult{}, fmt.Errorf("%w: pull request response was incomplete", ErrMergeUnavailable)
		}
		if *pr.Merged {
			g.forgetReview(repository, number)
			result := MergeResult{AlreadyMerged: true}
			if pr.MergeCommitSHA != nil {
				result.SHA = *pr.MergeCommitSHA
			}
			return result, nil
		}
		if pr.State != "open" {
			return MergeResult{}, ErrMergeClosed
		}
		if expectedHeadSHA != "" {
			if ValidHeadSHA(pr.Head.SHA) && !strings.EqualFold(pr.Head.SHA, expectedHeadSHA) {
				g.forgetReview(repository, number)
				return MergeResult{}, ErrMergeHeadChanged
			}
			switch g.compareReview(ctx, endpoint, pr.Base.SHA, pr.Head.SHA, pr.Mergeable) {
			case unavailable:
				g.forgetReview(repository, number)
				return MergeResult{}, ErrComparisonUnavailable
			case overlap, tooLarge:
				g.forgetReview(repository, number)
				return MergeResult{}, ErrMergeBehind
			}
		}
		if authorize != nil {
			if err := authorize(pr.Base.Ref, pr.Base.SHA); err != nil {
				g.forgetReview(repository, number)
				return MergeResult{}, err
			}
		}
		result, status, message, err := g.putMerge(ctx, endpoint+"/merge", method, expectedHeadSHA)
		if err == nil {
			g.forgetReview(repository, number)
			return result, nil
		}
		if attempt == 0 && status == http.StatusMethodNotAllowed && methodNotAllowed(message) {
			fallback, err := g.allowedMergeMethod(ctx, repository)
			if err != nil {
				return MergeResult{}, err
			}
			method = fallback
			continue
		}
		return MergeResult{}, g.mergeError(status, message, pr.MergeableState)
	}
}

func (g *GitHubPublisher) putMerge(ctx context.Context, endpoint, method, sha string) (MergeResult, int, string, error) {
	body := map[string]string{"merge_method": method}
	if sha != "" {
		body["sha"] = sha
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return MergeResult{}, 0, "", errors.New("encode GitHub merge request")
	}
	var merged struct {
		Merged bool   `json:"merged"`
		SHA    string `json:"sha"`
	}
	status, message, err := g.callJSON(ctx, http.MethodPut, endpoint, payload, &merged)
	if err != nil {
		return MergeResult{}, status, message, err
	}
	if !merged.Merged {
		// A 2xx that does not confirm the merge leaves the outcome unknown.
		return MergeResult{}, http.StatusBadGateway, "", errors.New("merge response did not confirm the merge")
	}
	return MergeResult{Method: method, SHA: merged.SHA}, status, "", nil
}

// allowedMergeMethod picks the repository's allowed method after squash was
// refused, preferring a merge commit over a rebase.
func (g *GitHubPublisher) allowedMergeMethod(ctx context.Context, repository string) (string, error) {
	var repo struct {
		AllowMergeCommit bool `json:"allow_merge_commit"`
		AllowRebaseMerge bool `json:"allow_rebase_merge"`
	}
	if status, message, err := g.callJSON(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s", g.apiURL, repository), nil, &repo); err != nil {
		return "", g.mergeError(status, message, "")
	}
	switch {
	case repo.AllowMergeCommit:
		return "merge", nil
	case repo.AllowRebaseMerge:
		return "rebase", nil
	}
	return "", fmt.Errorf("%w: the repository allows no merge method Factory can use", ErrMergeRefused)
}

// methodNotAllowed recognises GitHub's 405 for a disabled merge method, such
// as "Squash merges are not allowed on this repository."
func methodNotAllowed(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "merges are not allowed") || strings.Contains(message, "merge method")
}

// mergeError maps a failed GitHub call to a refusal. mergeableState comes
// from the pull request read before the merge attempt.
func (g *GitHubPublisher) mergeError(status int, message, mergeableState string) error {
	var refusal error
	lower := strings.ToLower(message)
	switch {
	case status == 0 || status >= 500:
		refusal = ErrMergeUnavailable
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound:
		refusal = ErrMergeNotPermitted
	case status == http.StatusConflict:
		refusal = ErrMergeConflict
		if strings.Contains(lower, "head branch was modified") || strings.Contains(lower, "head sha") || strings.Contains(lower, "sha does not match") {
			refusal = ErrMergeHeadChanged
		}
	case status == http.StatusMethodNotAllowed:
		refusal = blockedMergeError(lower, mergeableState)
	default:
		refusal = ErrMergeRefused
	}
	if message = g.shortMessage(message); message == "" {
		return refusal
	}
	return fmt.Errorf("%w: %s", refusal, message)
}

func blockedMergeError(message, mergeableState string) error {
	switch {
	case strings.Contains(message, "review"):
		return ErrMergeReviewRequired
	case strings.Contains(message, "conflict"):
		return ErrMergeConflict
	case strings.Contains(message, "fail"):
		return ErrMergeChecksFailed
	case strings.Contains(message, "status check") || strings.Contains(message, "expected") || strings.Contains(message, "pending") || strings.Contains(message, "in progress"):
		return ErrMergeChecksPending
	}
	switch mergeableState {
	case "dirty":
		return ErrMergeConflict
	case "behind":
		return ErrMergeBehind
	case "unstable":
		return ErrMergeChecksFailed
	case "blocked":
		return ErrMergeChecksPending
	}
	return ErrMergeRefused
}

// shortMessage keeps GitHub's message to one bounded line without the token.
func (g *GitHubPublisher) shortMessage(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	if g.token != "" {
		message = strings.ReplaceAll(message, g.token, "[redacted]")
	}
	if runes := []rune(message); len(runes) > 200 {
		message = string(runes[:200]) + "..."
	}
	return message
}
