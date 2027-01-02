package restapi

import (
	"encoding/json"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestNeedsAnswerAlertSaysRequestNeedsAnswerWithoutQuestion(t *testing.T) {
	handler := &Handler{}
	message := handler.alertForThread("alice", "00000000-0000-4000-8000-000000000009", "https://factory.example.test/ui/", true, true)
	if message.Title != "A ticket needs your answer" {
		t.Fatalf("alert title = %q; want the needs-answer wording", message.Title)
	}
	if strings.Contains(message.Title+message.Body, "private question") {
		t.Fatalf("alert exposed agent question: %+v", message)
	}
	finished := handler.alertForThread("alice", "00000000-0000-4000-8000-000000000009", "https://factory.example.test", false, true)
	if finished.Title == message.Title {
		t.Fatalf("finished alert reused needs-answer title: %+v", finished)
	}
}

func TestOwnerProjectionShowsQuestionOnlyForSucceededJobs(t *testing.T) {
	question := &restjobs.AwaitingAnswer{Question: "Keep the old grammar?"}
	asked := restjobs.Snapshot{ID: "job-1", Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Limitations: []string{}, AwaitingAnswer: question, Report: &restjobs.AgentReport{State: restjobs.ReportNeedsYou, Need: question.Question}}}
	projected := projectSubmitterDashboardJob(asked, nil)
	if projected.AwaitingAnswer == nil || projected.AwaitingAnswer.Question != "Keep the old grammar?" {
		t.Fatalf("owner projection = %+v; want the question", projected.AwaitingAnswer)
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"awaiting_answer":{"question":"Keep the old grammar?"}`) {
		t.Fatalf("owner JSON lacks the question: %s", encoded)
	}
	if verification := terminalVerification(asked); verification == nil || verification.AwaitingAnswer != nil || verification.Report != nil {
		t.Fatalf("terminal verification copy still carries the question: %+v", verification)
	}
	public, err := json.Marshal(asked)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(public), "Keep the old grammar?") {
		t.Fatalf("public snapshot JSON exposed the question: %s", public)
	}
}
