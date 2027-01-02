package restjobs

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/leehosanganson/factory/internal/postgrestest"
)

func TestPersonWorking(t *testing.T) { forEachWorkStore(t, runPersonWorking) }
func TestPostgresPersonWorking(t *testing.T) {
	runPersonWorking(t, postgresTicketStoreWithConfig(t, workConfig()))
}

func runPersonWorking(t *testing.T, store ThreadStore) {
	w := &workTickets{t: t, store: store, names: map[string]string{}}
	start := func(id, actor string, working bool) ThreadSnapshot {
		t.Helper()
		got, err := store.SetThreadWorkingAs(id, actor, false, working)
		if err != nil || (got.Thread.StartedAt != nil) != working || got.Thread.Status != ThreadStatusTodo {
			t.Fatalf("working %v: %+v %v", working, got.Thread, err)
		}
		return got
	}
	id := w.add("bread", "bakery", "alice", "")
	first := start(id, "alice", true)
	if first.Thread.Owner != "alice" || first.Thread.OwnerChangedBy != "alice" || !reflect.DeepEqual(first, start(id, "alice", true)) {
		t.Fatal("self-assignment or replay changed ticket")
	}
	if got, err := store.AssignThreadOwnerAs(id, "alice", false, "alice"); err != nil || !reflect.DeepEqual(first.Thread, got.Thread) {
		t.Fatalf("same owner changed ticket: %+v %v", got.Thread, err)
	}
	q := ThreadWorkQuery{Person: "alice", Open: everyProject, Limit: 20, FinishedLimit: 5}
	w.want("started", q, []string{"bread"}, nil, nil, nil)
	stopped := start(id, "alice", false)
	if stopped.Thread.Owner != "alice" || !reflect.DeepEqual(stopped, start(id, "alice", false)) {
		t.Fatal("stop or replay changed owner or time")
	}
	w.want("stopped", q, nil, []string{"bread"}, nil, nil)
	for _, owner := range []string{"bob", ""} {
		start(id, stopped.Thread.Owner, true)
		var err error
		stopped, err = store.AssignThreadOwnerAs(id, "alice", false, owner)
		if err != nil || stopped.Thread.StartedAt != nil || stopped.Thread.Owner != owner {
			t.Fatalf("reassigned: %+v %v", stopped.Thread, err)
		}
	}
	start(id, "alice", true)
	done, err := store.FinishKeptThreadAs(id, "alice", false, NoRun, NoRun)
	if err != nil || done.Thread.StartedAt != nil || done.Thread.CompletedAt == nil {
		t.Fatalf("complete: %+v %v", done.Thread, err)
	}
	if _, err := store.SetThreadWorkingAs(id, "alice", false, true); !errors.Is(err, ErrNotPlain) {
		t.Fatalf("complete: %v", err)
	}
	reopened, err := store.ReopenKeptThreadAs(id, "alice", false, NoRun)
	if err != nil || DeriveThreadState(SummarizeThread(reopened)) != ThreadStateTodo {
		t.Fatalf("reopened: %+v %v", reopened.Thread, err)
	}

	// The ticket names an agent for later, but a person works on it.
	later := w.add("cake", "bakery", "alice", "")
	if _, err := store.AssignThreadAgentAs(later, "", "alice", false, "claude", false); err != nil {
		t.Fatal(err)
	}
	agent := ThreadWorkQuery{Agent: "claude", Open: everyProject, Limit: 20, FinishedLimit: 5}
	w.want("agent waits", agent, nil, []string{"cake"}, nil, nil)
	start(later, "alice", true)
	w.want("person works", agent, nil, nil, nil, nil)
	start(later, "alice", false)
	w.want("agent waits again", agent, nil, []string{"cake"}, nil, nil)

	t.Run("Sources", func(t *testing.T) {
		goal, err := store.(GoalStore).CreateGoal("alice", GoalInput{Repository: "shop", Name: "Launch"})
		if err != nil {
			t.Fatal(err)
		}
		plan, _, err := store.CreateTicketAs("plan", "alice", Ticket{Task: "Plan", Repository: "shop", PlanGoal: goal.ID})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := store.SetThreadWorkingAs(plan.Thread.ID, "alice", false, true); err != nil || DeriveThreadState(SummarizeThread(got)) != ThreadStateWorking {
			t.Fatalf("plan: %+v %v", got.Thread, err)
		}
		if schedules, ok := store.(scheduleKindStore); ok {
			schedules.SetScheduleDirectory(bobDirectory(false))
			schedule := personSchedule(t, schedules, "scheduled")
			run, err := schedules.RunScheduleNow(schedule.ID, "alice", false)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := store.SetThreadWorkingAs(run.ThreadID, "bob", false, true); err != nil || DeriveThreadState(SummarizeThread(got)) != ThreadStateWorking {
				t.Fatalf("scheduled: %+v %v", got.Thread, err)
			}
		}
	})
	for _, status := range []Status{StatusSucceeded, StatusFailed, StatusCanceled} {
		id := w.add(string(status), "shop", "alice", "bob")
		start(id, "bob", true)
		w.start(id, "codex")
		w.end(status, "")
		got, err := store.GetThread(id)
		if err != nil || got.Thread.StartedAt != nil {
			t.Fatalf("after %s: %+v %v", status, got.Thread, err)
		}
		for _, working := range []bool{true, false} {
			if _, err := store.SetThreadWorkingAs(id, "bob", false, working); !errors.Is(err, ErrNotPlain) {
				t.Fatalf("after %s: %v", status, err)
			}
		}
	}
	race := w.add("race", "shop", "alice", "")
	results := make(chan error, 2)
	for _, who := range []string{"alice", "root"} {
		go func() { _, err := store.SetThreadWorkingAs(race, who, who == "root", true); results <- err }()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrOwnedByOther) {
		t.Fatalf("concurrent starts: %v %v", a, b)
	}
	other := w.add("queue", "shop", "alice", "alice")
	go func() { _, err := store.SetThreadWorkingAs(other, "alice", false, true); results <- err }()
	_, _, _, err = store.AdmitThreadJobAs(other, "queue-job", "alice", Request{Repository: "shop", Task: "queue"})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-results; err != nil && !errors.Is(err, ErrNotPlain) {
		t.Fatal(err)
	}
	got, err := store.GetThread(other)
	if err != nil || got.Thread.StartedAt != nil || len(got.Jobs) != 1 {
		t.Fatalf("queued: %+v %v", got.Thread, err)
	}
}

func TestPersonWorkingRestart(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "working.db")
	first := openBoardSQLite(t, path)
	checkPersonRestart(t, first, func() ThreadStore { return openBoardSQLite(t, path) })
}
func TestPostgresPersonWorkingRestart(t *testing.T) {
	first := postgresTicketStore(t)
	var schema string
	if err := first.db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	checkPersonRestart(t, first, func() ThreadStore {
		second, err := NewPostgresStore(postgresDBForSchema(t, postgrestest.URL(t), schema), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = second.CloseStore() })
		return second
	})
}
func checkPersonRestart(t *testing.T, first interface {
	ThreadStore
	CloseStore() error
}, reopen func() ThreadStore) {
	id := boardTicket(t, first, "restart")
	started, err := first.SetThreadWorkingAs(id, "alice", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.CloseStore(); err != nil {
		t.Fatal(err)
	}
	got, err := reopen().GetThread(id)
	if err != nil || got.Thread.StartedAt == nil || !got.Thread.StartedAt.Equal(*started.Thread.StartedAt) {
		t.Fatalf("restart: %+v %v", got.Thread, err)
	}
}
