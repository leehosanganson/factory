package restprovider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// ReviewRefusal carries only a fixed category, never Git or GitHub diagnostics.
type ReviewRefusal restjobs.Failure

func (e ReviewRefusal) Error() string { return restjobs.Failure(e).Reason() }
func (e ReviewRefusal) Unwrap() error {
	if restjobs.Failure(e).DescriptionRefused() {
		return ErrDescriptionRefused
	}
	return ErrPushRefused
}

func descriptionError(status int, err error) error {
	if err == errGitHubThrottle || status < 400 || status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests {
		return ErrUncertain
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ReviewRefusal(restjobs.FailureDescriptionPermission)
	case http.StatusNotFound, http.StatusGone:
		return ReviewRefusal(restjobs.FailureDescriptionMissing)
	default:
		return ReviewRefusal(restjobs.FailureDescriptionInvalid)
	}
}

const (
	reviewChanged    = ReviewRefusal(restjobs.FailureReviewChanged)
	reviewPermission = ReviewRefusal(restjobs.FailureReviewPermission)
	reviewStart      = "<!-- factory:start -->"
	reviewEnd        = "<!-- factory:end -->"
)

func titleMarker(title string) string {
	return fmt.Sprintf("<!-- factory-title:%x -->", sha256.Sum256([]byte(title)))
}

func reviewBody(title, summary, id string) string {
	summary = strings.ReplaceAll(summary, "<!-- factory:", "&lt;!-- factory:")
	return reviewStart + "\n" + summary + "\n\n" + jobMarker(id) + "\n" + titleMarker(title) + "\n" + reviewEnd
}

func managedReview(body string) bool {
	return strings.Count(body, reviewStart) == 1 && strings.Count(body, reviewEnd) == 1 && strings.Index(body, reviewStart) < strings.Index(body, reviewEnd)
}

func (r PublishRequest) reviewPatch(pr PullRequest) []byte {
	if !managedReview(pr.Body) {
		return nil
	}
	before, rest, _ := strings.Cut(pr.Body, reviewStart)
	old, after, _ := strings.Cut(rest, reviewEnd)
	newline := "\n"
	if strings.HasPrefix(old, "\r\n") {
		newline = "\r\n"
	}
	previous := strings.TrimPrefix(old, newline)
	if marker := strings.LastIndex(previous, newline+newline+"<!-- factory-job:"); marker >= 0 {
		previous = previous[:marker]
	}
	separator := newline + newline + "---"
	header, description, separated := strings.Cut(previous, separator)
	agentHeader := separated && strings.Contains(header, "\nOpened by Factory job `") &&
		(strings.HasPrefix(header, "## Checks"+newline) || strings.HasPrefix(header, "From issue "))
	title, summary := r.Title, r.Summary
	if r.agentText != nil {
		c := *r.agentText
		n := fmt.Sprint(pr.Number)
		title = strings.ReplaceAll(c.AgentTitle, numberSlot, n)
		c.AgentBody = strings.ReplaceAll(c.AgentBody, numberSlot, n)
		summary = c.Summary()
	} else if agentHeader && r.reviewHeader != "" {
		title, summary = pr.Title, r.reviewHeader+description
	}
	fields := map[string]string{}
	// Do not claim a person's title as ours on the next correction.
	marker := ""
	if pr.Title != "" && strings.HasSuffix(strings.TrimSpace(old), titleMarker(pr.Title)) {
		if title != pr.Title {
			fields["title"] = title
		}
		marker = title
	}
	if r.PullNumber > 0 && r.Commit == r.PreviousCommit && r.agentText != nil {
		// Keep the checked commit's header. A new job marker alone is not an edit.
		_, body, supplied := strings.Cut(summary, "\n\n---")
		if agentHeader && supplied {
			summary = header + separator + body
		}
		if (marker == "" || marker == pr.Title) && previous == strings.ReplaceAll(summary, "<!-- factory:", "&lt;!-- factory:") {
			return nil
		}
	}
	fields["body"] = before + reviewBody(marker, summary, r.JobID) + after
	if fields["body"] == pr.Body {
		return nil
	}
	payload, _ := json.Marshal(fields)
	return payload
}

// CheckMovedReview bounds the time spent waiting for GitHub in this Worker slot.
func (g *GitHubPublisher) CheckMovedReview(ctx context.Context, p restjobs.RemotePublicationPolicy) (PullRequest, restjobs.Failure) {
	r := PublishRequest{Repository: p.Repository, BaseBranch: p.BaseBranch, Branch: p.Branch, PullNumber: p.PullNumber}
	for i := range 3 {
		if i > 0 {
			select {
			case <-ctx.Done():
				return PullRequest{}, restjobs.FailureReviewLookup
			case <-time.After(250 * time.Millisecond):
			}
		}
		lookup, cancel := context.WithTimeout(ctx, time.Second)
		pr, err := g.readContinuation(lookup, r)
		cancel()
		if err == nil {
			return pr, ""
		}
		if refusal, ok := err.(ReviewRefusal); ok && restjobs.Failure(refusal) != restjobs.FailureReviewLookup {
			return PullRequest{}, restjobs.Failure(refusal)
		}
	}
	return PullRequest{}, restjobs.FailureReviewLookup
}

func (g *GitHubPublisher) readContinuation(ctx context.Context, r PublishRequest) (PullRequest, error) {
	var pr PullRequest
	code, _, err := g.callJSON(ctx, http.MethodGet, g.pullEndpoint(r.Repository, r.PullNumber), nil, &pr)
	switch {
	case err == errGitHubThrottle:
		return PullRequest{}, ReviewRefusal(restjobs.FailureReviewLookup)
	case code == 401 || code == 403:
		return PullRequest{}, reviewPermission
	case err != nil:
		return PullRequest{}, ReviewRefusal(restjobs.FailureReviewLookup)
	case pr.Merged:
		return PullRequest{}, ReviewRefusal(restjobs.FailureReviewMerged)
	case pr.State == "closed":
		return PullRequest{}, ReviewRefusal(restjobs.FailureReviewClosed)
	case pr.Number != r.PullNumber || pr.State != "open" || pr.URL != fmt.Sprintf("https://github.com/%s/pull/%d", r.Repository, r.PullNumber) || pr.Head.Repo.FullName != r.Repository || pr.Head.Ref != r.Branch || pr.Base.Repo.FullName != r.Repository || pr.Base.Ref != r.BaseBranch || !isGitObjectID(pr.Head.SHA):
		return PullRequest{}, reviewChanged
	}
	return pr, nil
}

func (g *GitHubPublisher) updateContinuation(ctx context.Context, r PublishRequest, pr PullRequest, deadline time.Time) (Outcome, error) {
	g.forgetReview(r.Repository, r.PullNumber)
	if r.reviewPatch(pr) == nil {
		return outcomeFor(pr, r, r.Branch), nil
	}
	// GitHub replaces the entire body. Base the edit on a fresh snapshot.
	var err error
	if r.Commit == r.PreviousCommit {
		pr, err = g.readContinuation(ctx, r)
		if err != nil {
			return Outcome{}, err
		}
		if pr.Head.SHA != r.Commit {
			return Outcome{}, reviewChanged
		}
	} else {
		pr, err = g.confirmedContinuation(ctx, r, deadline)
		if err != nil {
			return Outcome{}, ErrUncertain
		}
	}
	patch := r.reviewPatch(pr)
	if patch == nil {
		return outcomeFor(pr, r, r.Branch), nil
	}
	if _, err := g.patchContinuation(ctx, r, patch); err != nil {
		return Outcome{}, err
	}
	current, err := g.confirmedContinuation(ctx, r, deadline)
	if err != nil {
		return Outcome{}, ErrUncertain
	}
	// Repair at most once, without reverting newer text or touching the title.
	if !validPullRequest(current, r, r.Branch) {
		return Outcome{}, ErrUncertain
	}
	if body := restoreReviewNotes(pr.Body, current.Body); body != current.Body {
		repair, _ := json.Marshal(map[string]string{"body": body})
		return g.patchContinuation(ctx, r, repair)
	}
	return outcomeFor(current, r, r.Branch), nil
}

func restoreReviewNotes(previous, current string) string {
	if !managedReview(current) {
		return current
	}
	before, _, _ := strings.Cut(previous, reviewStart)
	_, after, _ := strings.Cut(previous, reviewEnd)
	intro, rest, _ := strings.Cut(current, reviewStart)
	block, notes, _ := strings.Cut(rest, reviewEnd)
	if !strings.Contains(intro, before) {
		if strings.Contains(before, intro) {
			intro = before
		} else {
			intro = before + intro
		}
	}
	if !strings.Contains(notes, after) {
		if strings.Contains(after, notes) {
			notes = after
		} else {
			notes += after
		}
	}
	return intro + reviewStart + block + reviewEnd + notes
}

func (g *GitHubPublisher) patchContinuation(ctx context.Context, r PublishRequest, patch []byte) (Outcome, error) {
	var updated PullRequest
	status, _, err := g.callJSON(ctx, http.MethodPatch, g.pullEndpoint(r.Repository, r.PullNumber), patch, &updated)
	if err != nil {
		return Outcome{}, descriptionError(status, err)
	}
	if updated.Number != r.PullNumber || updated.Head.Repo.FullName != r.Repository || !validPullRequest(updated, r, r.Branch) {
		return Outcome{}, fmt.Errorf("%w: update GitHub pull request", ErrUncertain)
	}
	return outcomeFor(updated, r, r.Branch), nil
}
