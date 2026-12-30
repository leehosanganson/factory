package restprovider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// ReviewRefusal carries only a fixed category, never Git or GitHub diagnostics.
type ReviewRefusal restjobs.Failure

func (e ReviewRefusal) Error() string { return restjobs.Failure(e).Reason() }
func (e ReviewRefusal) Unwrap() error { return ErrPushRefused }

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
	title, summary := r.Title, r.Summary
	if r.agentText != nil {
		c := *r.agentText
		n := fmt.Sprint(pr.Number)
		title = strings.ReplaceAll(c.AgentTitle, numberSlot, n)
		c.AgentBody = strings.ReplaceAll(c.AgentBody, numberSlot, n)
		summary = c.Summary()
	}
	fields := map[string]string{}
	// Do not claim a person's title as ours on the next correction.
	marker := ""
	if pr.Title != "" && strings.HasSuffix(strings.TrimSpace(old), titleMarker(pr.Title)) {
		fields["title"] = title
		marker = title
	}
	fields["body"] = before + reviewBody(marker, summary, r.JobID) + after
	if fields["body"] == pr.Body {
		return nil
	}
	payload, _ := json.Marshal(fields)
	return payload
}

// CheckContinuation checks the review before a moved ticket leaves the queue.
// Publication checks it again against the exact commit the Worker fetched.
func (g *GitHubPublisher) CheckContinuation(ctx context.Context, move restjobs.ReviewMove) restjobs.Failure {
	r := PublishRequest{Repository: move.Destination.Repository, BaseBranch: move.Destination.BaseBranch, Branch: move.Result.Branch, PullNumber: move.Result.Number}
	_, err := g.readContinuation(ctx, r)
	if refusal, ok := err.(ReviewRefusal); ok {
		return restjobs.Failure(refusal)
	}
	if err != nil {
		return restjobs.FailureReviewLookup
	}
	return ""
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

func (g *GitHubPublisher) updateContinuation(ctx context.Context, r PublishRequest, pr PullRequest) (Outcome, error) {
	g.forgetReview(r.Repository, r.PullNumber)
	if r.reviewPatch(pr) == nil {
		return outcomeFor(pr, r, r.Branch), nil
	}
	// GitHub replaces the entire body. Base the edit on a fresh snapshot.
	pr, err := g.readContinuation(ctx, r)
	if err != nil || pr.Head.SHA != r.Commit {
		return Outcome{}, ErrUncertain
	}
	patch := r.reviewPatch(pr)
	if patch == nil {
		return outcomeFor(pr, r, r.Branch), nil
	}
	if _, err := g.patchContinuation(ctx, r, patch); err != nil {
		return Outcome{}, err
	}
	current, err := g.readContinuation(ctx, r)
	if err != nil || current.Head.SHA != r.Commit {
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
	err := g.doJSON(ctx, http.MethodPatch, g.pullEndpoint(r.Repository, r.PullNumber), patch, &updated)
	if err != nil || updated.Number != r.PullNumber || updated.Head.Repo.FullName != r.Repository || !validPullRequest(updated, r, r.Branch) {
		return Outcome{}, fmt.Errorf("%w: update GitHub pull request", ErrUncertain)
	}
	return outcomeFor(updated, r, r.Branch), nil
}
