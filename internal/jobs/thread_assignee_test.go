package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

type assigneeStore interface {
	discussionStore
	NotificationStore
	ThreadChangeStore
	GoalStore
}

func assigneeConfig() Config {
	return Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 64, MaxEventsPerJob: 8}
}

func TestThreadAssigneeMemory(t *testing.T) {
	runThreadAssignee(t, testManager(t, assigneeConfig()))
}

func TestThreadAssigneeSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "assignee.db"), assigneeConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runThreadAssignee(t, store)
}

func TestPostgresThreadAssignee(t *testing.T) {
	runThreadAssignee(t, postgresTicketStoreWithConfig(t, assigneeConfig()))
}

func TestPostgresThreadAppendSnapshotBeforeCommit(t *testing.T) {
	s := postgresTicketStore(t)
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Work", Repository: "widget", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	// Move the ticket at commit, after the admission snapshot but before any new read.
	_, err = s.db.Exec(`CREATE FUNCTION move_ticket() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN UPDATE factory_threads SET owner='carol' WHERE id=NEW.thread_id; RETURN NEW; END $$;
 CREATE CONSTRAINT TRIGGER move_ticket AFTER INSERT ON factory_thread_jobs DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION move_ticket()`)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, job, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "first", "bob", Request{Repository: "widget", Task: "Work"})
	if err != nil || snapshot.Thread.Owner != "bob" || len(snapshot.Jobs) != 1 || snapshot.Jobs[0].ID != job.ID {
		t.Fatalf("admission: %+v %v", snapshot, err)
	}
	if after, err := s.GetThread(ticket.Thread.ID); err != nil || after.Thread.Owner != "carol" {
		t.Fatalf("after commit: %+v %v", after, err)
	}
}

// runThreadAssignee checks that a Thread assigned to a person is that person's too, for as long as it is
// assigned, and that nobody else gains anything.
func runThreadAssignee(t *testing.T, store assigneeStore) {
	t.Helper()
	ctx := context.Background()
	create := func(key string, ticket Ticket) string {
		t.Helper()
		created, _, err := store.CreateTicketAs(key, "alice", ticket)
		if err != nil {
			t.Fatal(err)
		}
		return created.Thread.ID
	}
	id := create("given", Ticket{Repository: "widget", Task: "Given work"})
	other := create("kept", Ticket{Repository: "widget", Task: "Kept work"})

	visible := func(principal string, want ...string) {
		t.Helper()
		page, err := store.ListThreadsForPrincipal(ctx, principal, OpenProjects{All: true}, 0, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Threads) != len(want) {
			t.Fatalf("%s lists %d Threads, want %d", principal, len(page.Threads), len(want))
		}
		for index, thread := range page.Threads {
			if thread.ID != want[index] {
				t.Fatalf("%s row %d = %s, want %s", principal, index, thread.ID, want[index])
			}
		}
		held := map[string]bool{}
		for _, wanted := range want {
			held[wanted] = true
		}
		for _, thread := range []string{id, other} {
			if _, err := store.GetThreadForPrincipal(thread, principal); held[thread] && err != nil || !held[thread] && !errors.Is(err, ErrNotFound) {
				t.Fatalf("%s reads %s: %v, held=%v", principal, thread, err, held[thread])
			}
		}
	}
	notices := func(principal string, want ...ThreadStatus) []ThreadNotification {
		t.Helper()
		page, err := store.ListNotificationsForPrincipal(ctx, principal, OpenProjects{All: true}, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Notifications) != len(want) {
			t.Fatalf("%s inbox = %+v, want %v", principal, page.Notifications, want)
		}
		for index, notice := range page.Notifications {
			if notice.Status != want[index] {
				t.Fatalf("%s notice %d = %+v, want %s", principal, index, notice, want[index])
			}
		}
		return page.Notifications
	}
	assign := func(actor string, operator bool, owner string) {
		t.Helper()
		if _, err := store.AssignThreadOwnerAs(id, actor, operator, owner); err != nil {
			t.Fatalf("%s assigns %q: %v", actor, owner, err)
		}
	}

	visible("bob")
	assign("alice", false, "bob")
	visible("alice", other, id)
	visible("bob", id)
	visible("mallory")
	given := notices("bob", NotificationAssigned)[0]
	if given.ThreadID != id || given.Count != 0 || given.FirstID != 0 || given.NeedsAnswer || !given.PendingAfter(0) || given.PendingAfter(given.ID) {
		t.Fatalf("assignment notice = %+v", given)
	}
	assign("alice", false, "bob")
	if again := notices("bob", NotificationAssigned)[0]; again.ID != given.ID {
		t.Fatalf("same owner again made a new notice: %+v then %+v", given, again)
	}
	notices("alice")
	readers, err := store.ThreadReaders(ctx, []string{id, other})
	if err != nil || readers[id].Owner != "bob" || readers[id].Submitter != "alice" || readers[other].Owner != "" {
		t.Fatalf("readers = %+v %v", readers, err)
	}

	// A comment stays its own notice beside the assignment.
	if _, err := store.AddComment(ctx, Comment{ThreadID: id, Author: "alice", Key: "hello", Body: "hello"}); err != nil {
		t.Fatal(err)
	}
	if grouped := notices("bob", NotificationComment, NotificationAssigned); grouped[0].Count != 1 {
		t.Fatalf("comment notice = %+v, want one comment", grouped[0])
	}

	if _, _, _, err := store.AdmitThreadJobAs(id, "stranger", "mallory", Request{Repository: "widget", Task: "steal"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger run error=%v", err)
	}
	if _, err := store.CompleteThreadAs(id, "mallory", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger completion error=%v", err)
	}
	if _, err := store.AssignThreadAgentAs(id, "", "mallory", false, "claude", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger agent error=%v", err)
	}
	if _, _, _, err := store.AdmitThreadJobAs(id, "wrong-project", "bob", Request{Repository: "other", Task: "First"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("cross-project first Job: %v", err)
	}
	started, err := store.AssignThreadAgentAs(id, "start", "bob", false, "claude", true)
	if err != nil || started.Job == nil || started.Job.Submitter != "bob" || started.Thread.Thread.Submitter != "alice" {
		t.Fatalf("assignee starts an agent = %+v %v, want a run by bob on alice's Thread", started, err)
	}
	run := started.Job.ID
	for _, reader := range []string{"alice", "bob"} {
		if _, err := store.GetForPrincipal(run, reader); err != nil {
			t.Fatalf("%s reads the run: %v", reader, err)
		}
	}
	if _, err := store.GetForPrincipal(run, "mallory"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger reads the run: %v", err)
	}
	note := Comment{ThreadID: id, Author: "bob", Key: "steer", Body: "Use the short form", SteerJobID: run}
	finishAttempt := func(want string) {
		t.Helper()
		claim, err := store.ClaimNextAttempt()
		if postgres, ok := store.(*PostgresStore); ok && errors.Is(err, ErrNoQueuedJobs) {
			// Only an agent-aware Worker claims a Job that names an agent there.
			claim, err = postgres.ClaimRemoteAttemptWithHarness(ctx, "claim-"+want, "worker", "boot", []string{"widget"}, false, []string{"claude"}, []HarnessSelection{{Agent: "claude", Validation: 1, Revision: 1, Provider: "anthropic", Model: "test"}})
		}
		if err != nil || claim.Job.ID != want {
			t.Fatalf("claim = %+v %v, want %s", claim, err, want)
		}
		if want == run {
			if entry, err := store.AddComment(ctx, note); err != nil || entry.SteerJobID != run {
				t.Fatalf("assignee steers their own run = %+v %v", entry, err)
			}
			stranger := note
			stranger.Author = "mallory"
			if _, err := store.AddComment(ctx, stranger); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("stranger steers: %v", err)
			}
		} else if claim.Job.Submitter == "alice" {
			theirs := note
			theirs.SteerJobID, theirs.Key = want, "steer-theirs"
			if _, err := store.AddComment(ctx, theirs); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("assignee steers the creator's run: %v", err)
			}
		}
		if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
	}
	finishAttempt(run)
	notices("bob", ThreadStatusDone, NotificationComment, NotificationAssigned)
	notices("alice", ThreadStatusDone, NotificationComment)

	// The assignee's comment follows up as the creator's does, under the assignee's name.
	followed, err := store.AddComment(ctx, Comment{ThreadID: id, Author: "bob", Key: "more", Body: "Also this", Agent: "claude", CanStart: true})
	if err != nil || followed.JobID == "" {
		t.Fatalf("assignee follow-up = %+v %v", followed, err)
	}
	if job, err := store.Get(followed.JobID); err != nil || job.Submitter != "bob" {
		t.Fatalf("follow-up run = %+v %v, want bob's", job, err)
	}
	finishAttempt(followed.JobID)
	snapshot, added, _, err := store.AdmitThreadJobAs(id, "run-1", "bob", Request{Repository: "widget", Task: "Once more"})
	if err != nil || added.Submitter != "bob" || len(snapshot.Jobs) != 3 {
		t.Fatalf("assignee run = %+v %v", added, err)
	}
	if _, replayed, again, err := store.AdmitThreadJobAs(id, "run-1", "bob", Request{Repository: "widget", Task: "Once more"}); err != nil || !again || replayed.ID != added.ID {
		t.Fatalf("assignee run replay = %+v %v %v", replayed, again, err)
	}
	finishAttempt(added.ID)
	_, theirs, _, err := store.AdmitThreadJobAs(id, "run-2", "alice", Request{Repository: "widget", Task: "Creator's own"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetForPrincipal(theirs.ID, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("assignee reads the creator's run by id: %v", err)
	}
	finishAttempt(theirs.ID)

	goal, err := store.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Launch"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetThreadGoal("bob", id, goal.ID, "widget", false); err != nil {
		t.Fatal(err)
	}
	pending := Comment{ThreadID: id, Author: "bob", Key: "pending", Body: "late", RequireHolder: true}
	if jobs, err := store.ListForPrincipal(ctx, "bob", OpenProjects{All: true}, 0, 0, 10); err != nil || len(jobs.Jobs) != 3 {
		t.Fatalf("before reassignment: %+v %v", jobs, err)
	}
	// Giving it on takes the Thread, and the notice about it, from the previous assignee.
	assign("bob", false, "carol")
	visible("bob")
	visible("carol", id)
	visible("alice", other, id)
	notices("carol", NotificationAssigned)
	page, err := store.ListNotificationsForPrincipal(ctx, "bob", OpenProjects{All: true}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, notice := range page.Notifications {
		if notice.Status == NotificationAssigned {
			t.Fatalf("bob keeps an assignment notice: %+v", notice)
		}
	}
	for name, err := range map[string]error{
		"run": func() error {
			_, _, _, err := store.AdmitThreadJobAs(id, "late", "bob", Request{Repository: "widget", Task: "Late"})
			return err
		}(),
		"goal":       store.SetThreadGoal("bob", id, goal.ID, "widget", false),
		"clear goal": store.SetThreadGoal("bob", id, "", "widget", false),
		"comment":    func() error { _, err := store.AddComment(ctx, pending); return err }(),
		"complete":   func() error { _, err := store.CompleteThreadAs(id, "bob", false); return err }(),
		"owner":      func() error { _, err := store.AssignThreadOwnerAs(id, "bob", false, "bob"); return err }(),
		"due date":   func() error { _, err := store.AssignThreadDatesAs(id, "bob", false, "2027-01-02", nil); return err }(),
		"priority":   func() error { _, err := store.SetThreadPriorityAs(id, "bob", false, "high"); return err }(),
		"labels":     func() error { _, err := store.SetThreadLabelsAs(id, "bob", false, []string{"x"}); return err }(),
		"agent":      func() error { _, err := store.AssignThreadAgentAs(id, "", "bob", false, "claude", true); return err }(),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("former assignee %s: %v, want ErrNotFound", name, err)
		}
	}
	if got, err := store.ThreadGoalID(id); err != nil || got != goal.ID {
		t.Fatalf("goal changed: %s %v", got, err)
	}
	for _, jobID := range []string{run, followed.JobID, added.ID} {
		if _, err := store.GetForPrincipal(jobID, "bob"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("bob still reads %s: %v", jobID, err)
		}
		if _, err := store.GetForPrincipal(jobID, "alice"); err != nil {
			t.Fatalf("creator lost %s: %v", jobID, err)
		}
	}
	if jobs, err := store.ListForPrincipal(ctx, "bob", OpenProjects{All: true}, 0, 0, 10); err != nil || len(jobs.Jobs) != 0 {
		t.Fatalf("after reassignment: %+v %v", jobs, err)
	}

	done, err := store.CompleteThreadAs(id, "carol", false)
	if err != nil || done.Thread.CompletedBy != "carol" {
		t.Fatalf("assignee completes = %+v %v", done.Thread, err)
	}
	if byOperator, err := store.CompleteThreadAs(other, "ops", true); err != nil || byOperator.Thread.CompletedBy != "ops" {
		t.Fatalf("operator completes = %+v %v", byOperator.Thread, err)
	}

	// Taking it yourself is no news. A ticket given at creation is, once.
	given2 := Ticket{Repository: "widget", Task: "Given at once", Owner: "erin"}
	create("at-once", given2)
	create("at-once", given2)
	notices("erin", NotificationAssigned)
	create("own", Ticket{Repository: "widget", Task: "Own", Owner: "alice"})
	page, err = store.ListNotificationsForPrincipal(ctx, "alice", OpenProjects{All: true}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, notice := range page.Notifications {
		if notice.Status == NotificationAssigned {
			t.Fatalf("alice is told about her own assignment: %+v", notice)
		}
	}
}
