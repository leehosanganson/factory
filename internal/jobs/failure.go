package restjobs

import "slices"

// Failure is a closed set. Only the Controller supplies the words shown on tickets.
type Failure string

const (
	FailureAlreadyClosed Failure = "already_closed"
	FailureAlreadyMerged Failure = "already_merged"
	FailureReviewMoved   Failure = "review_moved"

	FailureCheckCommit           Failure = "check_commit"
	FailureDescriptionPermission Failure = "description_permission"
	FailureDescriptionMissing    Failure = "description_missing"
	FailureDescriptionInvalid    Failure = "description_invalid"

	FailureReviewClosed       Failure = "review_closed"
	FailureReviewMerged       Failure = "review_merged"
	FailureReviewChanged      Failure = "review_changed"
	FailureReviewLookup       Failure = "review_lookup"
	FailureReviewPermission   Failure = "review_permission"
	FailureReviewHistory      Failure = "review_history"
	FailureReviewLocal        Failure = "review_local"
	FailureReviewFetch        Failure = "review_fetch"
	FailureFetchTimeout       Failure = "review_fetch_timeout"
	FailureCheckoutTimeout    Failure = "checkout_timeout"
	FailureFreshSpace         Failure = "fresh_space"
	FailureUpdateWorker       Failure = "update_worker"
	FailureWorkflowPermission Failure = "workflow_permission"
	FailureNotFound           Failure = "publication_missing"
	FailureNoChanges          Failure = "no_changes"
	FailureTimeout            Failure = "timeout"
	FailureChecks             Failure = "checks"
	FailureStart              Failure = "start"
	FailureService            Failure = "service"
	FailureQuota              Failure = "quota"
	FailureSave               Failure = "save"
	FailurePublish            Failure = "publish"
	FailureSecret             Failure = "secret"
	FailurePushRefused        Failure = "push_refused"
	FailureNoFiles            Failure = "no_files"
	FailureTicketIdentity     Failure = "ticket_identity"
	FailureWorkspace          Failure = "workspace"
	FailureWorker             Failure = "worker_lost"
	FailureSandbox            Failure = "sandbox"
	FailureAccess             Failure = "access"
	FailureDocument           Failure = "document"
	FailureOldCombine         Failure = "old_combine"
	FailureUnknown            Failure = "unknown"
)

var failureReasons = map[Failure]string{
	FailureAlreadyClosed: "Closed",
	FailureAlreadyMerged: "Merged",
	FailureReviewMoved:   "Project changed again.",

	FailureCheckCommit:           "The checker could not fetch the published commit. Check the Worker’s repository access and whether the commit is still available.",
	FailureDescriptionPermission: "The commit arrived, but the description was not updated. Access was denied. Check permissions.",
	FailureDescriptionMissing:    "The commit arrived, but the description was not updated. The review could not be found.",
	FailureDescriptionInvalid:    "The commit arrived, but the description was not updated. The service rejected the text.",

	FailureReviewClosed:       "The pull request is closed.",
	FailureReviewMerged:       "The pull request was merged.",
	FailureReviewChanged:      "The pull request changed. Review it on GitHub.",
	FailureReviewLookup:       "Factory could not read the pull request. Check GitHub access.",
	FailureReviewPermission:   "GitHub denied access. Check permissions.",
	FailureReviewHistory:      "The branch no longer contains the reviewed commit. Check its history on GitHub.",
	FailureReviewLocal:        "This computer has work that could be lost. Check its saved copy.",
	FailureReviewFetch:        "Factory could not fetch the pull request branch. Check the branch and GitHub access.",
	FailureFetchTimeout:       "Factory ran out of time fetching the pull request branch. Try again.",
	FailureCheckoutTimeout:    "Factory ran out of time copying the project from GitHub. Try again or increase the Worker’s job timeout.",
	FailureFreshSpace:         "This computer needs at least 1 GiB free for a fresh start. Free some space and try again.",
	FailureUpdateWorker:       "This computer needs an update.",
	FailureNotFound:           "Factory could not find this change on the provider.",
	FailureWorkflowPermission: "GitHub does not let Factory change workflow files. Allow Workflows for the GitHub app or token, or download the change.",
	FailureNoChanges:          "The agent finished without changing any files, so there is no pull request.",
	FailureTimeout:            "The run reached its time limit.",
	FailureChecks:             "A check failed.",
	FailureStart:              "The agent could not start.",
	FailureService:            "The AI service refused the request.",
	FailureQuota:              "The AI service's limit is reached. Try again later or choose another agent.",
	FailureSave:               "Factory could not save the result.",
	FailurePublish:            "Factory could not confirm that the changes were published.",
	FailureSecret:             "Factory found a possible secret and did not send the work.",
	FailurePushRefused:        "The provider refused the push.",
	FailureNoFiles:            "This computer cannot resume the ticket files. Confirm a fresh start to continue.",
	FailureTicketIdentity:     "This computer cannot resume the ticket files. Confirm a fresh start to continue.",
	FailureWorkspace:          "Factory could not open the project folder or repository. The log of Factory's helper may say why.",
	FailureWorker:             "Factory lost contact with its helper, the program that runs the agents.",
	FailureSandbox:            "The sandbox or AI service was unavailable.",
	FailureAccess:             "The person this run was for can no longer open this project.",
	FailureDocument:           "Factory could not open every document of this ticket, so the agent did not start. Check the documents and make the ticket again.",
	FailureOldCombine:         "These notes moved before this change could be combined. The notes were not changed. Ask for the change again in a new ticket.",
	FailureUnknown:            "Factory does not know why this run failed.",
}

func (f Failure) PushRefused() bool {
	return f == FailurePushRefused || f == FailureWorkflowPermission
}

func (f Failure) DescriptionRefused() bool {
	return f == FailureDescriptionPermission || f == FailureDescriptionMissing || f == FailureDescriptionInvalid
}

// PublicationRefused includes a refused review edit after a successful push.
func (f Failure) PublicationRefused() bool {
	return f.PushRefused() || f.ReviewRefused()
}

func (f Failure) ReviewRefused() bool {
	switch f {
	case FailureReviewMoved, FailureReviewClosed, FailureReviewMerged, FailureReviewChanged, FailureReviewLookup, FailureReviewPermission:
		return true
	}
	return f.DescriptionRefused()
}

func (f Failure) Reason() string { return failureReasons[f] }

// Derive legacy reasons on read, never by changing the evidence used for exact finish retries.
func (job Snapshot) Failure() Failure {
	if job.Status != StatusFailed {
		return ""
	}
	if e := job.Verification; e != nil {
		if e.Failure.Reason() != "" {
			return e.Failure
		}
		if slices.Contains(e.Limitations, LimitationSandboxUnavailable) {
			return FailureSandbox
		}
		for _, check := range e.Checks {
			if check.Outcome == VerificationFailed {
				return FailureChecks
			}
		}
	}
	return FailureUnknown
}
