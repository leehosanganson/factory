package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type blockerTestStore interface {
	ThreadStore
	BlockerStore
	EntryStore
}

func rewindBlockers(t *testing.T, db *sql.DB, postgres bool) {
	t.Helper()
	statements := []string{"DROP TABLE factory_review_claims", "DROP TABLE factory_job_reviews"}
	for _, name := range []string{"factory_guard_blocked_start", "factory_cancel_waiting_start", "factory_blocker_completion"} {
		if postgres {
			statements = append(statements, "DROP TRIGGER "+name+" ON factory_threads", "DROP FUNCTION "+name+"() CASCADE")
		} else {
			statements = append(statements, "DROP TRIGGER "+name)
		}
	}
	statements = append(statements, "DROP TABLE factory_thread_blockers", "DROP TABLE factory_thread_pending_start", "DROP TABLE factory_thread_blocker_events")
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBlockerLegacyWrites(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "legacy.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseStore()
		checkLegacyBlockerWrites(t, s, s.db)
	})
	t.Run("postgres", func(t *testing.T) {
		s := postgresTicketStoreWithConfig(t, testConfig())
		checkLegacyBlockerWrites(t, s, s.db)
	})
}

func checkLegacyBlockerWrites(t *testing.T, s blockerTestStore, db *sql.DB) {
	for _, tc := range []struct{ name, statement string }{
		{"complete", `UPDATE factory_threads SET completed_at='2026-01-01T00:00:00Z', completed_by='alice' WHERE id=$1`},
		{"delete", `DELETE FROM factory_threads WHERE id=$1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			create := func(key string) string {
				ticket, _, err := s.CreateTicketAs(tc.name+key, "alice", Ticket{Repository: "widget", Task: key})
				if err != nil {
					t.Fatal(err)
				}
				return ticket.Thread.ID
			}
			id, blocker := create("publish"), create("check")
			if err := s.SetBlockerAs(id, blocker, "alice", false, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.AssignThreadAgentAs(id, tc.name+"assign", "alice", false, "codex", true); err != nil {
				t.Fatal(err)
			}
			// A legacy assignment change invalidates the old request even if reversed.
			for _, stmt := range []string{`UPDATE factory_threads SET owner='bob',owner_changed_by='alice',owner_changed_at='2026-01-01T00:00:00Z' WHERE id=$1`, `UPDATE factory_threads SET agent='claude' WHERE id=$1`} {
				if _, err := db.Exec(stmt, id); err != nil {
					t.Fatal(err)
				}
				links, err := s.Blockers(t.Context(), []string{id})
				if err != nil || links[id].Pending {
					t.Errorf("legacy change %s left pending: %v %v", stmt, links, err)
				}
				if _, err := s.AssignThreadAgentAs(id, "", "alice", false, "codex", true); err != nil {
					t.Fatal(err)
				}
			}
			// An older Controller writes the ticket without knowing about pending starts.
			if _, err := db.Exec(`UPDATE factory_threads SET started_at=1 WHERE id=$1`, id); err == nil || !strings.Contains(err.Error(), "ticket is blocked") {
				t.Fatalf("legacy start: %v", err)
			}
			if _, err := db.Exec(tc.statement, blocker); err != nil {
				t.Fatal(err)
			}
			starts, err := s.ReadyStarts(t.Context())
			if err != nil || len(starts) != 1 || starts[0].ThreadID != id {
				t.Fatalf("pending after %s: %v, %v", tc.name, starts, err)
			}
			if err := s.ReleaseStart(starts[0], ""); err != nil {
				t.Fatal(err)
			}
			snap, err := s.GetThread(id)
			if err != nil || len(snap.Jobs) != 1 || snap.Jobs[0].Request.Agent != "codex" {
				t.Fatalf("released jobs: %v, %v", snap.Jobs, err)
			}
		})
	}
}

func TestBlockerRestartAndQueuePressure(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { checkBlockerRestart(t, false) })
	t.Run("postgres", func(t *testing.T) { checkBlockerRestart(t, true) })
}
func checkBlockerRestart(t *testing.T, postgres bool) {
	path := filepath.Join(privateSQLiteDir(t), "waiting.db")
	cfg := testConfig()
	cfg.QueueCapacity = 1
	cfg.MaxConcurrentJobs = 1
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	type durable interface {
		blockerTestStore
		CloseStore() error
	}
	var store durable
	var schema string
	if postgres {
		pg := postgresTicketStoreWithConfig(t, cfg)
		must(pg.db.QueryRow("SELECT current_schema()").Scan(&schema))
		store = pg
	} else {
		sqlite, err := OpenSQLiteStore(path, cfg)
		must(err)
		store = sqlite
	}
	create := func(key string) string {
		ticket, _, err := store.CreateTicketAs(key, "alice", Ticket{Repository: "widget", Task: key})
		must(err)
		return ticket.Thread.ID
	}
	id, b := create("publish"), create("check")
	must(store.SetBlockerAs(id, b, "alice", false, true))
	_, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true)
	must(err)
	for _, key := range []string{"fill one", "fill two"} {
		_, err = store.AssignThreadAgentAs(create(key), "", "alice", false, AgentAutomatic, true)
		must(err)
	}
	must(store.SetBlockerAs(id, b, "alice", false, false))
	starts, err := store.ReadyStarts(context.Background())
	must(err)
	if len(starts) != 1 {
		t.Fatal(starts)
	}
	if err := store.ReleaseStart(starts[0], ""); !errors.Is(err, ErrQueueFull) {
		t.Fatal(err)
	}
	must(store.CloseStore())
	cfg.QueueCapacity = 4
	var reopened durable
	if postgres {
		reopened, err = NewPostgresStore(postgresDBForSchema(t, os.Getenv("FACTORY_TEST_POSTGRES_URL"), schema), cfg)
	} else {
		reopened, err = OpenSQLiteStore(path, cfg)
	}
	must(err)
	defer reopened.CloseStore()
	ready, err := reopened.ReadyStarts(context.Background())
	must(err)
	if len(ready) != 1 || ready[0] != starts[0] {
		t.Fatal(ready)
	}
	must(reopened.ReleaseStart(ready[0], ""))
	must(reopened.ReleaseStart(ready[0], ""))
	snap, err := reopened.GetThread(id)
	must(err)
	if len(snap.Jobs) != 1 || snap.Jobs[0].Request.Agent != "codex" {
		t.Fatal(snap.Jobs)
	}
}

func TestBlockerConcurrency(t *testing.T) { eachBlockerStore(t, testBlockers) }
func eachBlockerStore(t *testing.T, check func(*testing.T, blockerTestStore)) {
	cfg := testConfig()
	cfg.MaxRecords = 50
	eachBlockerStoreWith(t, cfg, check)
}
func eachBlockerStoreWith(t *testing.T, cfg Config, check func(*testing.T, blockerTestStore)) {
	t.Run("memory", func(t *testing.T) {
		s, err := NewManager(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		check(t, s)
	})
	t.Run("sqlite", func(t *testing.T) {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "blockers.db"), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseStore()
		check(t, s)
	})
	t.Run("postgres", func(t *testing.T) {
		s := postgresTicketStoreWithConfig(t, cfg)
		// Test stores have one connection by default, which would put racing calls in a row.
		s.db.SetMaxOpenConns(4)
		check(t, s)
	})
}
func raceBlockers(a, b func() error) (error, error) {
	var wg sync.WaitGroup
	wg.Add(2)
	start := make(chan struct{})
	var x, y error
	go func() { defer wg.Done(); <-start; x = a() }()
	go func() { defer wg.Done(); <-start; y = b() }()
	close(start)
	wg.Wait()
	return x, y
}
func testBlockers(t *testing.T, s blockerTestStore) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	create := func(key string) string {
		snap, _, err := s.CreateTicketAs(key, "alice", Ticket{Task: key, Repository: "widget", Owner: "bob"})
		must(err)
		return snap.Thread.ID
	}
	add := func(id, b string) error { return s.SetBlockerAs(id, b, "alice", false, true) }
	finish := func(id string) error { _, err := s.CompleteThreadAs(id, "alice", false); return err }
	assign := func(id, agent string, start bool) {
		a, err := s.AssignThreadAgentAs(id, "", "bob", false, agent, start)
		must(err)
		if a.Job != nil {
			t.Fatal("started blocked work")
		}
	}
	drain := func() error {
		ready, err := s.ReadyStarts(ctx)
		if err != nil {
			return err
		}
		for _, p := range ready {
			if err := s.ReleaseStart(p, ""); err != nil {
				return err
			}
		}
		return nil
	}
	a, b, c := create("first"), create("second"), create("third")
	must(add(a, b))
	must(add(a, b))
	_, errReply := s.AddComment(ctx, Comment{Author: "carol", ThreadID: a, Key: "mention", Body: "@codex question", Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{"codex"}}, Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex", Name: "Alex"}}}})
	must(errReply)
	replies, errReply := s.ThreadReplies(ctx, a)
	must(errReply)
	if len(replies) != 1 {
		t.Fatal("reply-only mention did not run")
	}
	snapReply, errReply := s.GetThread(a)
	must(errReply)
	if len(snapReply.Jobs) != 0 {
		t.Fatal("mention started ticket")
	}
	must(add(b, c))
	for _, err := range []error{add(c, a), add(a, a)} {
		if !errors.Is(err, ErrBlockerCycle) {
			t.Fatalf("cycle: %v", err)
		}
	}
	x, y := raceBlockers(func() error { return add(c, a) }, func() error { return add(a, c) })
	if !errors.Is(x, ErrBlockerCycle) || y != nil {
		t.Fatalf("cycle: %v %v", x, y)
	}
	d, e := create("fourth"), create("fifth")
	x, y = raceBlockers(func() error { return add(d, e) }, func() error { return add(e, d) })
	if !(x == nil && errors.Is(y, ErrBlockerCycle) || y == nil && errors.Is(x, ErrBlockerCycle)) {
		t.Fatalf("opposites: %v %v", x, y)
	}
	id, l, r := create("waiting"), create("left"), create("right")
	must(add(id, l))
	must(add(id, r))
	assign(id, "claude", true)
	assign(id, "codex", true)
	_, _, _, err := s.AdmitThreadJobAs(id, "manual", "alice", Request{Task: "manual", Repository: "widget"})
	_, working := s.SetThreadWorkingAs(id, "bob", false, true)
	_, comment := s.AddComment(ctx, Comment{Key: "reply", ThreadID: id, Author: "bob", Body: "follow up", CanStart: true})
	for _, got := range []error{err, working, comment, finish(id)} {
		if !errors.Is(got, ErrThreadBlocked) {
			t.Fatalf("blocked start: %v", got)
		}
	}
	_, err = s.AddComment(ctx, Comment{Key: "note", ThreadID: id, Author: "bob", Body: "just a note", NoStart: true})
	must(err)
	x, y = raceBlockers(func() error { return finish(l) }, func() error { return finish(r) })
	must(x)
	must(y)
	links, err := s.Blockers(ctx, []string{id})
	must(err)
	if !links[id].Pending || len(links[id].WaitingFor) != 0 {
		t.Fatal(links)
	}
	x, y = raceBlockers(drain, drain)
	must(x)
	must(y)
	snap, err := s.GetThread(id)
	must(err)
	if len(snap.Jobs) != 1 || snap.Jobs[0].Submitter != "bob" || snap.Jobs[0].Request.Agent != "codex" {
		t.Fatalf("released jobs %v", snap.Jobs)
	}
	if !errors.Is(add(id, c), ErrBlockerState) {
		t.Fatal("added blocker after admission")
	}
	// Whoever asked for the waiting start becomes the owner when it starts, not before.
	unowned, _, err := s.CreateTicketAs("no owner", "alice", Ticket{Task: "no owner", Repository: "widget"})
	must(err)
	l = create("in front")
	must(add(unowned.Thread.ID, l))
	_, err = s.AssignThreadAgentAs(unowned.Thread.ID, "", "alice", false, "codex", true)
	must(err)
	snap, err = s.GetThread(unowned.Thread.ID)
	must(err)
	if snap.Thread.Owner != "" || len(snap.Jobs) != 0 {
		t.Fatalf("a waiting start already has owner %q and %d jobs", snap.Thread.Owner, len(snap.Jobs))
	}
	must(finish(l))
	must(drain())
	snap, err = s.GetThread(unowned.Thread.ID)
	must(err)
	if snap.Thread.Owner != "alice" || len(snap.Jobs) != 1 {
		t.Fatalf("released start has owner %q and %d jobs", snap.Thread.Owner, len(snap.Jobs))
	}
	id, l, r = create("race"), create("old"), create("new")
	must(add(id, l))
	assign(id, "claude", true)
	x, y = raceBlockers(func() error {
		if err := finish(l); err != nil {
			return err
		}
		return drain()
	}, func() error { return add(id, r) })
	must(x)
	if y != nil && !errors.Is(y, ErrBlockerState) {
		t.Fatal(y)
	}
	snap, err = s.GetThread(id)
	must(err)
	if (len(snap.Jobs) == 0) != (y == nil) {
		t.Fatalf("admission race: %v %d", y, len(snap.Jobs))
	}
	for _, agent := range []string{"", "codex", "person"} {
		id = create("no start " + agent)
		must(add(id, c))
		assign(id, "claude", true)
		if agent == "person" {
			_, err = s.AssignThreadOwnerAs(id, "alice", false, "alice")
			must(err)
		} else {
			assign(id, agent, false)
		}
		must(s.SetBlockerAs(id, c, "alice", false, false))
		must(drain())
		snap, err = s.GetThread(id)
		must(err)
		if len(snap.Jobs) != 0 {
			t.Fatal("canceled start ran")
		}
	}
}
