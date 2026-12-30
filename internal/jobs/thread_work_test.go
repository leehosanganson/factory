package restjobs

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

// workConfig holds more than testConfig.
func workConfig() Config {
	config := testConfig()
	config.QueueCapacity, config.MaxRecords = 100, 200
	return config
}

func forEachWorkStore(t *testing.T, run func(t *testing.T, store ThreadStore)) {
	t.Run("memory", func(t *testing.T) {
		store, err := NewManager(workConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		run(t, store)
	})
	t.Run("sqlite", func(t *testing.T) {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "work.db"), workConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		run(t, store)
	})
}

func TestThreadWork(t *testing.T)      { forEachWorkStore(t, runThreadWork) }
func TestThreadWorkOrder(t *testing.T) { forEachWorkStore(t, runThreadWorkOrder) }
func TestPostgresThreadWork(t *testing.T) {
	runThreadWork(t, postgresTicketStoreWithConfig(t, workConfig()))
}
func TestPostgresThreadWorkOrder(t *testing.T) {
	runThreadWorkOrder(t, postgresTicketStoreWithConfig(t, workConfig()))
}

// A run for any agent belongs to the agent that took it.
func TestPostgresThreadWorkOfTheAgentThatRan(t *testing.T) {
	store := postgresTicketStoreWithConfig(t, workConfig())
	w := &workTickets{t: t, store: store, names: map[string]string{}}
	w.start(w.add("any agent", "bakery", "anna", ""), AgentAutomatic)
	query := ThreadWorkQuery{Agent: "codex", Open: everyProject, Limit: 20, FinishedLimit: 5}
	w.want("before", query, nil, nil, nil, nil)
	w.claim()
	w.want("after", query, []string{"any agent"}, nil, nil, nil)
}

// Times without a fraction, and with a shorter one, are in the order they happened.
func TestSQLiteThreadWorkFinishedInOneSecond(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "work.db"), workConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	w := &workTickets{t: t, store: store, names: map[string]string{}}
	for _, at := range []string{"2026-12-27T09:00:00.5Z", "2026-12-27T09:00:00Z", "2026-12-27T09:00:00.51Z"} {
		id := w.add(at, "bakery", "anna", "bob")
		w.complete(id)
		if _, err := store.db.Exec(`UPDATE factory_threads SET completed_at=$1 WHERE id=$2`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	w.want("one second", ThreadWorkQuery{Person: "bob", Open: everyProject, Limit: 1, FinishedLimit: 3}, nil, nil, nil,
		[]string{"2026-12-27T09:00:00.51Z", "2026-12-27T09:00:00.5Z", "2026-12-27T09:00:00Z"})
}

// workTickets makes tickets and remembers their tasks by ID.
type workTickets struct {
	t      *testing.T
	store  ThreadStore
	names  map[string]string
	claims int
}

func (w *workTickets) add(name, project, by, owner string) string {
	w.t.Helper()
	made, _, err := w.store.CreateTicketAs(name, by, Ticket{Repository: project, Task: name, Owner: owner})
	if err != nil {
		w.t.Fatal(err)
	}
	w.names[made.Thread.ID] = name
	return made.Thread.ID
}

// start queues a run of the agent on the ticket. end does the oldest queued run.
func (w *workTickets) start(id, agent string) {
	w.t.Helper()
	if _, err := w.store.AssignThreadAgentAs(id, "start-"+id, "root", true, agent, true); err != nil {
		w.t.Fatal(err)
	}
}

// claim takes the oldest queued run. PostgreSQL gives a run that names an agent only to a Worker that has it.
func (w *workTickets) claim() AttemptHandle {
	w.t.Helper()
	claim, err := AttemptClaim{}, error(nil)
	if postgres, ok := w.store.(*PostgresStore); ok {
		w.claims++
		claim, err = postgres.ClaimRemoteAttemptWithHarness(w.t.Context(), fmt.Sprint("claim-", w.claims), "worker", "boot", []string{"bakery", "shop"}, false, []string{"codex", "claude"},
			[]HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "one"}, {Agent: "claude", Revision: 1, Provider: "local", Model: "two"}})
	} else {
		claim, err = w.store.ClaimNextAttempt()
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return claim.Attempt
}

func (w *workTickets) end(status Status, question string) {
	w.t.Helper()
	attempt, err := w.claim(), error(nil)
	if question != "" {
		err = w.store.RecordVerificationEvidenceForAttempt(attempt, VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: &AwaitingAnswer{Question: question}})
	}
	if err == nil {
		err = w.store.FinishAttempt(attempt, status)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *workTickets) complete(id string) {
	w.t.Helper()
	if _, err := w.store.CompleteThreadAs(id, "root", true); err != nil {
		w.t.Fatal(err)
	}
}

func (w *workTickets) want(about string, query ThreadWorkQuery, working, next, waiting, finished []string) {
	w.t.Helper()
	got, err := w.store.ListThreadWork(w.t.Context(), query)
	if err != nil {
		w.t.Fatalf("%s: %v", about, err)
	}
	for _, group := range []struct {
		name string
		got  ThreadWorkGroup
		want []string
	}{{"working", got.Working, working}, {"next", got.Next, next}, {"waiting", got.Waiting, waiting}, {"finished", got.Finished, finished}} {
		names := []string{}
		for _, thread := range group.got.Threads {
			names = append(names, w.names[thread.ID])
		}
		if !slices.Equal(names, group.want) && len(names)+len(group.want) > 0 || group.got.More {
			w.t.Errorf("%s, %s: %q (more %v), want %q", about, group.name, names, group.got.More, group.want)
		}
	}
}

func runThreadWork(t *testing.T, store ThreadStore) {
	w := &workTickets{t: t, store: store, names: map[string]string{}}
	// Runs go in the order they are queued, so each one ends before the next starts.
	run := func(name, project, by, owner, agent string, status Status, question string) string {
		id := w.add(name, project, by, owner)
		w.start(id, agent)
		if owner == "" {
			if _, err := store.AssignThreadOwnerAs(id, by, false, ""); err != nil {
				t.Fatal(err)
			}
		}
		w.end(status, question)
		return id
	}
	run("review", "bakery", "anna", "bob", "codex", StatusSucceeded, "")
	run("question", "bakery", "anna", "bob", "codex", StatusSucceeded, "Rye or wheat?")
	run("failed", "bakery", "anna", "bob", "codex", StatusFailed, "")
	run("stopped", "bakery", "anna", "bob", "codex", StatusCanceled, "")
	run("only made, failed", "bakery", "bob", "", "claude", StatusFailed, "")
	run("only made", "bakery", "bob", "", "claude", StatusSucceeded, "")
	w.complete(run("done", "shop", "bob", "bob", "codex", StatusSucceeded, ""))
	w.complete(run("done by another", "shop", "bob", "anna", "codex", StatusSucceeded, ""))
	moved := run("given on", "shop", "anna", "anna", "codex", StatusSucceeded, "")
	if _, err := store.AssignThreadAgentAs(moved, "", "root", true, "claude", true); err != nil {
		t.Fatal(err)
	}
	w.start(w.add("running", "shop", "anna", "bob"), "codex")
	w.claim()
	w.start(w.add("queued", "shop", "anna", "bob"), "codex")
	w.start(w.add("queued for anna", "shop", "bob", "anna"), "claude")
	w.add("todo", "bakery", "anna", "bob")
	yes := true
	if _, err := store.MoveThreadAs(w.add("backlog", "bakery", "anna", "bob"), "bob", false, "", "", &yes); err != nil {
		t.Fatal(err)
	}
	w.add("todo of nobody", "bakery", "bob", "")

	all := func(query ThreadWorkQuery) ThreadWorkQuery {
		query.Open, query.Limit, query.FinishedLimit = everyProject, 20, 5
		return query
	}
	w.want("an admin reads bob", all(ThreadWorkQuery{Person: "bob"}),
		[]string{"queued", "running"}, []string{"todo"}, []string{"only made", "only made, failed", "stopped", "failed", "question", "review"}, []string{"done"})
	w.want("bob reads himself", all(ThreadWorkQuery{Person: "bob", Reader: "bob"}),
		[]string{"queued", "running"}, []string{"todo"}, []string{"only made", "only made, failed", "stopped", "failed", "question", "review"}, []string{"done"})
	// A review waits for the person it is assigned to, and a question for its maker too.
	w.want("anna reads herself", all(ThreadWorkQuery{Person: "anna", Reader: "anna"}),
		[]string{"queued for anna", "given on"}, nil, []string{"question"}, []string{"done by another"})
	w.want("an admin reads codex", all(ThreadWorkQuery{Agent: "codex"}),
		[]string{"queued", "running"}, nil, []string{"stopped", "failed", "question", "review"}, []string{"done by another", "done"})
	w.want("an admin reads claude", all(ThreadWorkQuery{Agent: "claude"}),
		[]string{"queued for anna", "given on"}, nil, []string{"only made", "only made, failed"}, nil)

	// Carl holds nothing. He is not told that an agent asked a question, nor who made a ticket.
	carl := func(query ThreadWorkQuery, projects ...string) ThreadWorkQuery {
		query = all(query)
		query.Reader, query.Projects = "carl", projects
		return query
	}
	w.want("carl reads bob", carl(ThreadWorkQuery{Person: "bob"}, "bakery", "shop"),
		[]string{"queued", "running", "question"}, []string{"todo"}, []string{"stopped", "failed", "review"}, []string{"done"})
	w.want("carl reads bob's bakery", carl(ThreadWorkQuery{Person: "bob"}, "bakery"),
		[]string{"question"}, []string{"todo"}, []string{"stopped", "failed", "review"}, nil)
	w.want("carl reads codex in the bakery", carl(ThreadWorkQuery{Agent: "codex"}, "bakery"),
		[]string{"question"}, nil, []string{"stopped", "failed", "review"}, nil)
	w.want("carl reads no project", carl(ThreadWorkQuery{Person: "bob"}), nil, nil, nil, nil)
	closed := all(ThreadWorkQuery{Person: "bob", Reader: "bob"})
	closed.Open = OpenProjects{Aliases: []string{"shop"}}
	w.want("bob after the bakery closed", closed, []string{"queued", "running"}, nil, nil, []string{"done"})

	for name, query := range map[string]ThreadWorkQuery{
		"nobody": {Limit: 1, FinishedLimit: 1}, "two": {Person: "bob", Agent: "codex", Limit: 1, FinishedLimit: 1}, "no limit": {Person: "bob"},
	} {
		if _, err := store.ListThreadWork(t.Context(), query); err != ErrInvalidInput {
			t.Errorf("%s: %v, want ErrInvalidInput", name, err)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.ListThreadWork(canceled, all(ThreadWorkQuery{Person: "bob"})); err == nil {
		t.Error("a canceled read gave an answer")
	}
}

func runThreadWorkOrder(t *testing.T, store ThreadStore) {
	w := &workTickets{t: t, store: store, names: map[string]string{}}
	due := func(id, day string) string {
		if _, err := store.AssignThreadDatesAs(id, "root", true, day, nil); err != nil {
			t.Fatal(err)
		}
		return id
	}
	w.add("low", "bakery", "anna", "bob")
	due(w.add("later", "bakery", "anna", "bob"), "2026-12-31")
	w.add("middle", "bakery", "anna", "bob")
	due(w.add("soon", "bakery", "anna", "bob"), "2026-12-28")
	due(w.add("soon and higher", "bakery", "anna", "bob"), "2026-12-28")
	first, second, third := w.add("first", "bakery", "anna", "bob"), w.add("second", "bakery", "anna", "bob"), w.add("third", "bakery", "anna", "bob")
	w.complete(second)
	w.complete(third)
	w.complete(first)
	query := ThreadWorkQuery{Person: "bob", Open: everyProject, Limit: 20, FinishedLimit: 5}
	next := []string{"soon and higher", "soon", "later", "middle", "low"}
	w.want("all", query, nil, next, nil, []string{"first", "third", "second"})

	// A limit keeps the first ones and says that there are more, and only then.
	for limit := 1; limit <= 6; limit++ {
		query.Limit, query.FinishedLimit = limit, limit
		got, err := store.ListThreadWork(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Next.Threads) != min(limit, 5) || got.Next.More != (limit < 5) || w.names[got.Next.Threads[0].ID] != next[0] {
			t.Errorf("limit %d: %d next, more %v", limit, len(got.Next.Threads), got.Next.More)
		}
		if len(got.Finished.Threads) != min(limit, 3) || got.Finished.More != (limit < 3) || w.names[got.Finished.Threads[0].ID] != "first" {
			t.Errorf("limit %d: %d finished, more %v", limit, len(got.Finished.Threads), got.Finished.More)
		}
	}

	// Reviews that wait for somebody else do not hide the one below them.
	for i, owner := range []string{"anna", "bob", "bob", "bob"} {
		w.start(w.add(fmt.Sprint("review ", i), "bakery", "anna", owner), "codex")
		w.end(StatusSucceeded, "")
	}
	w.want("a full round of others", ThreadWorkQuery{Person: "anna", Open: everyProject, Limit: 1, FinishedLimit: 1}, nil, nil, []string{"review 0"}, nil)
}
