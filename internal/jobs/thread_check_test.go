package restjobs

import "testing"

func TestThreadCheckPreservesResultsAcrossUnchangedReplies(t *testing.T) {
	reply := Snapshot{Status: StatusSucceeded, Verification: &VerificationEvidence{Limitations: []string{LimitationNoProjectFilesChanged}}}
	failed := Snapshot{Status: StatusSucceeded, Verification: &VerificationEvidence{Checks: []VerificationCheck{{Name: "tests", Outcome: VerificationFailed}}}}
	passed := Snapshot{Status: StatusSucceeded, Verification: &VerificationEvidence{Checks: []VerificationCheck{{Name: "tests", Outcome: VerificationPassed}, {Name: "lint", Outcome: VerificationPassed}}}}
	unchecked := Snapshot{Status: StatusSucceeded, Verification: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}}
	brokenReply := Snapshot{Status: StatusFailed, Verification: &VerificationEvidence{Failure: FailureTimeout}}
	brokenEdit := Snapshot{Status: StatusFailed, Verification: &VerificationEvidence{Changes: []ChangedFile{{Path: "changed.txt"}}}}
	for _, test := range []struct {
		name  string
		jobs  []Snapshot
		want  string
		count int
	}{
		{"only replies", []Snapshot{reply, reply}, "", 0},
		{"failure", []Snapshot{failed, reply, reply}, ThreadCheckFailed, 0},
		{"failed explanation", []Snapshot{failed, brokenReply, reply}, ThreadCheckFailed, 0},
		{"canceled explanation", []Snapshot{unchecked, {Status: StatusCanceled}, reply}, ThreadCheckNotChecked, 0},
		{"failed edit", []Snapshot{failed, brokenEdit, reply}, "", 0},
		{"latest attempt failed", []Snapshot{failed, brokenReply}, "", 0},
		{"missing checks", []Snapshot{failed, unchecked, reply}, ThreadCheckNotChecked, 0},
		{"new results", []Snapshot{failed, reply, passed}, ThreadCheckPassed, 2},
		{"pass count", []Snapshot{passed, reply}, ThreadCheckPassed, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, count := ThreadCheck(test.jobs, ThreadStatusDone); got != test.want || count != test.count {
				t.Fatalf("ThreadCheck = %q, %d, want %q, %d", got, count, test.want, test.count)
			}
		})
	}
}

func TestThreadCheckDerivesTheBoardCheckState(t *testing.T) {
	passed := VerificationCheck{Name: "tests", Outcome: VerificationPassed}
	failed := VerificationCheck{Name: "tests", Outcome: VerificationFailed}
	tests := []struct {
		name      string
		status    ThreadStatus
		job       Status
		evidence  *VerificationEvidence
		want      string
		wantCount int
	}{
		{name: "no checks ran", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}, want: ThreadCheckNotChecked},
		{name: "no evidence at all", status: ThreadStatusDone, job: StatusSucceeded, want: ThreadCheckNotChecked},
		{name: "owner chose no checks", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationChecksChosenNone}}, want: ""},
		{name: "a check failed", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{passed, failed}}, want: ThreadCheckFailed},
		{name: "a check did not finish", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{{Name: "lint", Outcome: VerificationNotCompleted}}}, want: ThreadCheckFailed},
		{name: "one check passed", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{passed}}, want: ThreadCheckPassed, wantCount: 1},
		{name: "all three checks passed", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{passed, {Name: "lint", Outcome: VerificationPassed}, {Name: "vet", Outcome: VerificationPassed}}}, want: ThreadCheckPassed, wantCount: 3},
		{name: "notebook", status: ThreadStatusDone, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationNotebookChecksSkipped}}, want: ""},
		{name: "thread not finished", status: ThreadStatusInProgress, job: StatusSucceeded, evidence: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}, want: ""},
		{name: "unfinished thread whose checks passed", status: ThreadStatusInProgress, job: StatusSucceeded, evidence: &VerificationEvidence{Checks: []VerificationCheck{passed}}, want: ""},
		{name: "latest job failed", status: ThreadStatusDone, job: StatusFailed, evidence: &VerificationEvidence{Limitations: []string{LimitationNoProjectChecksFound}}, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			jobs := []Snapshot{{Status: StatusSucceeded, Verification: &VerificationEvidence{Checks: []VerificationCheck{failed}}}, {Status: test.job, Verification: test.evidence}}
			if got, count := ThreadCheck(jobs, test.status); got != test.want || count != test.wantCount {
				t.Fatalf("ThreadCheck = %q, %d, want %q, %d", got, count, test.want, test.wantCount)
			}
		})
	}
	if got, count := ThreadCheck(nil, ThreadStatusDone); got != "" || count != 0 {
		t.Fatalf("ThreadCheck with no Jobs = %q, %d, want empty", got, count)
	}
}
