package restapi

import (
	"context"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestThreadCardProjection(t *testing.T) {
	for _, tc := range []struct {
		status                        restjobs.Status
		agent, label, outcome, reason string
	}{
		{restjobs.StatusFailed, "pi", "Pi", "failed", "Sandbox or AI service unavailable"},
		{restjobs.StatusCanceled, "retired-id", "", "stopped", ""},
		{restjobs.StatusSucceeded, "", "", "", ""},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			manager := newTestManager(t, managerConfig(4, 8, 8))
			_, _, err := manager.AdmitThreadAs("card", "alice", restjobs.Request{Repository: "widget", Task: "private task", Agent: tc.agent})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
			if err != nil {
				t.Fatal(err)
			}
			if tc.status == restjobs.StatusFailed {
				evidence := restjobs.VerificationEvidence{Limitations: []string{restjobs.LimitationSandboxUnavailable}}
				if err := manager.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
					t.Fatal(err)
				}
			}
			if err := manager.FinishAttempt(claim.Attempt, tc.status); err != nil {
				t.Fatal(err)
			}
			page, err := manager.ListThreads(context.Background(), 0, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			h := &Handler{}
			testChoosableAgents(h, "pi")
			for _, viewer := range []string{"alice", "bob"} {
				if listed := h.projectDashboardThreadSummaries(page.Threads, viewer)[0]; viewer != "alice" && listed.Project != "" {
					t.Errorf("dashboard listing shows project %q to a non-owner", listed.Project)
				}
				snapshot, err := manager.GetThread(page.Threads[0].ID)
				if err != nil {
					t.Fatal(err)
				}
				detail := h.projectDashboardThread(snapshot, viewer)
				for _, row := range []dashboardThreadResponse{h.projectDashboardThreadSummaries(page.Threads, viewer)[0], h.projectTeammateThreadRow(page.Threads[0], viewer).dashboardThreadResponse, detail} {
					if row.Outcome != tc.outcome {
						t.Errorf("outcome = %q, want %q", row.Outcome, tc.outcome)
					}
					if viewer == "alice" {
						if row.Agent != tc.agent || row.FailureReason != tc.reason || row.Project != "widget" {
							t.Errorf("owner row: %+v", row)
						}
					} else if row.Agent != tc.label || row.FailureReason != "" || row.Title != "private task" {
						t.Errorf("redacted row: %+v", row)
					}
				}
			}
		})
	}
}
