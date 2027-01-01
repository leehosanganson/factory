package restapi

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// report sends the Worker's result with a failure reason for the current validation.
func (f *harnessFixture) report(result, reason string) {
	f.t.Helper()
	s := testAgentFor(f.h).settings
	body := fmt.Sprintf(`{"worker_id":"worker-1","boot_id":"boot-1","revision":%d,"validation":%d,"result":%q,"reason":%q}`, s.Revision, s.Validation, result, reason)
	if code := remoteRequest(f.h, "/v1/worker/harness", body, remoteTestSecret).Code; code != 200 {
		f.t.Fatalf("worker report: status %d", code)
	}
}

func newClockFixture(t *testing.T) (*harnessFixture, *time.Time) {
	t.Helper()
	f := newHarnessFixture(t, filepath.Join(t.TempDir(), "harness-settings.json"))
	now := time.Now()
	f.h.now = func() time.Time { return now }
	f.confirmModel()
	return f, &now
}

func TestOneFailedRunRechecksTheAgentInsteadOfRemovingIt(t *testing.T) {
	f, _ := newClockFixture(t)
	f.report("execution_failed", "")
	if f.h.CanExecute() || testAgentFor(f.h).settings.Status != "pending" {
		t.Fatalf("a failed run must be followed by a check before more work: %+v", testAgentFor(f.h).settings)
	}
	f.report("passed", "")
	if !f.h.CanExecute() {
		t.Fatalf("the agent did not come back after a passing check: %+v", testAgentFor(f.h).settings)
	}
}

func TestPassingCheckFailureIsRetriedUntilTheAgentIsBack(t *testing.T) {
	for _, reason := range []string{"timeout", "provider_unreachable", "quota_exhausted", "unknown"} {
		t.Run(reason, func(t *testing.T) {
			f, now := newClockFixture(t)
			f.report("execution_failed", "")
			f.report("failed", reason)
			validation := testAgentFor(f.h).settings.Validation
			// The Worker repeats its result every two seconds; that alone starts no check.
			*now = now.Add(2 * time.Second)
			f.report("failed", reason)
			if got := testAgentFor(f.h).settings; got.Status != "failed" || got.Validation != validation || f.h.CanExecute() {
				t.Fatalf("a check was repeated without a pause: %+v", got)
			}
			*now = now.Add(time.Minute)
			f.report("failed", reason)
			if got := testAgentFor(f.h).settings; got.Status != "pending" || got.Validation == validation {
				t.Fatalf("the agent was not checked again: %+v", got)
			}
			f.report("passed", "")
			if !f.h.CanExecute() {
				t.Fatal("the agent did not come back")
			}
		})
	}
}

func TestAgentChecksAreBounded(t *testing.T) {
	f, now := newClockFixture(t)
	f.report("execution_failed", "")
	started := 0
	last := testAgentFor(f.h).settings.Validation
	for range 1000 {
		f.report("failed", "timeout")
		if v := testAgentFor(f.h).settings.Validation; v != last {
			last, started = v, started+1
		}
		*now = now.Add(10 * time.Minute)
	}
	if started != len(agentRecheckDelays) {
		t.Fatalf("started %d more checks, want %d", started, len(agentRecheckDelays))
	}
	restarted := newHarnessFixture(t, f.file)
	if got := testAgentFor(restarted.h).settings.Status; got != "unvalidated" {
		t.Fatalf("an agent that never came back is still confirmed: %s", got)
	}
}

func TestLastingAgentProblemKeepsItOut(t *testing.T) {
	for _, reason := range []string{"authentication_rejected", "credentials_unavailable", "model_unavailable", "unknown_provider"} {
		t.Run(reason, func(t *testing.T) {
			f, now := newClockFixture(t)
			f.report("execution_failed", "")
			f.report("failed", reason)
			*now = now.Add(2 * time.Hour)
			f.report("failed", reason)
			if got := testAgentFor(f.h).settings; got.Status != "failed" || got.FailureReason != reason || f.h.CanExecute() {
				t.Fatalf("a lasting problem must keep the agent out: %+v", got)
			}
		})
	}
}

func TestRestartDuringARecheckKeepsTheConfirmation(t *testing.T) {
	f, _ := newClockFixture(t)
	f.report("execution_failed", "")
	f.report("failed", "timeout")
	// Saving another agent's choice writes the whole file.
	f.h.harness.mu.Lock()
	err := f.h.saveHarnessLocked()
	f.h.harness.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	restarted := newHarnessFixture(t, f.file)
	if got := testAgentFor(restarted.h).settings.Status; got != "pending" {
		t.Fatalf("status after restart = %s, want pending", got)
	}
	restarted.report("passed", "")
	if !restarted.h.CanExecute() {
		t.Fatal("the agent did not come back after the restart")
	}
}

func TestStaleRunFailureDoesNotCancelARunningCheck(t *testing.T) {
	f, _ := newClockFixture(t)
	f.report("execution_failed", "")
	f.report("execution_failed", "")
	f.report("passed", "")
	if !f.h.CanExecute() {
		t.Fatalf("a late run failure stopped the check: %+v", testAgentFor(f.h).settings)
	}
}

// recoveryHandler is a handler with one confirmed agent that is being checked
// again, as in the first seconds after a restart: no Worker has reported yet.
func recoveryHandler(t *testing.T) *Handler {
	t.Helper()
	h := newTestHandler(t, newAgentChoiceManager(t), func() bool { return true })
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "harness-settings.json")
	h.config.RequireWorkerReadiness = true
	testChoosableAgents(h, "claude")
	agent := h.harness.agents["claude"]
	agent.settings = HarnessSettings{Revision: 1, Provider: "anthropic", Model: "sonnet"}
	h.harness.mu.Lock()
	h.startRevalidationLocked(agent)
	h.harness.mu.Unlock()
	return h
}

func TestQueuedTicketSaysTheAgentIsNotAvailable(t *testing.T) {
	h := recoveryHandler(t)
	manager := h.manager.(*restjobs.LocalManager)
	for key, tc := range map[string]struct{ agent, want string }{
		"named": {"claude", "Claude Code is not available right now. This starts when it is back."},
		"any":   {"", "No agent is available right now. This starts when one is back."},
	} {
		created, _, err := manager.AdmitThreadAs(key, "alice", restjobs.Request{Repository: "widget", Task: "Wait", Agent: tc.agent})
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := manager.GetThread(created.Thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		summaries := []restjobs.ThreadSummary{restjobs.SummarizeThread(snapshot)}
		if got := h.projectDashboardThreadSummaries(summaries, "alice")[0].Waiting; got != tc.want {
			t.Errorf("%s: board row = %q, want %q", key, got, tc.want)
		}
		if got := h.projectDashboardThread(snapshot, "alice").Waiting; got != tc.want {
			t.Errorf("%s: detail row = %q, want %q", key, got, tc.want)
		}
		if got := projectSubmitterDashboardJob(snapshot.Jobs[0], h.agentStatuses()).Waiting; got != tc.want {
			t.Errorf("%s: run = %q, want %q", key, got, tc.want)
		}
		if got := h.projectDashboardThreadSummaries(summaries, "bob")[0].Waiting; got != "" {
			t.Errorf("%s: another person sees %q", key, got)
		}
	}
}
