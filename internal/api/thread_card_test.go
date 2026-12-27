package restapi

import (
	"context"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestLatestRunLabelDoesNotOverridePin(t *testing.T) {
	h := &Handler{config: Config{People: []Person{{ID: "bob", Name: "Bob", Role: "submitter"}}}}
	testChoosableAgents(h, "pi", "codex")
	for _, pin := range []struct{ owner, agent string }{{}, {owner: "bob"}, {agent: "pi"}} {
		snapshot := restjobs.ThreadSnapshot{Thread: restjobs.Thread{ID: "sample", Submitter: "alice", Owner: pin.owner, Agent: pin.agent}, Jobs: []restjobs.Snapshot{{ID: "one", Status: restjobs.StatusRunning, ClaimedAgent: "codex", Request: restjobs.Request{Agent: "pi"}}}}
		row := h.projectDashboardThread(snapshot, "alice")
		if row.RunAgent != "Codex" || row.Owner != pin.owner || row.AssignedAgent != pin.agent {
			t.Fatal(row)
		}
		snapshot.Jobs[0].ClaimedAgent = ""
		if got := h.projectDashboardThread(snapshot, "carol"); got.RunAgent != "Pi" {
			t.Fatal(got)
		}
	}
}

func TestThreadCardProjection(t *testing.T) {
	for _, tc := range []struct {
		status                        restjobs.Status
		agent, label, outcome, reason string
	}{
		{restjobs.StatusFailed, "pi", "Pi", "failed", "The sandbox or AI service was unavailable."},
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
				for _, row := range []dashboardThreadResponse{h.projectDashboardThreadSummaries(page.Threads, viewer)[0], h.projectTeammateThreadRow(page.Threads[0], viewer, "").dashboardThreadResponse, detail} {
					if row.RunAgent != tc.label || row.AssignedAgent != "" {
						t.Errorf("run must not change the saved assignment: %+v", row)
					}
					if row.Outcome != tc.outcome {
						t.Errorf("outcome = %q, want %q", row.Outcome, tc.outcome)
					}
					if viewer == "alice" {
						if row.Agent != tc.agent || row.FailureReason != tc.reason || row.Project != "widget" {
							t.Errorf("owner row: %+v", row)
						}
					} else if row.Agent != tc.label || row.FailureReason != tc.reason || row.Title != "private task" {
						t.Errorf("redacted row: %+v", row)
					}
				}
			}
		})
	}
}
