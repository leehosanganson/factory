package restjobs

import "testing"

// A Thread's result is its newest succeeded Job with a pull request or changed files, as the request page's delivery line names it.
func TestThreadSummaryResultIsTheNewestDeliveredChange(t *testing.T) {
	changed := &VerificationEvidence{Changes: []ChangedFile{{Path: "footer.html", Added: 1}}}
	published := &ProviderOutcome{URL: "https://github.com/example/site/pull/3", Number: 3}
	cases := []struct {
		name       string
		jobs       []Snapshot
		wantResult string
		wantPR     int
	}{
		{name: "no jobs", jobs: nil},
		{name: "succeeded with nothing to deliver", jobs: []Snapshot{{ID: "a", Status: StatusSucceeded}}},
		{name: "failed with changes", jobs: []Snapshot{{ID: "a", Status: StatusFailed, Verification: changed}}},
		{name: "pull request", jobs: []Snapshot{{ID: "a", Status: StatusSucceeded, Provider: published, Verification: changed}}, wantResult: "a", wantPR: 3},
		{name: "a later reply with no change keeps the pull request", jobs: []Snapshot{{ID: "a", Status: StatusSucceeded, Provider: published}, {ID: "b", Status: StatusSucceeded}}, wantResult: "a", wantPR: 3},
		{name: "a later change without a pull request is the result", jobs: []Snapshot{{ID: "a", Status: StatusSucceeded, Provider: published}, {ID: "b", Status: StatusSucceeded, Verification: changed}}, wantResult: "b"},
		{name: "a later failed change does not count", jobs: []Snapshot{{ID: "a", Status: StatusSucceeded, Verification: changed}, {ID: "b", Status: StatusFailed, Verification: changed}}, wantResult: "a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			summary := threadSummary(ThreadSnapshot{Thread: Thread{ID: "thread", Status: ThreadStatusDone}, Jobs: tc.jobs})
			gotResult := ""
			if summary.Result != nil {
				gotResult = summary.Result.ID
			}
			gotPR := 0
			if summary.PullRequest != nil {
				gotPR = summary.PullRequest.Number
			}
			if gotResult != tc.wantResult || gotPR != tc.wantPR {
				t.Fatalf("result = %q, pull request = %d; want %q, %d", gotResult, gotPR, tc.wantResult, tc.wantPR)
			}
		})
	}
}
