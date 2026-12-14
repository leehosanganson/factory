package restjobs

import "testing"

func TestThreadCheckDerivesTheBoardWarning(t *testing.T) {
	passed := VerificationCheck{Name: "tests", Outcome: VerificationPassed}
	failed := VerificationCheck{Name: "tests", Outcome: VerificationFailed}
	tests := []struct {
		name     string
		status   ThreadStatus
		job      Status
		evidence *VerificationEvidence
		want     string
	}{
		{name: "no checks ran", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}, want: ThreadCheckNotChecked},
		{name: "no evidence at all", status: ThreadStatusDone, job: StatusSucceeded, want: ThreadCheckNotChecked},
		{name: "owner chose no checks", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationChecksChosenNone}}, want: ""},
		{name: "a check failed", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{passed, failed}}, want: ThreadCheckFailed},
		{name: "a check did not finish", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{{Name: "lint", Outcome: VerificationNotCompleted}}}, want: ThreadCheckFailed},
		{name: "all checks passed", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{passed, passed}}, want: ""},
		{name: "notebook", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationNotebookChecksSkipped}}, want: ""},
		{name: "thread not finished", status: ThreadStatusInProgress, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}, want: ""},
		{name: "latest job failed", status: ThreadStatusDone, job: StatusFailed, evidence: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			jobs := []Snapshot{{Status: StatusSucceeded, Verification: &VerificationEvidence{Checks: []VerificationCheck{failed}}}, {Status: test.job, Verification: test.evidence}}
			if got := ThreadCheck(jobs, test.status); got != test.want {
				t.Fatalf("ThreadCheck = %q, want %q", got, test.want)
			}
		})
	}
	if got := ThreadCheck(nil, ThreadStatusDone); got != "" {
		t.Fatalf("ThreadCheck with no Jobs = %q, want empty", got)
	}
}
