package restapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/jobs"
)

// A ticket shows the question of an earlier run while a later run in another line of work is finished, and the text of
// a run stays with the people who may read it.
func TestRunLinesInTheAnswer(t *testing.T) {
	asked := &restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which colour?"}}
	snapshot := restjobs.ThreadSnapshot{
		Thread: restjobs.Thread{ID: "t", Submitter: "alice", Owner: "bob", Status: restjobs.ThreadStatusNeedsAnswer},
		Jobs: []restjobs.Snapshot{
			{ID: "1", Line: "a", Submitter: "alice", Request: restjobs.Request{Agent: "painter"}, Status: restjobs.StatusSucceeded, Verification: asked},
			{ID: "2", Line: "b", Submitter: "bob", Request: restjobs.Request{Agent: "tester"}, Status: restjobs.StatusSucceeded},
		},
	}
	handler := &Handler{}
	// The creator and the current owner hold the ticket, and read its question today too. Others see that it is worked on.
	for _, reader := range []string{"alice", "bob"} {
		if got := handler.projectDashboardThread(snapshot, reader); got.Question != "Which colour?" || got.State != restjobs.ThreadStateNeedsYou {
			t.Errorf("%s: question %q, state %q", reader, got.Question, got.State)
		}
	}
	if got, err := json.Marshal(handler.projectTeammateThreadDetail(snapshot, "carol").Thread); err != nil || strings.Contains(string(got), "colour") || !strings.Contains(string(got), `"state":"working"`) {
		t.Errorf("a teammate gets %s, %v", got, err)
	}
	// The owner reads and stops only their own runs, whichever run speaks for the ticket.
	if got := restjobs.SummarizeThread(snapshot); got.LatestSubmitter != "alice" || restjobs.ReadsThreadJob("bob", got.Submitter, got.Owner, got.LatestSubmitter) {
		t.Errorf("the run that speaks belongs to %q", got.LatestSubmitter)
	}
	if seesWholeJob(snapshot.Thread, snapshot.Jobs[0], "bob") || !seesWholeJob(snapshot.Thread, snapshot.Jobs[1], "bob") {
		t.Error("the owner does not read exactly their own run")
	}
}
