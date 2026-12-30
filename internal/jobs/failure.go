package restjobs

import "slices"

// Failure is a closed set. Only the Controller supplies the words shown on tickets.
type Failure string

const (
	FailureNoChanges          Failure = "no_changes"
	FailureTimeout            Failure = "timeout"
	FailureChecks             Failure = "checks"
	FailureStart              Failure = "start"
	FailureService            Failure = "service"
	FailureSave               Failure = "save"
	FailurePublish            Failure = "publish"
	FailureSecret             Failure = "secret"
	FailurePushRefused        Failure = "push_refused"
	FailureWorkflowPermission Failure = "workflow_permission"
	FailureNotFound           Failure = "publication_missing"
	FailureWorkspace          Failure = "workspace"
	FailureWorker             Failure = "worker_lost"
	FailureSandbox            Failure = "sandbox"
	FailureAccess             Failure = "access"
	FailureUnknown            Failure = "unknown"
)

var failureReasons = map[Failure]string{
	FailureNoChanges:          "The agent finished without changing any files, so there is no pull request.",
	FailureTimeout:            "The run reached its time limit.",
	FailureChecks:             "A check failed.",
	FailureStart:              "The agent could not start.",
	FailureService:            "The AI service refused the request or ran out of quota.",
	FailureSave:               "Factory could not save the result.",
	FailurePublish:            "Factory could not confirm that the changes were published.",
	FailureSecret:             "Factory found a possible secret and did not send the work.",
	FailurePushRefused:        "The provider refused the push.",
	FailureNotFound:           "Factory could not find the request on the provider.",
	FailureWorkflowPermission: "GitHub does not let Factory change workflow files. Allow Workflows for the GitHub app or token, or download the change.",
	FailureWorkspace:          "Factory could not open the project folder or repository. The log of Factory's helper may say why.",
	FailureWorker:             "Factory lost contact with its helper, the program that runs the agents.",
	FailureSandbox:            "The sandbox or AI service was unavailable.",
	FailureAccess:             "The person this run was for can no longer open this project.",
	FailureUnknown:            "Factory does not know why this run failed.",
}

func (f Failure) PushRefused() bool {
	return f == FailurePushRefused || f == FailureWorkflowPermission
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
