package restjobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// historyStore is a durable store, which keeps every finished Job.
type historyStore interface {
	replyContractStore
	ScheduleStore
	DispatchDueScheduleOccurrences(context.Context, time.Time, int) error
}

func openSQLiteHistory(t *testing.T, config Config) historyStore {
	t.Helper()
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "history.db"), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store
}

func TestSQLiteFinishedHistoryNeverRefusesNewWork(t *testing.T) {
	runHistoryContract(t, openSQLiteHistory)
}

func TestPostgresFinishedHistoryNeverRefusesNewWork(t *testing.T) {
	runHistoryContract(t, func(t *testing.T, config Config) historyStore { return postgresTicketStoreWithConfig(t, config) })
}

func finishNextJob(t *testing.T, store Store) {
	t.Helper()
	job, err := store.ClaimNext()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
}

func runHistoryContract(t *testing.T, open func(*testing.T, Config) historyStore) {
	ctx := context.Background()
	// Two finished Jobs already exceed max_records.
	config := Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 8, MaxTaskBytes: 32 << 10}
	seeded := func(t *testing.T) (historyStore, ThreadSnapshot) {
		t.Helper()
		store := open(t, config)
		thread, _, err := store.AdmitThreadAs("history-1", "alice", Request{Repository: "widget", Task: "first"})
		if err != nil {
			t.Fatal(err)
		}
		finishNextJob(t, store)
		if _, _, err := store.AdmitAs("history-2", "alice", Request{Repository: "widget", Task: "second"}); err != nil {
			t.Fatal(err)
		}
		finishNextJob(t, store)
		return store, thread
	}
	work := map[string]func(*testing.T, historyStore, ThreadSnapshot) error{
		"job": func(_ *testing.T, s historyStore, _ ThreadSnapshot) error {
			_, _, err := s.AdmitAs("new", "alice", Request{Repository: "widget", Task: "new"})
			return err
		},
		"thread": func(_ *testing.T, s historyStore, _ ThreadSnapshot) error {
			_, _, err := s.AdmitThreadAs("new", "alice", Request{Repository: "widget", Task: "new"})
			return err
		},
		"follow-up": func(_ *testing.T, s historyStore, thread ThreadSnapshot) error {
			_, _, _, err := s.AdmitThreadJobAs(thread.Thread.ID, "new", "alice", Request{Repository: "widget", Task: "again"})
			return err
		},
		"ticket given to an agent": func(t *testing.T, s historyStore, _ ThreadSnapshot) error {
			ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Repository: "widget", Task: "ticket"})
			if err != nil {
				t.Fatal(err)
			}
			result, err := s.AssignThreadAgentAs(ticket.Thread.ID, "assign", "alice", false, "codex", true)
			if err == nil && len(result.Thread.Jobs) != 1 {
				t.Fatal("assignment started no Job")
			}
			return err
		},
		"schedule run now": func(t *testing.T, s historyStore, _ ThreadSnapshot) error {
			schedule, _, err := s.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "0 0 1 1 *", Repository: "widget", Task: "scheduled"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.RunScheduleNow(schedule.ID, "alice", false)
			return err
		},
	}
	for name, admit := range work {
		t.Run(name, func(t *testing.T) {
			store, thread := seeded(t)
			if err := admit(t, store, thread); err != nil {
				t.Fatalf("finished history refused new work: %v", err)
			}
			summary, err := store.OperationalSummary(ctx)
			if err != nil || summary.Queued != 1 || summary.RetainedRecords != 3 || summary.RecordLimit != 0 {
				t.Fatalf("summary=(%+v,%v), want three records, one queued, no limit", summary, err)
			}
			// The queue and the one running place are the only limit left.
			if _, _, err := store.AdmitAs("fill", "alice", Request{Repository: "widget", Task: "fill"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.AdmitAs("over", "alice", Request{Repository: "widget", Task: "over"}); !errors.Is(err, ErrQueueFull) {
				t.Fatalf("admission to a full queue=%v, want ErrQueueFull", err)
			}
		})
	}
	t.Run("due schedule", func(t *testing.T) {
		store, _ := seeded(t)
		schedule, _, err := store.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "scheduled"})
		if err != nil {
			t.Fatal(err)
		}
		due := schedule.NextOccurrence()
		if err := store.DispatchDueScheduleOccurrences(ctx, due, 1); err != nil {
			t.Fatal(err)
		}
		if runs, err := store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, 0, 10); err != nil || len(runs.Runs) != 1 {
			t.Fatalf("runs=(%+v,%v), want the due occurrence", runs, err)
		}
	})
	t.Run("queue full keeps the due schedule", func(t *testing.T) {
		store, _ := seeded(t)
		schedule, _, err := store.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "* * * * *", Repository: "widget", Task: "scheduled"})
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"busy-1", "busy-2"} {
			if _, _, err := store.AdmitAs(key, "alice", Request{Repository: "widget", Task: "busy"}); err != nil {
				t.Fatal(err)
			}
		}
		due := schedule.NextOccurrence()
		if err := store.DispatchDueScheduleOccurrences(ctx, due, 1); err != nil {
			t.Fatal(err)
		}
		if runs, err := store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, 0, 10); err != nil || len(runs.Runs) != 0 {
			t.Fatalf("runs=(%+v,%v), want none while the queue is full", runs, err)
		}
		finishNextJob(t, store)
		if err := store.DispatchDueScheduleOccurrences(ctx, due, 1); err != nil {
			t.Fatal(err)
		}
		if runs, err := store.ListScheduleRuns(schedule.ID, "alice", false, OpenProjects{All: true}, 0, 10); err != nil || len(runs.Runs) != 1 {
			t.Fatalf("runs=(%+v,%v), want the retried occurrence", runs, err)
		}
	})
	t.Run("agent reply", func(t *testing.T) {
		store, _ := seeded(t)
		ticket, _, err := store.CreateTicketAs("ticket", "alice", Ticket{Repository: "widget", Task: "ticket"})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := store.AddComment(ctx, Comment{ThreadID: ticket.Thread.ID, Key: "ask", Author: "bob", Body: "@codex why?",
			Reply:     &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex"}},
			Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex", Name: "Codex"}}}})
		if err != nil || len(entry.SkippedReplies) != 0 {
			t.Fatalf("comment=(%+v,%v), want an admitted reply", entry, err)
		}
	})
	t.Run("history stays readable", func(t *testing.T) {
		store, thread := seeded(t)
		if _, err := store.GetThread(thread.Thread.ID); err != nil {
			t.Fatal(err)
		}
		page, err := store.ListJobs(ctx, 0, 0, 10)
		if err != nil || len(page.Jobs) != 2 {
			t.Fatalf("jobs=(%d,%v), want both finished Jobs", len(page.Jobs), err)
		}
	})
}

func TestPostgresFinishedHistoryNeverRefusesIssueIntake(t *testing.T) {
	ctx := context.Background()
	store := postgresTicketStoreWithConfig(t, Config{QueueCapacity: 2, MaxConcurrentJobs: 1, MaxRecords: 2, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	for i := range 2 {
		if _, _, err := store.Admit(fmt.Sprint(i), Request{Repository: "widget", Task: "old"}); err != nil {
			t.Fatal(err)
		}
		finishNextJob(t, store)
	}
	webhook, err := store.RegisterIntakeOwner(ctx, "acme/webhook", "ready", IntakeOwnerWebhook)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AdmitGitHubIssueWebhook(ctx, "delivery", strings.Repeat("a", 64), "operator", Request{Repository: "widget", Task: "webhook"}, webhook); err != nil {
		t.Fatalf("webhook admission: %v", err)
	}
	poller, err := store.RegisterIntakeOwner(ctx, "acme/issues", "ready", IntakeOwnerPoller)
	if err != nil {
		t.Fatal(err)
	}
	number := 9
	request := Request{Repository: "widget", Task: "poller", Issue: &number, IssueProvenance: &IssueProvenance{Tracker: "github", SourceRepository: "acme/issues", IssueNumber: number, Version: strings.Repeat("a", 64), URL: "https://github.com/acme/issues/issues/9", Title: "Intake"}}
	if _, _, err := store.AdmitIssuePollerThread(ctx, "poller", "github-issue-poller", request, "ready", poller); err != nil {
		t.Fatalf("poller admission: %v", err)
	}
}

func TestHistoryReadsMemory(t *testing.T) {
	runHistoryReads(t, func(t *testing.T, config Config) replyContractStore { return testManager(t, config) })
}

func TestHistoryReadsSQLite(t *testing.T) {
	runHistoryReads(t, func(t *testing.T, config Config) replyContractStore { return openSQLiteHistory(t, config) })
}

func TestHistoryReadsPostgres(t *testing.T) {
	runHistoryReads(t, func(t *testing.T, config Config) replyContractStore { return postgresTicketStoreWithConfig(t, config) })
}

// runHistoryReads checks the reads that stay bounded however long the history is.
func runHistoryReads(t *testing.T, open func(*testing.T, Config) replyContractStore) {
	ctx := context.Background()
	store := open(t, Config{QueueCapacity: 8, MaxConcurrentJobs: 1, MaxRecords: 32, MaxEventsPerJob: 8, MaxTaskBytes: 32 << 10})
	if page, err := store.RecentJobs(ctx, 5); err != nil || len(page.Jobs) != 0 || page.HasMore {
		t.Fatalf("recent jobs of an empty store=(%+v,%v)", page, err)
	}
	const original, result, other = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	combine := func(repository, original string) Request {
		return Request{Repository: repository, Task: "combine", Combine: &Combine{Result: result, Original: original, Request: "text"}}
	}
	var ids []string
	for i, request := range []Request{{Repository: "widget", Task: "0"}, combine("widget", original), combine("widget", original), combine("widget", other), combine("other", original), {Repository: "widget", Task: "5"}} {
		job, _, err := store.Admit(fmt.Sprint("job-", i), request)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, job.ID)
	}
	finishNextJob(t, store)
	finishNextJob(t, store)
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	ticket, _, err := store.CreateTicketAs("ticket", "alice", Ticket{Repository: "widget", Task: "ticket"})
	if err != nil {
		t.Fatal(err)
	}
	if entry, err := store.AddComment(ctx, Comment{ThreadID: ticket.Thread.ID, Key: "ask", Author: "bob", Body: "@codex why?",
		Reply:     &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex"}},
		Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex", Name: "Codex"}}}}); err != nil || len(entry.SkippedReplies) != 0 {
		t.Fatalf("comment=(%+v,%v)", entry, err)
	}

	for limit, want := range map[int][]string{2: ids[4:], 6: ids, 50: ids} {
		page, err := store.RecentJobs(ctx, limit)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, job := range page.Jobs {
			got = append(got, job.ID)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) || page.HasMore != (limit < len(ids)) {
			t.Fatalf("recent %d=%v more=%v, want the newest %v and no reply Job", limit, got, page.HasMore, want)
		}
	}
	if _, err := store.RecentJobs(ctx, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("recent 0=%v, want ErrInvalidInput", err)
	}

	jobs, err := store.UnfinishedJobs(ctx)
	if err != nil || len(jobs) != 5 || jobs[4].Request.Reply == nil {
		t.Fatalf("unfinished=(%d,%v), want four Jobs and the reply", len(jobs), err)
	}
	for i, job := range jobs[:4] {
		want := StatusQueued
		if i == 0 {
			want = StatusRunning
		}
		if job.ID != ids[i+2] || job.Status != want {
			t.Fatalf("unfinished %d=%+v, want %s %s", i, job, ids[i+2], want)
		}
	}

	// Finished and waiting combine runs both count.
	for _, tc := range []struct {
		repository, original string
		want                 int
	}{{"widget", original, 2}, {"widget", other, 1}, {"other", original, 1}, {"other", other, 0}} {
		if n, err := store.CombineRuns(ctx, tc.repository, tc.original); err != nil || n != tc.want {
			t.Fatalf("combine runs %s %s=(%d,%v), want %d", tc.repository, tc.original, n, err, tc.want)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.UnfinishedJobs(canceled); err == nil {
		t.Fatal("canceled unfinished read succeeded")
	}
	if _, err := store.CombineRuns(canceled, "widget", original); err == nil {
		t.Fatal("canceled combine count succeeded")
	}
}

// max_records bounds only the memory store, so a durable store also accepts a queue larger than it.
func TestSQLiteQueueMayExceedMaxRecords(t *testing.T) {
	runQueueAboveMaxRecords(t, openSQLiteHistory)
}

func TestPostgresQueueMayExceedMaxRecords(t *testing.T) {
	runQueueAboveMaxRecords(t, func(t *testing.T, config Config) historyStore { return postgresTicketStoreWithConfig(t, config) })
}

func runQueueAboveMaxRecords(t *testing.T, open func(*testing.T, Config) historyStore) {
	config := Config{QueueCapacity: 3, MaxConcurrentJobs: 2, MaxRecords: 1, MaxEventsPerJob: 8}
	if _, err := NewManager(config); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("memory store with a queue above its records=%v, want ErrInvalidInput", err)
	}
	store := open(t, config)
	for i := range 5 {
		if _, _, err := store.Admit(fmt.Sprint(i), Request{Repository: "widget", Task: "work"}); err != nil {
			t.Fatalf("admission %d: %v", i, err)
		}
	}
	if _, _, err := store.Admit("over", Request{Repository: "widget", Task: "work"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("admission to a full queue=%v, want ErrQueueFull", err)
	}
	if _, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "bounds.db"), Config{QueueCapacity: maxQueueLimit + 1, MaxConcurrentJobs: 1}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("queue above the limit=%v, want ErrInvalidInput", err)
	}
}
