package restapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
)

// mergeTimeout bounds one Approve, including the review read and one retry.
const mergeTimeout = 15 * time.Second

type mergeThreadResponse struct {
	Thread        any  `json:"thread"`
	Merged        bool `json:"merged"`
	AlreadyMerged bool `json:"already_merged"`
}

// baseChangedError refuses a merge into another branch than the person was shown.
type baseChangedError struct{ base string }

func (e baseChangedError) Error() string {
	return "This change now goes into " + e.base + ". Check it and approve again."
}

// checkBase allows any base when the client showed none or GitHub reports none.
func checkBase(shown, current string) error {
	if shown == "" || current == "" || shown == current {
		return nil
	}
	return baseChangedError{current}
}

// mergeRefusal is the plain answer for one reason GitHub did not merge.
type mergeRefusal struct {
	err     error
	status  int
	code    string
	message string
}

var errStaleCheck = errors.New("ticket needs a current check")

var mergeRefusals = []mergeRefusal{
	{errStaleCheck, http.StatusConflict, "stale_check", "This ticket needs a passing check for the current criteria and change. Start the build and check again."},
	{restprovider.ErrMergeChecksPending, http.StatusConflict, "checks_pending", "Checks are still running. Try again in a minute."},
	{restprovider.ErrMergeChecksFailed, http.StatusConflict, "checks_failed", "Checks failed on GitHub. Send it back for changes."},
	{restprovider.ErrMergeReviewRequired, http.StatusConflict, "review_required", "GitHub needs an approving review before this can merge."},
	{restprovider.ErrMergeConflict, http.StatusConflict, "conflicts", "This change conflicts with newer work. Send it back to fix the conflicts."},
	{restprovider.ErrMergeBehind, http.StatusConflict, "behind", "This change is behind the main branch. Update it on GitHub, then try again."},
	{restprovider.ErrMergeHeadChanged, http.StatusConflict, "branch_changed", "The pull request changed after this run. Review it on GitHub."},
	{restprovider.ErrMergeNotPermitted, http.StatusUnprocessableEntity, "not_permitted", "Factory's GitHub access may not merge this pull request."},
	{restprovider.ErrMergeClosed, http.StatusConflict, "pr_closed", "This pull request was closed on GitHub."},
	{restprovider.ErrMergeRefused, http.StatusUnprocessableEntity, "not_permitted", "GitHub would not merge this pull request. Check its settings on GitHub."},
}

func writeMergeError(w http.ResponseWriter, err error) {
	if moved := (baseChangedError{}); errors.As(err, &moved) {
		writeError(w, http.StatusConflict, "base_changed", moved.Error())
		return
	}
	for _, refusal := range mergeRefusals {
		if errors.Is(err, refusal.err) {
			writeError(w, refusal.status, refusal.code, refusal.message)
			return
		}
	}
	writeError(w, http.StatusServiceUnavailable, "provider_unavailable", "GitHub is not responding. Try again in a minute.")
}

// All approval paths use the same permissions.
func mayApprove(thread restjobs.Thread, caller restserver.Principal) bool {
	return caller.Role == "operator" || restjobs.HoldsThread(caller.ID, thread.Submitter, thread.Owner)
}

// A withdrawn check has no job. Skip earlier attempts of that same check,
// but keep the latest job ID as the concurrency guard when accepting the answer.
func answerIndex(s restjobs.ThreadSnapshot) int {
	i := len(s.Jobs) - 1
	if s.StepTurn() == restjobs.NobodyTurn && !s.PersonalWork() {
		step := s.Steps[len(s.Steps)-1]
		if step.Kind == "check" && step.Checker == restjobs.SkipStep {
			for j := len(s.Steps) - 2; j >= 0 && s.Steps[j].Kind == "check"; j-- {
				i--
			}
		}
	}
	return i
}

// A missing merge target can mean an answer is ready to accept. Never let
// an invalid check take that path.
func (h *Handler) mergeTarget(s restjobs.ThreadSnapshot) (*restjobs.Snapshot, error) {
	if n := len(s.Steps); n > 0 {
		step := s.Steps[n-1]
		if len(s.Jobs) == 0 || s.PersonalWork() {
			return nil, errStaleCheck
		}
		// Taking Check is personal work, not approval of a skipped check.
		manual := step.Checker == restjobs.SkipStep
		index := answerIndex(s)
		if manual && step.Kind == "check" {
			if s.StepTurn() != restjobs.NobodyTurn {
				return nil, errStaleCheck
			}
		} else if step.JobID != s.Jobs[index].ID {
			return nil, errStaleCheck
		} else if step.Kind == "check" {
			// A check of the project itself has no build to merge. Only
			// accept its own answer, never an unrelated earlier change.
			if step.Builder == restjobs.SkipStep {
				if s.StepTurn() != restjobs.NobodyTurn {
					return nil, errStaleCheck
				}
			} else {
				for i := n - 1; i >= 0 && s.Steps[i].Kind == "check"; i-- {
					index--
				}
			}
		} else if !manual {
			return nil, errStaleCheck
		}
		if index < 0 || s.Jobs[index].Status != restjobs.StatusSucceeded {
			return nil, errStaleCheck
		}
		build := s.Jobs[index]
		if !manual {
			r := step.Report
			if r == nil || len(r.Results) == 0 || r.Stale || r.Answer != "good" {
				return nil, errStaleCheck
			}
			if step.Builder == restjobs.SkipStep && build.Provider != nil {
				return nil, errStaleCheck
			}
			if build.Provider == nil && r.Commit != "" || build.Provider != nil && (r.Commit == "" || !strings.EqualFold(r.Commit, build.Provider.Commit)) {
				return nil, errStaleCheck
			}
		}
		pr := h.pullRequestJob(s)
		if pr == nil && build.Provider == nil {
			if change := h.waitingFolderChange(s); change != nil {
				if change.ID != build.ID {
					return nil, errStaleCheck
				}
			} else if build.Verification == nil || !build.Verification.AnswerOnly() {
				return nil, errStaleCheck
			}
			return nil, nil
		}
		if pr == nil || pr.ID != build.ID {
			return nil, errStaleCheck
		}
		return pr, nil
	}
	if len(s.Jobs) != 0 {
		latest := s.Jobs[len(s.Jobs)-1]
		if latest.Status == restjobs.StatusSucceeded && latest.Provider == nil && latest.Verification != nil && latest.Verification.AnswerOnly() {
			return nil, nil
		}
	}
	return h.pullRequestJob(s), nil
}

// pullRequestJob selects the newest published GitHub change, even for a retry
// after completion. A later finished change or pending question takes precedence;
// the unfinished files of a failed or stopped run do not.
func (h *Handler) pullRequestJob(s restjobs.ThreadSnapshot) *restjobs.Snapshot {
	result := h.publishedResult(s)
	if result == nil || result.Provider.Provider != restjobs.ProviderGitHub {
		return nil
	}
	return result
}

func (h *Handler) publishedResult(s restjobs.ThreadSnapshot) *restjobs.Snapshot {
	result := restjobs.SummarizeThread(s).Result
	if result == nil || result.Provider == nil {
		return nil
	}
	latest := s.Jobs[len(s.Jobs)-1]
	if !latest.Status.Terminal() || latest.AwaitingAnswer() || h.notebookResult(latest) || result.Request.Repository != latest.Request.Repository {
		return nil
	}
	if latest.ID != result.ID && latest.Provider != nil {
		return nil
	}
	return result
}

// approvablePullRequest is the only pull request an otherwise redacted Job may expose.
func (h *Handler) approvablePullRequest(ctx context.Context, job restjobs.Snapshot) *ownerPullRequest {
	pr := &ownerPullRequest{branch: job.Provider.Branch, URL: job.Provider.URL, Number: job.Provider.Number, Commit: job.Provider.Commit}
	h.loadReview(ctx, job, pr, false)
	if !h.canMerge(job, pr) {
		return nil
	}
	pr.CanMerge = true
	return pr
}

func (h *Handler) canMerge(job restjobs.Snapshot, pr *ownerPullRequest) bool {
	return (pr.Head == "" || strings.EqualFold(pr.Head, pr.Commit)) && pr.Review != nil && (pr.Review.State == "waiting" || pr.Review.State == "approved") && h.githubPublisherFor(job).MergeReady()
}

// beginMerge claims the Thread's single merge slot; the returned func releases it.
func (h *Handler) beginMerge(threadID string) (func(), bool) {
	h.mergeMu.Lock()
	defer h.mergeMu.Unlock()
	if _, busy := h.merging[threadID]; busy {
		return nil, false
	}
	if h.merging == nil {
		h.merging = make(map[string]struct{})
	}
	h.merging[threadID] = struct{}{}
	return func() {
		h.mergeMu.Lock()
		defer h.mergeMu.Unlock()
		delete(h.merging, threadID)
	}, true
}

// Only the server can distinguish an acceptance from a hidden or unavailable destination.
func (h *Handler) acceptOnly(job restjobs.Snapshot) bool {
	return job.Provider == nil && !h.notebookResult(job) && !h.needsFolderApply(job)
}

func (h *Handler) mergeThread(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	shownBase, err := url.PathUnescape(r.Header.Get("Factory-Expected-Base"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	person := h.viewer(r, caller)
	store, ok := h.discussionWriter(w, person)
	if !ok {
		return
	}
	snapshot, err := person.OwnThread(threadID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if len(snapshot.Jobs) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "not_available", "There is no result to approve yet.")
		return
	}
	latest := snapshot.Jobs[len(snapshot.Jobs)-1]
	if match := r.Header.Get("If-Match"); match != "" && match != `"`+latest.ID+`"` {
		writeError(w, 409, "newer_run", "A newer run is available. Review it before approving.")
		return
	}
	job := latest
	change := h.waitingFolderChange(snapshot)
	pr, checkErr := h.mergeTarget(snapshot)
	if pr != nil {
		job = *pr
	} else if checkErr == nil {
		job = snapshot.Jobs[answerIndex(snapshot)]
	}
	switch restjobs.DeriveThreadState(restjobs.SummarizeThread(snapshot)) {
	case restjobs.ThreadStateDone:
		if job.Provider != nil {
			break // Preserve retries of a completed GitHub merge.
		}
		writeError(w, 409, "thread_closed", "This request is already done.")
		return
	case restjobs.ThreadStateWorking, restjobs.ThreadStateQueued:
		writeError(w, 409, "run_in_progress", "Work is still in progress. Wait for it to finish.")
		return
	case restjobs.ThreadStateReview:
	default:
		// An earlier change may still wait even when the latest run ended without a result.
		if checkErr == nil && change == nil && job.ID == latest.ID {
			writeError(w, 422, "not_available", "There is no finished result to approve. Send it back for changes.")
			return
		}
	}
	if checkErr != nil {
		writeMergeError(w, checkErr)
		return
	}
	if change == nil && h.needsFolderApply(job) {
		change = &job // Refused below with the reason, never accepted without its change.
	}
	if change == nil && job.Status != restjobs.StatusSucceeded || latest.AwaitingAnswer() || h.notebookResult(job) || job.Provider != nil && job.Provider.Number < 1 {
		writeError(w, 422, "not_available", "This result cannot be approved here.")
		return
	}
	release, ok := h.beginMerge(threadID)
	if !ok {
		writeError(w, http.StatusConflict, "merge_in_progress", "This request is already being approved.")
		return
	}
	defer release()

	if job.Provider == nil {
		if change != nil {
			h.approveFolder(w, r, snapshot, *change, person, store)
			return
		}
		h.acceptResult(w, r, store, caller, threadID, latest.ID)
		return
	}
	publisher := h.githubPublisherFor(job)
	if !publisher.MergeReady() {
		writeError(w, http.StatusUnprocessableEntity, "not_available", "Approve is not available for this project. Merge the change where it is hosted.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mergeTimeout)
	defer cancel()
	repository, number := job.Provider.Repository, job.Provider.Number
	review := publisher.ReviewFresh(ctx, repository, number, job.ID)
	if !review.MatchesDelivery(repository, number, job.Provider.Branch) {
		writeMergeError(w, restprovider.ErrMergeUnavailable)
		return
	}
	if snapshot.Thread.CompletedAt != nil && review.State != "merged" {
		writeError(w, 409, "thread_closed", "This request is already done.")
		return
	}
	if !restprovider.ValidHeadSHA(job.Provider.Commit) {
		writeError(w, 422, "not_available", "Factory cannot check which change would merge. Review it on GitHub.")
		return
	}
	if review.State == "closed" {
		writeMergeError(w, restprovider.ErrMergeClosed)
		return
	}
	if len(snapshot.Steps) > 0 && !strings.EqualFold(review.Head, job.Provider.Commit) {
		writeMergeError(w, errStaleCheck)
		return
	}
	if review.State == "changes_requested" {
		writeError(w, http.StatusConflict, "changes_requested", "A reviewer asked for changes. Send it back before approving.")
		return
	}
	if review.State != "merged" {
		if review.Head != "" && !strings.EqualFold(review.Head, job.Provider.Commit) {
			writeMergeError(w, restprovider.ErrMergeHeadChanged)
			return
		}
		if err := checkBase(shownBase, review.Base); err != nil {
			writeMergeError(w, err)
			return
		}
	}
	// Pin every PUT, including retries after a lost response. The branch can
	// move between the fresh review and GitHub applying the merge.
	head := job.Provider.Commit
	// Recheck after the provider reads, just before the irreversible PUT.
	authorize := func(base string) error {
		current, err := person.fresh().OwnThread(threadID)
		if err != nil {
			return err
		}
		if len(current.Jobs) == 0 || current.Jobs[len(current.Jobs)-1].ID != latest.ID || current.Thread.CompletedAt != nil {
			return restjobs.ErrNotFound
		}
		pr, err := h.mergeTarget(current)
		if err != nil {
			return err
		}
		if pr == nil || pr.ID != job.ID || !pr.Provider.Equal(*job.Provider) {
			return restjobs.ErrNotFound
		}
		return checkBase(shownBase, base)
	}
	result := restprovider.MergeResult{AlreadyMerged: review.State == "merged"}
	if !result.AlreadyMerged {
		result, err = publisher.MergeIf(ctx, repository, number, head, authorize)
		if errors.Is(err, restprovider.ErrMergeUnavailable) {
			// The first call may have merged before GitHub failed to answer; a
			// second call then reports AlreadyMerged.
			result, err = publisher.MergeIf(ctx, repository, number, head, authorize)
		}
	}
	if len(snapshot.Steps) > 0 && errors.Is(err, restprovider.ErrMergeHeadChanged) {
		err = errStaleCheck
	}
	if errors.Is(err, restjobs.ErrNotFound) {
		h.writeManagerError(w, err)
		return
	}
	if err != nil {
		writeMergeError(w, err)
		return
	}

	if result.AlreadyMerged {
		// After an unclear PUT, MergeIf reports the destination SHA, not the source we showed.
		if review.State != "merged" {
			review = publisher.ReviewFresh(ctx, repository, number, job.ID)
			if !review.MatchesDelivery(repository, number, job.Provider.Branch) || review.State != "merged" {
				writeMergeError(w, restprovider.ErrMergeUnavailable)
				return
			}
		}
		if review.Head == "" {
			writeError(w, 422, "not_available", "Factory couldn’t confirm which commit merged.")
			return
		}
		if !strings.EqualFold(review.Head, head) {
			writeMergeError(w, restprovider.ErrMergeHeadChanged)
			return
		}
	} else {
		// The pinned PUT confirms the source even if GitHub cannot return merge credit yet.
		merged := publisher.ReviewFresh(ctx, repository, number, job.ID)
		if merged.MatchesDelivery(repository, number, job.Provider.Branch) && merged.State == "merged" && strings.EqualFold(merged.Head, head) {
			review = merged
		} else {
			review = &restprovider.PullRequestReview{State: "merged", Head: head, Base: review.Base}
		}
	}
	approval := restjobs.ApprovedReview{JobID: job.ID, Number: number, Record: reviewRecord(review)}
	others := deliveredReviews(job)[1:]
	for i := range others {
		h.loadReview(ctx, job, &others[i], false)
	}
	if mergeBlocker(others) != "" {
		if err := store.SaveApprovedReview(r.Context(), threadID, approval); err != nil {
			log.Printf("approve: could not save merged review of #%d: %v", number, err)
		}
		if !result.AlreadyMerged {
			if err := h.recordMerge(r.Context(), store, threadID, caller.ID, number, result); err != nil {
				log.Printf("approve: could not record merge of #%d: %v", number, err)
			}
		}
		writeJSON(w, http.StatusOK, mergeThreadResponse{Thread: h.completedThreadView(r, snapshot, caller), Merged: true, AlreadyMerged: result.AlreadyMerged})
		return
	}
	completed, err := store.CompleteApprovedThreadAs(threadID, caller.ID, caller.Role == "operator", latest.ID, approval)
	if err != nil {
		// A concurrent change or failed save cannot undo the merge.
		log.Printf("approve: merged pull request #%d of Thread %s but could not complete it: %v", number, threadID, err)
		if !result.AlreadyMerged {
			if err := h.recordMerge(r.Context(), store, threadID, caller.ID, number, result); err != nil {
				log.Printf("approve: could not record the merge of pull request #%d of Thread %s: %v", number, threadID, err)
			}
		}
		writeError(w, http.StatusConflict, "merged_not_done", fmt.Sprintf("Pull request #%d was merged, but Factory could not mark the ticket done. Refresh it.", number))
		return
	}
	// Record the merge once: when this call merged the pull request, or when it
	// is the call that closed the Thread after a merge made elsewhere or one whose
	// answer GitHub dropped. Neither condition depends on text a person can type.
	if !result.AlreadyMerged || snapshot.Thread.CompletedAt == nil && completed.Thread.CompletedAt != nil && completed.Thread.CompletedBy == caller.ID {
		if err := h.recordMerge(r.Context(), store, threadID, caller.ID, number, result); err != nil {
			// The merge went through, so Approve still succeeds; only the entry is missing.
			log.Printf("approve: merged pull request #%d of Thread %s but could not record it: %v", number, threadID, err)
		}
	}
	writeJSON(w, http.StatusOK, mergeThreadResponse{Thread: h.completedThreadView(r, completed, caller), Merged: true, AlreadyMerged: result.AlreadyMerged})
}

func (h *Handler) acceptResult(w http.ResponseWriter, r *http.Request, store discussionWriter, caller restserver.Principal, threadID, jobID string) {
	completed, err := store.CompleteLatestThreadAs(threadID, caller.ID, caller.Role == "operator", jobID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if completed.Thread.CompletedBy != caller.ID {
		writeError(w, 409, "thread_closed", "This request is already done.")
		return
	}
	_, err = store.AddComment(r.Context(), restjobs.Comment{
		ThreadID: threadID, Author: caller.ID, Key: "accept-" + jobID, RecordOnly: true,
		Body: h.PersonName(caller.ID) + " approved this result.",
	})
	if err != nil {
		log.Printf("approve: completed Thread %s but could not record it: %v", threadID, err)
	}
	writeJSON(w, http.StatusOK, mergeThreadResponse{Thread: h.completedThreadView(r, completed, caller)})
}

// reservedCommentKey reports a key that only Factory uses, to record an approval.
func reservedCommentKey(key string) bool {
	key = strings.TrimSpace(key)
	return strings.HasPrefix(key, "merge-pr-") || strings.HasPrefix(key, "accept-") || strings.HasPrefix(key, "approve-")
}

// Older merge-pr-N keys also recorded merges already made on GitHub.
func approvalKey(number int) string { return fmt.Sprintf("merge-pr-approved-%d", number) }

// recordMerge adds the Thread entry naming the merged pull request and its method. It never
// instructs an agent, also when the Thread is still open.
func (h *Handler) recordMerge(ctx context.Context, store discussionWriter, threadID, actorID string, number int, result restprovider.MergeResult) error {
	body := fmt.Sprintf("Merged pull request #%d.", number)
	if result.Method != "" {
		body = fmt.Sprintf("Merged pull request #%d (%s).", number, result.Method)
	}
	key := approvalKey(number)
	if result.AlreadyMerged {
		key = fmt.Sprintf("merge-pr-%d", number)
	}
	_, err := store.AddComment(ctx, restjobs.Comment{ThreadID: threadID, Author: actorID, Key: key, Body: body, RecordOnly: true})
	return err
}

// completedThreadView is the Thread as POST /complete and /merge answer it. A caller who did not submit the Thread gets the card
// projection, never the submitter's private Job details.
func (h *Handler) completedThreadView(r *http.Request, snapshot restjobs.ThreadSnapshot, caller restserver.Principal) any {
	if !isDashboardOperator(r) && !isDashboardSubmitter(r) && (caller.ID == snapshot.Thread.Submitter || caller.Role == "operator") {
		snapshot.Thread.State = restjobs.DeriveThreadState(restjobs.SummarizeThread(snapshot))
		return snapshot
	}
	view := h.projectDashboardThread(snapshot, caller.ID)
	view.OpenCriteria = snapshot.OpenCriteria
	return view
}
