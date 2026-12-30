package restjobs

import "slices"

// Failure is a closed set. Only the Controller supplies the words shown on tickets.
type Failure string

const (
	FailureAlreadyClosed    Failure = "already_closed"
	FailureAlreadyMerged    Failure = "already_merged"
	FailureReviewClosed     Failure = "review_closed"
	FailureReviewMerged     Failure = "review_merged"
	FailureReviewMoved      Failure = "review_moved"
	FailureReviewConflict   Failure = "review_conflict"
	FailureReviewChanged    Failure = "review_changed"
	FailureReviewLookup     Failure = "review_lookup"
	FailureReviewPermission Failure = "review_permission"
	FailureReviewHistory    Failure = "review_history"
	FailureReviewLocal      Failure = "review_local"
	FailureReviewFetch      Failure = "review_fetch"
	FailureUpdateWorker     Failure = "update_worker"
	FailureNoChanges        Failure = "no_changes"
	FailureTimeout          Failure = "timeout"
	FailureChecks           Failure = "checks"
	FailureStart            Failure = "start"
	FailureService          Failure = "service"
	FailureSave             Failure = "save"
	FailurePublish          Failure = "publish"
	FailureSecret           Failure = "secret"
	FailurePushRefused      Failure = "push_refused"
	FailureWorkspace        Failure = "workspace"
	FailureWorker           Failure = "worker_lost"
	FailureSandbox          Failure = "sandbox"
	FailureAccess           Failure = "access"
	FailureUnknown          Failure = "unknown"
)

var failureReasons = map[Failure]string{
	FailureAlreadyClosed:    "Closed",
	FailureAlreadyMerged:    "Merged",
	FailureReviewClosed:     "The pull request is closed.",
	FailureReviewMerged:     "The pull request was merged.",
	FailureReviewMoved:      "Project changed again.",
	FailureReviewConflict:   "Unresolved conflict. Check the file before trying again.",
	FailureReviewChanged:    "The pull request changed. Review it on GitHub.",
	FailureReviewLookup:     "Could not check pull request. Check GitHub access.",
	FailureReviewPermission: "GitHub denied access. Check permissions.",
	FailureReviewHistory:    "The branch no longer contains the reviewed commit. Check its history on GitHub.",
	FailureReviewLocal:      "This computer has work that could be lost. Check its saved copy.",
	FailureReviewFetch:      "Could not check pull request. Check GitHub access.",
	FailureUpdateWorker:     "This computer needs an update.",
	FailureNoChanges:        "The agent finished without changing any files, so there is no pull request.",
	FailureTimeout:          "The run reached its time limit.",
	FailureChecks:           "A check failed.",
	FailureStart:            "The agent could not start.",
	FailureService:          "The AI service refused the request or ran out of quota.",
	FailureSave:             "Factory could not save the result.",
	FailurePublish:          "Factory could not confirm that the changes were published.",
	FailureSecret:           "Factory found a possible secret and did not send the work.",
	FailurePushRefused:      "The provider refused the push.",
	FailureWorkspace:        "Factory could not open the project folder or repository. The log of Factory's helper may say why.",
	FailureWorker:           "Factory lost contact with its helper, the program that runs the agents.",
	FailureSandbox:          "The sandbox or AI service was unavailable.",
	FailureAccess:           "The person this run was for can no longer open this project.",
	FailureUnknown:          "Factory does not know why this run failed.",
}

// PublicationRefused means the Worker knows it made no provider write.
func (f Failure) PublicationRefused() bool {
	switch f {
	case FailureReviewMoved, FailurePushRefused, FailureReviewClosed, FailureReviewMerged, FailureReviewChanged, FailureReviewLookup, FailureReviewPermission:
		return true
	}
	return false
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
