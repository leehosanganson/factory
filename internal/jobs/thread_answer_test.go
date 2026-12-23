package restjobs

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func askedSnapshot(status Status, question *AwaitingAnswer) Snapshot {
	return Snapshot{Status: status, Verification: &VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: question}}
}

func TestDeriveThreadStatusNeedsAnswerOnlyWhenLatestJobAsked(t *testing.T) {
	asked := &AwaitingAnswer{Question: "Which branch?"}
	tests := []struct {
		name string
		jobs []Snapshot
		want ThreadStatus
	}{
		{name: "latest finished Job asked", jobs: []Snapshot{askedSnapshot(StatusSucceeded, asked)}, want: ThreadStatusNeedsAnswer},
		{name: "asked Job followed by queued follow-up", jobs: []Snapshot{askedSnapshot(StatusSucceeded, asked), {Status: StatusQueued}}, want: ThreadStatusInProgress},
		{name: "asked Job followed by finished follow-up", jobs: []Snapshot{askedSnapshot(StatusSucceeded, asked), askedSnapshot(StatusSucceeded, nil)}, want: ThreadStatusDone},
		{name: "earlier Job asked and latest did not", jobs: []Snapshot{askedSnapshot(StatusSucceeded, asked), {Status: StatusSucceeded}}, want: ThreadStatusDone},
		{name: "failed Job cannot need an answer", jobs: []Snapshot{askedSnapshot(StatusFailed, asked)}, want: ThreadStatusDone},
		{name: "answer waits behind running Job", jobs: []Snapshot{{Status: StatusRunning}, askedSnapshot(StatusSucceeded, asked)}, want: ThreadStatusInProgress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DeriveThreadStatus(tt.jobs, nil); got != tt.want {
				t.Fatalf("DeriveThreadStatus() = %s; want %s", got, tt.want)
			}
		})
	}
}

func TestValidAwaitingAnswerBoundsQuestion(t *testing.T) {
	if !ValidAwaitingAnswer(nil) || !ValidAwaitingAnswer(&AwaitingAnswer{Question: "Keep it?"}) {
		t.Fatal("valid or absent question rejected")
	}
	for _, question := range []string{"", "bad\x07bell", strings.Repeat("q", MaxAwaitingQuestionRunes+1), "line\nbreak"} {
		if ValidAwaitingAnswer(&AwaitingAnswer{Question: question}) {
			t.Fatalf("question %q accepted; want rejected", question)
		}
	}
}

func TestMemoryNeedsAnswerNotifiesOwnerWithoutQuestionAndFollowUpClearsIt(t *testing.T) {
	manager := newTestManagerForNotifications(t)
	created, _, err := manager.AdmitThreadAs("ask-memory", "alice", Request{Repository: "widget", Task: "parser task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	evidence := VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: &AwaitingAnswer{Question: "private question text"}}
	if err := manager.RecordVerificationEvidence(created.Jobs[0].ID, evidence); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(created.Jobs[0].ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	asked, err := manager.GetThread(created.Thread.ID)
	if err != nil || asked.Thread.Status != ThreadStatusNeedsAnswer {
		t.Fatalf("Thread after ask = (%+v, %v); want needs_answer", asked.Thread, err)
	}
	page, err := manager.ListNotificationsForPrincipal(context.Background(), "alice", OpenProjects{All: true}, 0, 10)
	if err != nil || len(page.Notifications) != 1 {
		t.Fatalf("inbox after ask = (%+v, %v); want one notification", page, err)
	}
	if entry := page.Notifications[0]; entry.Status != ThreadStatusNeedsAnswer || !entry.NeedsAnswer || entry.ThreadID != created.Thread.ID {
		t.Fatalf("notification after ask = %+v", entry)
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private question text") || strings.Contains(string(encoded), "parser task") {
		t.Fatalf("notification exposed agent or request text: %s", encoded)
	}

	if _, _, _, err := manager.AdmitThreadJobAs(created.Thread.ID, "ask-memory-answer", "alice", Request{Repository: "widget", Task: "use the new grammar"}); err != nil {
		t.Fatal(err)
	}
	answered, err := manager.GetThread(created.Thread.ID)
	if err != nil || answered.Thread.Status != ThreadStatusInProgress {
		t.Fatalf("Thread after follow-up = (%+v, %v); want in_progress", answered.Thread, err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Finish(answered.Jobs[1].ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	done, err := manager.GetThread(created.Thread.ID)
	if err != nil || done.Thread.Status != ThreadStatusDone {
		t.Fatalf("Thread after answered Job = (%+v, %v); want done", done.Thread, err)
	}
	page, err = manager.ListNotificationsForPrincipal(context.Background(), "alice", OpenProjects{All: true}, 0, 10)
	if err != nil || len(page.Notifications) != 2 || page.Notifications[0].Status != ThreadStatusDone || page.Notifications[0].NeedsAnswer {
		t.Fatalf("inbox after answer = (%+v, %v); want a Done notification after the question one", page, err)
	}
}

func TestSQLiteAttemptNeedsAnswerNotifiesOnceAndPersistsStatus(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "needs-answer.db")
	store, err := OpenSQLiteStore(path, Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	created, _, err := store.AdmitThreadAs("ask-sqlite", "alice", Request{Repository: "widget", Task: "parser task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	evidence := VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: &AwaitingAnswer{Question: "private question text"}}
	if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	asked, err := store.GetThread(created.Thread.ID)
	if err != nil || asked.Thread.Status != ThreadStatusNeedsAnswer {
		t.Fatalf("SQLite Thread after ask = (%+v, %v); want needs_answer", asked.Thread, err)
	}
	page, err := store.ListNotificationsForPrincipal(context.Background(), "alice", OpenProjects{All: true}, 0, 10)
	if err != nil || len(page.Notifications) != 1 || !page.Notifications[0].NeedsAnswer || page.Notifications[0].Status != ThreadStatusNeedsAnswer {
		t.Fatalf("SQLite inbox after ask = (%+v, %v); want one needs_answer notification", page, err)
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private question text") {
		t.Fatalf("SQLite notification exposed the question: %s", encoded)
	}
}

func TestThreadQuestionIsOneBoundedLine(t *testing.T) {
	for _, tt := range []struct{ name, question, want string }{
		{"whitespace collapses", "  Which\nbranch,\r\n\tmain or\u2003dev? ", "Which branch, main or dev?"},
		{"exactly at the cap", strings.Repeat("界", 200), strings.Repeat("界", 200)},
		{"over the cap", strings.Repeat("界", 201), strings.Repeat("界", 199) + "…"},
		{"blank", " \n ", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			snapshot := ThreadSnapshot{Thread: Thread{Status: ThreadStatusNeedsAnswer}, Jobs: []Snapshot{askedSnapshot(StatusSucceeded, &AwaitingAnswer{Question: tt.question})}}
			if got := SummarizeThread(snapshot).Question; got != tt.want {
				t.Fatalf("Question = %q, want %q", got, tt.want)
			}
		})
	}
}
