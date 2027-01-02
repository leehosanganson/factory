package runtime

import (
	"context"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestConfiguredCheckEvidenceDescribesTheCommand(t *testing.T) {
	plan := configuredCheckPlan([][]string{{"npm", "test"}, {"go", "test", "./..."}})
	evidence := plan.evidence()
	if len(evidence.Checks) != 2 || evidence.Checks[0].Description != "npm test" || evidence.Checks[1].Description != "go test ./..." {
		t.Fatalf("configured check descriptions = %+v, want the commands", evidence.Checks)
	}
}

func TestDetectedAndWebsiteChecksSendNoDescription(t *testing.T) {
	plan := remoteCheckPlan{checks: []remoteCheck{
		{Name: restjobs.VerificationCheckTests, Argv: []string{"go", "test", "./..."}, Advisory: true},
		{Name: restjobs.VerificationCheckWebsite, Website: true},
	}}
	for _, check := range plan.evidence().Checks {
		if check.Description != "" {
			t.Fatalf("check %q sends description %q; want none", check.Name, check.Description)
		}
	}
}

func TestCheckDescriptionIsBoundedAndPlain(t *testing.T) {
	if got := checkDescription([]string{"make", "test\nrm -rf x"}); got != "make test rm -rf x" {
		t.Fatalf("control characters = %q, want them replaced by spaces", got)
	}
	long := []string{strings.Repeat("é", restjobs.MaxVerificationDescriptionBytes)}
	got := checkDescription(long)
	if len(got) > restjobs.MaxVerificationDescriptionBytes || !strings.HasPrefix(long[0], got) {
		t.Fatalf("long description has %d bytes, want at most %d and a prefix of the command", len(got), restjobs.MaxVerificationDescriptionBytes)
	}
	if !validDescriptionForTest(got) {
		t.Fatalf("bounded description %q is not valid evidence", got)
	}
}

func TestRunRemoteCheckPlanKeepsDescriptionWithOutcome(t *testing.T) {
	plan := configuredCheckPlan([][]string{{"true"}})
	evidence, err := runRemoteCheckPlan(context.Background(), t.TempDir(), plan, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence.Checks) != 1 || evidence.Checks[0].Outcome != restjobs.VerificationPassed || evidence.Checks[0].Description != "true" {
		t.Fatalf("evidence = %+v, want the passed check with its description", evidence.Checks)
	}
}

func validDescriptionForTest(description string) bool {
	return restjobs.ValidVerificationChecks([]restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationPassed, Description: description}})
}
