package restapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestOperatorJobDetailHidesAgentQuestion(t *testing.T) {
	question := "Keep the old grammar for the other operator?"
	job := restjobs.Snapshot{ID: "job-op", Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Limitations: []string{}, AwaitingAnswer: &restjobs.AwaitingAnswer{Question: question}}}
	recorder := httptest.NewRecorder()
	handler := &Handler{}
	handler.writeDashboardJob(recorder, context.Background(), job, "")
	if strings.Contains(recorder.Body.String(), question) {
		t.Fatalf("operator job detail exposed the owner's question: %s", recorder.Body.String())
	}
}

func TestThreadSummaryQueuedIsOwnerOnly(t *testing.T) {
	summaries := []restjobs.ThreadSummary{{ID: "thread-1", Submitter: "alice", Status: restjobs.ThreadStatusInProgress, Queued: true}}
	owner := (&Handler{}).projectDashboardThreadSummaries(summaries, "alice")
	if len(owner) != 1 || !owner[0].Queued {
		t.Fatalf("owner projection = %+v; want queued", owner)
	}
	encoded, err := json.Marshal(owner[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"queued":true`) {
		t.Fatalf("owner JSON lacks queued flag: %s", encoded)
	}
	other := (&Handler{}).projectDashboardThreadSummaries(summaries, "bob")
	if len(other) != 1 || other[0].Queued {
		t.Fatalf("other projection = %+v; want no queued flag", other)
	}
}
