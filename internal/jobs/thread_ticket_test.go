package restjobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func runThreadTicketStore(t *testing.T, store ThreadStore) {
	t.Helper()
	ctx := context.Background()
	earlier, _, err := store.AdmitThreadAs("ticket-earlier", "alice", Request{Repository: "widget", Task: "earlier run"})
	if err != nil {
		t.Fatal(err)
	}

	ticket, replayed, err := store.CreateTicketAs("ticket-one", "alice", Ticket{Repository: " widget ", Task: " Fix the login page ", Owner: "bob"})
	if err != nil || replayed {
		t.Fatalf("create ticket=(%v,%v)", replayed, err)
	}
	id := ticket.Thread.ID
	if ticket.Thread.Status != ThreadStatusTodo || len(ticket.Jobs) != 0 || len(ticket.Thread.JobIDs) != 0 || ticket.Thread.CompletedAt != nil {
		t.Fatalf("new ticket=%+v, want a todo Thread with no Job", ticket)
	}
	if ticket.Thread.Task != "Fix the login page" || ticket.Thread.Repository != "widget" || ticket.Thread.Agent != "" || ticket.Thread.Owner != "bob" || ticket.Thread.OwnerChangedBy != "alice" {
		t.Fatalf("new ticket fields=%+v", ticket.Thread)
	}
	again, replayed, err := store.CreateTicketAs("ticket-one", "alice", Ticket{Repository: "widget", Task: "Fix the login page", Owner: "bob"})
	if err != nil || !replayed || again.Thread.ID != id {
		t.Fatalf("ticket replay=(%s,%v,%v), want the same Thread replayed", again.Thread.ID, replayed, err)
	}
	if _, _, err := store.CreateTicketAs("ticket-one", "alice", Ticket{Repository: "widget", Task: "Another task"}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("ticket key reuse error=%v, want ErrIdempotencyConflict", err)
	}
	if _, _, err := store.AdmitThreadAs("ticket-one", "alice", Request{Repository: "widget", Task: "Fix the login page"}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("run with a ticket key error=%v, want ErrIdempotencyConflict", err)
	}
	if _, _, err := store.CreateTicketAs("ticket-earlier", "alice", Ticket{Repository: "widget", Task: "earlier run"}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("ticket with a run key error=%v, want ErrIdempotencyConflict", err)
	}
	if _, _, err := store.CreateTicketAs("ticket-blank", "alice", Ticket{Repository: "widget", Task: "  "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank ticket error=%v, want ErrInvalidInput", err)
	}

	page, err := store.ListThreads(ctx, 0, 0, 10)
	if err != nil || len(page.Threads) < 2 || page.Threads[0].ID != id || page.Threads[1].ID != earlier.Thread.ID {
		t.Fatalf("listing=(%+v,%v), want the ticket first, then the earlier run", page.Threads, err)
	}
	if row := page.Threads[0]; row.Status != ThreadStatusTodo || row.Task != "Fix the login page" || row.Repository != "widget" || row.Title != "Fix the login page" {
		t.Fatalf("ticket row=%+v", row)
	}
	scoped, err := store.ListThreadsForRepositories(ctx, []string{"widget"}, OpenProjects{All: true}, 0, 0, 10)
	if err != nil || len(scoped.Threads) != 2 {
		t.Fatalf("project listing=(%d,%v), want both Threads", len(scoped.Threads), err)
	}
	if _, err := store.GetThreadForRepositories(id, []string{"other"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other-project read error=%v, want ErrNotFound", err)
	}
	if _, err := store.GetThreadForRepositories(id, []string{"widget"}); err != nil {
		t.Fatalf("project read: %v", err)
	}

	if _, err := store.AssignThreadAgentAs(id, "", "mallory", false, "codex", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger assign error=%v, want ErrNotFound", err)
	}
	if _, err := store.AssignThreadAgentAs("missing", "", "alice", true, "codex", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Thread error=%v, want ErrNotFound", err)
	}
	if _, err := store.AssignThreadAgentAs(id, "", "alice", false, "not a name", true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid agent error=%v, want ErrInvalidInput", err)
	}
	cleared, err := store.AssignThreadAgentAs(id, "", "alice", false, "", true)
	if err != nil || cleared.Job != nil || cleared.Thread.Thread.Status != ThreadStatusTodo {
		t.Fatalf("clearing on a todo Thread=(%+v,%v), want no Job", cleared, err)
	}

	assigned, err := store.AssignThreadAgentAs(id, "assign-1", "bob", false, "codex", true)
	if err != nil || assigned.Replayed || assigned.Job == nil || assigned.Thread.Thread.Owner != "bob" || assigned.Thread.Thread.OwnerChangedBy != "alice" {
		t.Fatalf("owner assigns an agent=(%+v,%v), want one started Job", assigned, err)
	}
	job := *assigned.Job
	if job.Submitter != "bob" || job.Request.Task != "Fix the login page" || job.Request.Repository != "widget" || job.Request.Agent != "codex" || job.Status != StatusQueued {
		t.Fatalf("started Job=%+v, want the ticket task as bob with codex", job)
	}
	if assigned.Thread.Thread.Agent != "codex" || len(assigned.Thread.Jobs) != 1 || assigned.Thread.Thread.Status != ThreadStatusInProgress {
		t.Fatalf("assigned Thread=%+v", assigned.Thread.Thread)
	}
	replay, err := store.AssignThreadAgentAs(id, "assign-1", "bob", false, "codex", true)
	if err != nil || !replay.Replayed || replay.Job == nil || replay.Job.ID != job.ID || len(replay.Thread.Jobs) != 1 {
		t.Fatalf("replay=(%+v,%v), want the same Job replayed", replay, err)
	}
	if _, err := store.AssignThreadAgentAs(id, "assign-1", "bob", false, "claude", true); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("key reuse error=%v, want ErrIdempotencyConflict", err)
	}

	pinned, err := store.AssignThreadAgentAs(id, "", "ops", true, "claude", true)
	if err != nil || pinned.Job != nil || pinned.Thread.Thread.Agent != "claude" || len(pinned.Thread.Jobs) != 1 {
		t.Fatalf("operator pins on a Thread with Jobs=(%+v,%v), want the agent only", pinned, err)
	}
	unpinned, err := store.AssignThreadAgentAs(id, "", "alice", false, "", true)
	if err != nil || unpinned.Job != nil || unpinned.Thread.Thread.Agent != "" || len(unpinned.Thread.Jobs) != 1 || unpinned.Thread.Jobs[0].Status != StatusQueued || unpinned.Thread.Jobs[0].CancellationRequested {
		t.Fatalf("clearing=(%+v,%v), want the Job untouched", unpinned, err)
	}

	followup, _, _, err := store.AdmitThreadJobAs(id, "ticket-followup", "alice", Request{Repository: "widget", Task: "and the signup page"})
	if err != nil || len(followup.Jobs) != 2 {
		t.Fatalf("follow-up=(%d,%v), want two Jobs", len(followup.Jobs), err)
	}

	second, _, err := store.CreateTicketAs("ticket-two", "alice", Ticket{Repository: "widget", Task: "Write docs"})
	if err != nil {
		t.Fatal(err)
	}
	completed, err := store.CompleteThreadAs(second.Thread.ID, "alice", false)
	if err != nil || completed.Thread.CompletedAt == nil || completed.Thread.Status != ThreadStatusTodo {
		t.Fatalf("completing a todo Thread=(%+v,%v)", completed.Thread, err)
	}
	if _, err := store.AssignThreadAgentAs(second.Thread.ID, "", "alice", false, "codex", true); !errors.Is(err, ErrThreadClosed) {
		t.Fatalf("assigning on a completed Thread error=%v, want ErrThreadClosed", err)
	}

	third, _, err := store.CreateTicketAs("ticket-three", "alice", Ticket{Repository: "widget", Task: "Pick an agent"})
	if err != nil {
		t.Fatal(err)
	}
	automatic, err := store.AssignThreadAgentAs(third.Thread.ID, "", "alice", false, AgentAutomatic, true)
	if err != nil || automatic.Job == nil || automatic.Job.Request.Agent != "" || automatic.Thread.Thread.Agent != AgentAutomatic {
		t.Fatalf("automatic=(%+v,%v), want a Job with no named agent", automatic, err)
	}

	for _, choice := range []string{"codex", AgentAutomatic} {
		ticket, _, err := store.CreateTicketAs("ticket-retry-"+choice, "alice", Ticket{Repository: "widget", Task: "Retried"})
		if err != nil {
			t.Fatal(err)
		}
		started, err := store.AssignThreadAgentAs(ticket.Thread.ID, "", "alice", false, choice, true)
		if err != nil || started.Job == nil || started.Thread.Thread.Owner != "alice" {
			t.Fatalf("%s: first assignment=(%+v,%v)", choice, started, err)
		}
		if _, err := store.AssignThreadOwnerAs(ticket.Thread.ID, "alice", false, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Cancel(started.Job.ID); err != nil {
			t.Fatal(err)
		}
		// A retry after a lost answer has no key, and the run is already over.
		if again, err := store.AssignThreadAgentAs(ticket.Thread.ID, "", "alice", false, choice, true); err != nil || again.Job != nil || len(again.Thread.Jobs) != 1 {
			t.Fatalf("%s: retry=(%+v,%v), want no second run", choice, again, err)
		}
		if other, err := store.AssignThreadAgentAs(ticket.Thread.ID, "", "alice", false, "claude", true); err != nil || other.Job == nil {
			t.Fatalf("%s: another agent=(%+v,%v), want it to start", choice, other, err)
		}
		if _, err := store.Cancel(lastJobID(t, store, ticket.Thread.ID)); err != nil {
			t.Fatal(err)
		}
		if keyed, err := store.AssignThreadAgentAs(ticket.Thread.ID, "again-"+choice, "alice", false, "claude", true); err != nil || keyed.Job == nil || keyed.Thread.Thread.Owner != "" || keyed.Thread.Thread.OwnerChangedAt == nil {
			t.Fatalf("%s: new key=(%+v,%v), want it to start", choice, keyed, err)
		}
	}

	mixed, _, err := store.CreateTicketAs("ticket-mixed", "alice", Ticket{Repository: "widget", Task: "Mixed"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AssignThreadAgentAs(mixed.Thread.ID, "", "alice", false, AgentAutomatic, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(lastJobID(t, store, mixed.Thread.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.AdmitThreadJobAs(mixed.Thread.ID, "mixed-named", "alice", Request{Repository: "widget", Task: "more", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(lastJobID(t, store, mixed.Thread.ID)); err != nil {
		t.Fatal(err)
	}
	if back, err := store.AssignThreadAgentAs(mixed.Thread.ID, "", "alice", false, AgentAutomatic, true); err != nil || back.Job == nil {
		t.Fatalf("automatic after a named run=(%+v,%v), want it to start", back, err)
	}

	fourth, _, err := store.CreateTicketAs("ticket-four", "alice", Ticket{Repository: "widget", Task: "Started by a follow-up"})
	if err != nil {
		t.Fatal(err)
	}
	first, _, _, err := store.AdmitThreadJobAs(fourth.Thread.ID, "ticket-four-run", "alice", Request{Repository: "widget", Task: "Started by a follow-up"})
	if err != nil || first.Thread.Owner != "alice" || len(first.Jobs) != 1 || first.Thread.Status != ThreadStatusInProgress {
		t.Fatalf("first Job by follow-up=(%+v,%v)", first, err)
	}
	if _, err := store.AssignThreadOwnerAs(fourth.Thread.ID, "alice", false, ""); err != nil {
		t.Fatal(err)
	}
	second2, _, _, err := store.AdmitThreadJobAs(fourth.Thread.ID, "ticket-four-run-2", "alice", Request{Repository: "widget", Task: "more"})
	if err != nil || second2.Thread.Owner != "" || second2.Thread.OwnerChangedAt == nil || len(second2.Jobs) != 2 {
		t.Fatalf("second Job by follow-up=(%d,%v)", len(second2.Jobs), err)
	}
	t.Run("guarded assignment", func(t *testing.T) {
		ticket, _, err := store.CreateTicketAs("guarded", "alice", Ticket{Repository: "widget", Task: "Paint"})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Thread.ID
		pin, err := store.AssignThreadAgentAs(id, "pin", "alice", false, "codex", false)
		if err != nil {
			t.Fatal(err)
		}
		change := AssignmentChange{Shown: &ShownAssignment{Agent: pin.Thread.Thread.Agent}, Owner: &OwnerChoice{Owner: "bob", Chosen: true}}
		saved, err := store.AssignTicketAs(id, "person", "alice", false, "", true, change)
		if err != nil || saved.Thread.Thread.Owner != "bob" || saved.Thread.Thread.Agent != "" || saved.Thread.Thread.OwnerRevision() == 0 {
			t.Fatalf("agent to person: %v", err)
		}
		if _, err := store.AssignTicketAs(id, "late", "alice", false, "", true, change); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("late write: %v", err)
		}
		restore := AssignmentChange{Shown: &ShownAssignment{Owner: "bob", Revision: saved.Thread.Thread.OwnerRevision()}, Owner: &OwnerChoice{}, Restore: true}
		back, err := store.AssignTicketAs(id, "undo", "alice", false, "codex", false, restore)
		if err != nil || back.Thread.Thread.Agent != "codex" || back.Thread.Thread.OwnerRevision() != 0 || back.Thread.Thread.Owner != "" || len(back.Thread.Jobs) != 0 {
			t.Fatalf("undo: %v", err)
		}
	})
}

func lastJobID(t *testing.T, store ThreadStore, id string) string {
	t.Helper()
	thread, err := store.GetThread(id)
	if err != nil || len(thread.Jobs) == 0 {
		t.Fatalf("read the last run: %v", err)
	}
	return thread.Jobs[len(thread.Jobs)-1].ID
}

func runConcurrentTicketAssign(t *testing.T, store ThreadStore) {
	t.Helper()
	ticket, _, err := store.CreateTicketAs("ticket-race", "alice", Ticket{Repository: "widget", Task: strings.Repeat("x", 200)})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]AgentAssignment, 6)
	errs := make([]error, len(results))
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := ""
			if i%2 == 0 {
				key = "race-" + string(rune('a'+i))
			}
			actor := "alice"
			if i%2 == 0 {
				actor = "ops"
			}
			results[i], errs[i] = store.AssignThreadAgentAs(ticket.Thread.ID, key, actor, actor == "ops", "codex", true)
		}(i)
	}
	wg.Wait()
	started := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("assign %d: %v", i, errs[i])
		}
		if results[i].Job != nil {
			started++
		}
	}
	snapshot, err := store.GetThread(ticket.Thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if started != 1 || len(snapshot.Jobs) != 1 {
		t.Fatalf("concurrent assigns started %d Jobs, Thread has %d; want exactly one", started, len(snapshot.Jobs))
	}
	if snapshot.Thread.Owner != snapshot.Jobs[0].Submitter || snapshot.Thread.OwnerChangedBy != snapshot.Thread.Owner || snapshot.Thread.OwnerChangedAt == nil {
		t.Fatalf("expected the winning starter as owner: %+v", snapshot.Thread)
	}
}

func TestThreadTicketMemory(t *testing.T) {
	config := testConfig()
	config.MaxRecords, config.QueueCapacity = 20, 20
	manager, err := NewManager(config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runThreadTicketStore(t, manager)
}

func TestThreadTicketConcurrentAssignMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runConcurrentTicketAssign(t, manager)
}

func TestThreadTicketSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "tickets.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runThreadTicketStore(t, store)
}

func TestThreadTicketConcurrentAssignSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "tickets-race.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runConcurrentTicketAssign(t, store)
}

func TestThreadTicketSQLiteSurvivesRestart(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "tickets-restart.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	ticket, _, err := store.CreateTicketAs("ticket-restart", "alice", Ticket{Repository: "widget", Task: "Survive a restart", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	got, err := reopened.GetThreadForPrincipal(ticket.Thread.ID, "alice")
	if err != nil || got.Thread.Status != ThreadStatusTodo || got.Thread.Task != "Survive a restart" || got.Thread.Owner != "bob" || len(got.Jobs) != 0 {
		t.Fatalf("reopened ticket=(%+v,%v), want the todo ticket kept", got.Thread, err)
	}
	if _, replayed, err := reopened.CreateTicketAs("ticket-restart", "alice", Ticket{Repository: "widget", Task: "Survive a restart", Owner: "bob"}); err != nil || !replayed {
		t.Fatalf("replay after restart=(%v,%v)", replayed, err)
	}
	assigned, err := reopened.AssignThreadAgentAs(ticket.Thread.ID, "after-restart", "alice", false, "codex", true)
	if err != nil || assigned.Job == nil || assigned.Thread.Thread.Owner != "bob" {
		t.Fatalf("assign after restart=(%+v,%v)", assigned, err)
	}
	claimed, err := reopened.ClaimNext()
	if err != nil || claimed.ID != assigned.Job.ID {
		t.Fatalf("claim=(%s,%v), want the ticket's Job %s", claimed.ID, err, assigned.Job.ID)
	}
}

func postgresTicketStore(t *testing.T) *PostgresStore {
	return postgresTicketStoreWithConfig(t, testConfig())
}

func postgresTicketStoreWithConfig(t *testing.T, config Config) *PostgresStore {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL ticket coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store
}

func TestPostgresThreadTicket(t *testing.T) {
	runThreadTicketStore(t, postgresTicketStore(t))
}

func TestPostgresThreadTicketConcurrentAssign(t *testing.T) {
	runConcurrentTicketAssign(t, postgresTicketStore(t))
}
