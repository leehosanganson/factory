package restapi

import (
	"net/http"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestTicketStepAssignment(t *testing.T) {
	h, m := ticketHandler(t)
	created := createTicket(t, h, "pair-ticket", `{"repository":"widget","task":"Make the page","start":false,"owner":"bob"}`)
	path := "/v1/threads/" + created.Thread.ID + "/agent"
	res := keyedRequest(h, http.MethodPut, path, `{"agent":"codex","checker":"claude"}`, namedPrincipalToken("bob"), "")
	if res.Code != 400 || !strings.Contains(res.Body.String(), "Idempotency-Key") {
		t.Errorf("keyless assignment: %d %s", res.Code, res.Body.String())
	}
	for _, body := range []string{`{"agent":"codex","checker":"codex"}`, `{"agent":"codex","checker":"missing"}`, `{"agent":"codex","checker":null}`, `{"agent":"automatic","checker":"claude"}`, `{"agent":"codex","checker":"claude","start":false}`} {
		res := keyedRequest(h, http.MethodPut, path, body, namedPrincipalToken("bob"), "assign")
		if res.Code != 400 {
			t.Fatalf("%s: %d", body, res.Code)
		}
	}
	if n, err := jobCount(m); n != 0 || err != nil {
		t.Fatalf("unexpected runs: %d %v", n, err)
	}
}

func TestTicketStepWait(t *testing.T) {
	h, _ := ticketHandler(t)
	snap := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "check", Request: restjobs.Request{Repository: "widget"}, Status: restjobs.StatusQueued}}, Steps: []restjobs.TicketStep{{JobID: "check", Agent: "tester", Kind: "check", State: restjobs.StatusQueued}}}
	worker := workerIsolation{seen: h.now(), ticketSteps: true, offer: &workerOffer{agents: []string{"tester"}, projects: []string{"other"}}}
	h.harness.isolation = map[string]workerIsolation{"second": worker}
	if got := h.projectDashboardThread(snap, "alice").Steps[0].WaitReason; got == "" {
		t.Error("wrong project counted as eligible")
	}
	worker.offer.projects = []string{"widget"}
	if got := h.projectDashboardThread(snap, "alice").Steps[0].WaitReason; got != "" {
		t.Errorf("unexpected wait: %s", got)
	}
}

func TestTicketStepApproval(t *testing.T) {
	h, _ := ticketHandler(t)
	outcome := githubOutcome(strings.Repeat("a", 40))
	report := &restjobs.CheckReport{Answer: "good", Commit: outcome.Commit}
	thread := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "build", Status: restjobs.StatusSucceeded, Provider: &outcome}, {ID: "check", Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Reply: "Looks good"}}}, Steps: []restjobs.TicketStep{{JobID: "check", Kind: "check", Report: report}}}
	if pr := h.mergeTarget(thread); pr == nil || pr.ID != "build" {
		t.Fatal("check hid the original pull request")
	}
	if len(h.projectDashboardThread(thread, "alice").Steps) != 1 || len(h.projectDashboardThread(thread, "bob").Steps) != 0 {
		t.Fatal("report visibility")
	}
	markCheckedHead(thread.Steps, "check", report.Commit)
	if report.Stale {
		t.Fatal("unchanged report is stale")
	}
	markCheckedHead(thread.Steps, "check", strings.Repeat("b", 40))
	if !report.Stale {
		t.Fatal("proof ignored new commit")
	}
	if h.mergeTarget(thread) != nil {
		t.Fatal("stale report offered for merge")
	}
}
