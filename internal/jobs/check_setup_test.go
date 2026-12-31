package restjobs

import (
	"fmt"
	"testing"
)

func TestCheckSetupFollowsWorkerAcrossBoots(t *testing.T) {
	store := postgresTicketStore(t)
	ctx := t.Context()
	sequence := 0
	finish := func(worker string, check VerificationCheck) string {
		t.Helper()
		sequence++
		id := fmt.Sprintf("setup-%d", sequence)
		job, _, err := store.Admit(id, Request{Repository: "widget", Task: id})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimRemoteAttempt(ctx, "claim-"+id, worker, "boot-"+id, []string{"widget"}, false)
		if err != nil || claim.Job.ID != job.ID {
			t.Fatalf("claim: %v", err)
		}
		check.Name = "tests"
		if err := store.FinishRemoteAttempt(claim.Attempt, StatusSucceeded, VerificationEvidence{Checks: []VerificationCheck{check}, Limitations: []string{}}); err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	missing := CheckSetup{Program: "cmp", Environment: "sandbox"}
	old := CheckSetup{Program: "go", Environment: "sandbox", Installed: "1.26.11", Minimum: "1.26.12"}
	failure := VerificationCheck{Outcome: VerificationFailed, Setup: &missing, Output: "original output"}
	first := finish("spruce", failure)
	finish("spruce", failure)
	finish("spruce", VerificationCheck{Outcome: VerificationFailed, Setup: &old})
	lower := CheckSetup{Program: "go", Environment: "sandbox", Installed: "1.26.9", Minimum: "1.26.10"}
	finish("spruce", VerificationCheck{Outcome: VerificationFailed, Setup: &lower})
	pass := func(worker string, setup CheckSetup) {
		finish(worker, VerificationCheck{Outcome: VerificationPassed, Confirmed: &[]CheckSetup{setup}})
	}
	pass("pine", missing)
	pass("spruce", CheckSetup{Program: "cmp", Environment: "host"})
	pass("spruce", CheckSetup{Program: "go", Environment: "sandbox", Installed: "1.26.11"})
	finish("spruce", VerificationCheck{Outcome: VerificationPassed})
	finish("spruce", VerificationCheck{Outcome: VerificationNotCompleted})
	problems, err := store.ProjectCheckProblems(ctx)
	if err != nil || len(problems["spruce"]) != 2 {
		t.Fatalf("problems: %v %v", problems, err)
	}
	pass("spruce", missing)
	problems, err = store.ProjectCheckProblems(ctx)
	if err != nil || len(problems["spruce"]) != 1 || problems["spruce"][0].Minimum != old.Minimum || problems["spruce"][0].Installed != lower.Installed {
		t.Fatalf("remaining: %v %v", problems, err)
	}
	original, err := store.Get(first)
	if err != nil || original.Verification.Checks[0].Output != failure.Output || *original.Verification.Checks[0].Setup != missing {
		t.Fatalf("original changed: %v", err)
	}
	absent := CheckSetup{Program: "go", Environment: "sandbox"}
	finish("spruce", VerificationCheck{Outcome: VerificationFailed, Setup: &absent})
	if current, err := store.ProjectCheckProblems(ctx); err != nil || len(current["spruce"]) != 1 || current["spruce"][0] != absent {
		t.Fatalf("missing Go: %v %v", current, err)
	}
	pass("spruce", CheckSetup{Program: "go", Environment: "sandbox", Installed: "1.26.11"})
	if current, err := store.ProjectCheckProblems(ctx); err != nil || len(current["spruce"]) != 1 || current["spruce"][0] != old {
		t.Fatalf("reinstalled Go still too old: %v %v", current, err)
	}
	pass("spruce", CheckSetup{Program: "go", Environment: "sandbox", Installed: "1.26.12"})
	if left, err := store.ProjectCheckProblems(ctx); err != nil || len(left) != 0 {
		t.Fatalf("left: %v %v", left, err)
	}
}
