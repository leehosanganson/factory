package restapi

import (
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestRemoteEvidenceCheckDescriptionIsOptionalAndBounded(t *testing.T) {
	cases := []struct {
		name        string
		description string
		valid       bool
	}{
		{name: "omitted by an older Worker", description: "", valid: true},
		{name: "command at the bound", description: strings.Repeat("x", restjobs.MaxVerificationDescriptionBytes), valid: true},
		{name: "command over the bound", description: strings.Repeat("x", restjobs.MaxVerificationDescriptionBytes+1), valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evidence := restjobs.VerificationEvidence{
				Checks:      []restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationPassed, Description: tc.description}},
				Limitations: []string{},
			}
			if got := validRemoteEvidence(evidence); got != tc.valid {
				t.Fatalf("validRemoteEvidence(description %d bytes) = %v, want %v", len(tc.description), got, tc.valid)
			}
		})
	}
}

func TestCheckDescriptionReachesOnlyOperatorViews(t *testing.T) {
	job := restjobs.Snapshot{
		Status: restjobs.StatusSucceeded,
		Verification: &restjobs.VerificationEvidence{
			Checks: []restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationPassed, Description: "npm test"}},
		},
	}

	submitter := terminalVerification(job)
	if submitter == nil || len(submitter.Checks) != 1 || submitter.Checks[0].Name != "check-01" || submitter.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("submitter view = %+v, want the check name and outcome", submitter)
	}
	if submitter.Checks[0].Description != "" {
		t.Fatalf("submitter view carries description %q", submitter.Checks[0].Description)
	}
	if job.Verification.Checks[0].Description != "npm test" {
		t.Fatal("projecting for a submitter changed the stored evidence")
	}

	operator := operatorTerminalVerification(job)
	if operator == nil || operator.Checks[0].Description != "npm test" {
		t.Fatalf("operator view = %+v, want the description", operator)
	}
}
