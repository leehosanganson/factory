package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func readyBlocker(t *testing.T, s blockerTestStore) (PendingStart, string) {
	t.Helper()
	create := func(task string) string {
		ticket, _, err := s.CreateTicketAs(t.Name()+task, "alice", Ticket{Task: task, Repository: "widget", Owner: "bob"})
		if err != nil {
			t.Fatal(err)
		}
		return ticket.Thread.ID
	}
	id, b := create("Publish"), create("Check")
	if err := s.SetBlockerAs(id, b, "alice", false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetThreadWorkingAs(id, "alice", false, true); !errors.Is(err, ErrOwnedByOther) {
		t.Errorf("owner conflict: %v", err)
	}
	if _, err := s.AssignThreadAgentAs(id, "", "alice", false, "codex", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishKeptThreadAs(b, "alice", false, NoRun, "kept"); err != nil {
		t.Fatal(err)
	}
	ready, err := s.ReadyStarts(t.Context())
	if err != nil || len(ready) != 1 || ready[0].ThreadID != id {
		t.Fatalf("ready: %v %v", ready, err)
	}
	return ready[0], b
}

func TestPostgresBlockerAdmissionAccess(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		people, ok := s.(interface{ SetProjectPeople(ProjectPeople) })
		if !ok {
			t.Error("account status unavailable at admission")
		}
		for _, mode := range []string{"disabled", "revoked"} {
			t.Run(mode, func(t *testing.T) {
				enabled := true
				if ok {
					people.SetProjectPeople(ProjectPeople{IsAdmin: func(string) bool { return false }, IsEnabled: func(string) bool { return enabled }})
				}
				p, _ := readyBlocker(t, s)
				if mode == "disabled" {
					enabled = false
				} else {
					_, err := s.(ProjectAccessStore).SetProjectAccess(t.Context(), ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"})
					if errors.Is(err, ErrProjectAccessUnsupported) {
						t.Skip("this store cannot limit a project")
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				if err := s.ReleaseStart(p, ""); err != nil {
					t.Fatal(err)
				}
				links, err := s.Blockers(t.Context(), []string{p.ThreadID})
				if err != nil || links[p.ThreadID].Reason != CannotStart || links[p.ThreadID].Pending {
					t.Fatalf("lost access: %v %v", links, err)
				}
				snap, err := s.GetThread(p.ThreadID)
				if err != nil || len(snap.Jobs) != 0 {
					t.Fatalf("started after %s: %v", mode, err)
				}
			})
		}
	})
}

func TestPostgresBlockerReopenConcurrency(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		for _, mode := range []string{"before", "after", "manual", "working", "concurrent"} {
			t.Run(mode, func(t *testing.T) {
				p, b := readyBlocker(t, s)
				reopen := func() error { _, err := s.ReopenKeptThreadAs(b, "alice", false, "kept"); return err }
				start := func() error { return s.ReleaseStart(p, "") }
				var x, y error
				switch mode {
				case "before":
					x = reopen()
					y = start()
				case "after":
					x = start()
					y = reopen()
				case "manual":
					_, _, _, x = s.AdmitThreadJobAs(p.ThreadID, "manual", "alice", Request{Task: "manual", Repository: "widget"})
					y = reopen()
				case "working":
					_, x = s.SetThreadWorkingAs(p.ThreadID, "bob", false, true)
					y = reopen()
				case "concurrent":
					x, y = raceBlockers(start, reopen)
				}
				if x != nil || y != nil {
					t.Fatal(x, y)
				}
				snap, err := s.GetThread(p.ThreadID)
				if err != nil {
					t.Fatal(err)
				}
				started := len(snap.Jobs) > 0 || snap.Thread.StartedAt != nil
				if mode != "concurrent" && started != (mode != "before") {
					t.Fatal("unexpected start", started)
				}
				links, err := s.Blockers(t.Context(), []string{p.ThreadID, b})
				if err != nil || links[p.ThreadID].Pending == started || (len(links[p.ThreadID].WaitingFor) > 0) == started || (len(links[b].Blocks) > 0) == started {
					t.Errorf("started=%v links=%v err=%v", started, links, err)
				}
				ready, err := s.ReadyStarts(t.Context())
				if err != nil || len(ready) != 0 {
					t.Fatalf("still ready: %v %v", ready, err)
				}
				if !started {
					if _, err := s.CompleteThreadAs(b, "alice", false); err != nil {
						t.Fatal(err)
					}
					if err := start(); err != nil {
						t.Fatal(err)
					}
					snap, err = s.GetThread(p.ThreadID)
					if err != nil || len(snap.Jobs) != 1 {
						t.Fatal("waiting request did not resume", err)
					}
				}
			})
		}
	})
}

func TestPostgresBlockerHandInFullQueue(t *testing.T) {
	for _, steps := range []int{0, 5} {
		t.Run(map[int]string{0: "refused", 5: "human"}[steps], func(t *testing.T) {
			cfg := testConfig()
			cfg.QueueCapacity = 1
			cfg.MaxConcurrentJobs = 1
			s := postgresTicketStoreWithConfig(t, cfg)
			p, _ := readyBlocker(t, s)
			var fill string
			for _, task := range []string{"one", "two"} {
				ticket, _, err := s.CreateTicketAs(task, "alice", Ticket{Repository: "widget", Task: task})
				if err != nil {
					t.Fatal(err)
				}
				a, err := s.AssignThreadAgentAs(ticket.Thread.ID, "", "alice", false, AgentAutomatic, true)
				if err != nil {
					t.Fatal(err)
				}
				fill = a.Job.ID
			}
			tx, err := s.db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			reason, err := s.giveTicketTx(t.Context(), tx, HandInAssignment{Actor: "alice", Agent: p.Agent, ThreadID: p.ThreadID, Repository: "widget", Name: "Alex"}, steps)
			if err != nil || steps == 0 && reason != "the queue is full" || steps == 5 && reason != "" {
				t.Fatal(reason, err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Cancel(fill); err != nil {
				t.Fatal(err)
			}
			ready, err := s.ReadyStarts(t.Context())
			if err != nil || steps == 0 && (len(ready) != 1 || ready[0] != p) || steps == 5 && len(ready) != 0 {
				t.Errorf("ready: %v %v", ready, err)
			}
			if err := s.ReleaseStart(p, ""); err != nil {
				t.Fatal(err)
			}
			snap, err := s.GetThread(p.ThreadID)
			if err != nil || (len(snap.Jobs) == 1) != (steps == 0) {
				t.Fatalf("unexpected job count %d %v", len(snap.Jobs), err)
			}
		})
	}
}

// A waiting ticket shows its blockers on the Board, so the Board must hear when one finishes or opens again.
func TestPostgresBlockerCompletionIsReported(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		id, b := boardTicket(t, s, "waits"), boardTicket(t, s, "blocker")
		if err := s.SetBlockerAs(id, b, "alice", false, true); err != nil {
			t.Fatal(err)
		}
		watch := watchChanges(t, s.(ThreadChangeStore))
		watch.quiet(300 * time.Millisecond)
		if _, err := s.FinishKeptThreadAs(b, "alice", false, NoRun, "kept"); err != nil {
			t.Fatal(err)
		}
		watch.expect("a finished blocker", id)
		watch.quiet(300 * time.Millisecond)
		if _, err := s.ReopenKeptThreadAs(b, "alice", false, "kept"); err != nil {
			t.Fatal(err)
		}
		watch.expect("a reopened blocker", id)
	})
}

// A release waits for a change of access that has begun, and the other way round.
func TestPostgresBlockerReleaseAndRevocation(t *testing.T) {
	change := ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}
	setup := func(t *testing.T) (*PostgresStore, PendingStart) {
		s := postgresTicketStoreWithConfig(t, testConfig())
		s.db.SetMaxOpenConns(4)
		s.SetProjectPeople(ProjectPeople{IsAdmin: func(string) bool { return false }, IsEnabled: func(string) bool { return true }})
		p, _ := readyBlocker(t, s)
		return s, p
	}
	waits := func(t *testing.T, what string, run func() error) chan error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- run() }()
		select {
		case err := <-done:
			t.Errorf("%s did not wait", what)
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
		return done
	}
	check := func(t *testing.T, s *PostgresStore, p PendingStart, reason string, runs int) {
		t.Helper()
		links, err := s.Blockers(t.Context(), []string{p.ThreadID})
		if err != nil {
			t.Fatal(err)
		}
		snap, err := s.GetThread(p.ThreadID)
		if err != nil || len(snap.Jobs) != runs || links[p.ThreadID].Reason != reason || links[p.ThreadID].Pending {
			t.Fatalf("%d runs, %+v, %v", len(snap.Jobs), links[p.ThreadID], err)
		}
	}
	t.Run("revocation first", func(t *testing.T) {
		s, p := setup(t)
		held, finish := make(chan struct{}), make(chan struct{})
		revoked := make(chan error, 1)
		go func() {
			revoked <- changeProjectAccess(t.Context(), s.db, lockProjectAccess, func(ctx context.Context, tx *sql.Tx) error {
				_, err := setProjectAccessTx(ctx, tx, change, `request_json::jsonb->>'repository'`)
				close(held)
				<-finish
				return err
			})
		}()
		<-held
		done := waits(t, "the release", func() error { return s.ReleaseStart(p, "") })
		close(finish)
		if err := <-revoked; err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		check(t, s, p, CannotStart, 0)
	})
	t.Run("release first", func(t *testing.T) {
		s, p := setup(t)
		tx, err := s.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
			t.Fatal(err)
		}
		if err := releaseStart(s, &s.projectAdmin, p, "", true)(t.Context(), tx, p.ThreadID); err != nil {
			t.Fatal(err)
		}
		done := waits(t, "the revocation", func() error { _, err := s.SetProjectAccess(context.Background(), change); return err })
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		check(t, s, p, "", 1)
	})
	t.Run("together", func(t *testing.T) {
		s, p := setup(t)
		x, y := raceBlockers(func() error { return s.ReleaseStart(p, "") }, func() error { _, err := s.SetProjectAccess(context.Background(), change); return err })
		if x != nil || y != nil {
			t.Fatal(x, y)
		}
		links, err := s.Blockers(t.Context(), []string{p.ThreadID})
		if err != nil {
			t.Fatal(err)
		}
		runs := 1
		if links[p.ThreadID].Reason != "" {
			runs = 0
		}
		check(t, s, p, links[p.ThreadID].Reason, runs)
	})
}

// An older Controller that sets the same agent without a start knows nothing about the waiting one.
func TestPostgresBlockerLegacySameAgent(t *testing.T) {
	s := postgresTicketStoreWithConfig(t, testConfig())
	p, b := readyBlocker(t, s)
	pending := func() bool {
		t.Helper()
		links, err := s.Blockers(t.Context(), []string{p.ThreadID})
		if err != nil {
			t.Fatal(err)
		}
		return links[p.ThreadID].Pending
	}
	// Nothing this version does to the ticket or its links ends the start, except another assignment.
	if _, err := s.ReopenKeptThreadAs(b, "alice", false, "kept"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetThreadPriorityAs(p.ThreadID, "alice", false, "high"); err != nil {
		t.Fatal(err)
	}
	other, _, err := s.CreateTicketAs("other", "alice", Ticket{Task: "other", Repository: "widget"})
	if err != nil {
		t.Fatal(err)
	}
	for _, add := range []bool{true, false} {
		if err := s.SetBlockerAs(p.ThreadID, other.Thread.ID, "alice", false, add); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CompleteThreadAs(b, "alice", false); err != nil {
		t.Fatal(err)
	}
	if !pending() {
		t.Fatal("this version lost the waiting start")
	}
	if _, err := s.db.Exec(`UPDATE factory_threads SET agent=$1 WHERE id=$2`, p.Agent, p.ThreadID); err != nil {
		t.Fatal(err)
	}
	if ready, err := s.ReadyStarts(t.Context()); err != nil || len(ready) != 0 || pending() {
		t.Fatalf("still waiting: %v %v", ready, err)
	}
}

func TestPostgresBlockerLimit(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		id := boardTicket(t, s, "waits")
		var first string
		for i := range 21 {
			b := boardTicket(t, s, fmt.Sprint("blocker ", i))
			if i == 0 {
				first = b
			}
			err := s.SetBlockerAs(id, b, "alice", false, true)
			if i < 20 && err != nil || i == 20 && !errors.Is(err, ErrBlockerLimit) {
				t.Fatal(i, err)
			}
			if i == 20 {
				// A link that is there already is still fine, and a finished blocker makes room.
				if err := s.SetBlockerAs(id, first, "alice", false, true); err != nil {
					t.Fatal(err)
				}
				if _, err := s.CompleteThreadAs(first, "alice", false); err != nil {
					t.Fatal(err)
				}
				if err := s.SetBlockerAs(id, b, "alice", false, true); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}

// One completion releases many tickets, and leaves alone those that wait for something else too.
func TestPostgresBlockerManyDependents(t *testing.T) {
	const many = 200
	cfg := testConfig()
	cfg.MaxRecords = 300
	eachBlockerStoreWith(t, cfg, func(t *testing.T, s blockerTestStore) {
		b, other := boardTicket(t, s, "blocker"), boardTicket(t, s, "other")
		ids := make([]string, many)
		for i := range ids {
			ids[i] = boardTicket(t, s, fmt.Sprint("waits ", i))
			if err := s.SetBlockerAs(ids[i], b, "alice", false, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.AssignThreadAgentAs(ids[i], "", "alice", false, "codex", true); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.SetBlockerAs(ids[0], other, "alice", false, true); err != nil {
			t.Fatal(err)
		}
		watch := watchChanges(t, s.(ThreadChangeStore))
		watch.quiet(300 * time.Millisecond)
		begin := time.Now()
		if _, err := s.CompleteThreadAs(b, "alice", false); err != nil {
			t.Fatal(err)
		}
		t.Logf("completed in %s", time.Since(begin))
		ready, err := s.ReadyStarts(t.Context())
		if err != nil || len(ready) != many-1 {
			t.Fatal(len(ready), err)
		}
		notices := map[string]int{}
		for _, id := range append(watch.expect("the completion", ids[many-1]), watch.quiet(1300*time.Millisecond)...) {
			notices[id]++
		}
		seen := map[string]bool{}
		for i, id := range ids {
			events, err := s.BlockerEvents(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if notices[id] != 1 {
				t.Fatalf("ticket %d has %d Board notices", i, notices[id])
			}
			const want = 3 // Added, then finished, and unblocked or the other one added.
			for _, event := range events {
				if event.ID == "" || seen[event.ID] {
					t.Fatalf("event %+v", event)
				}
				seen[event.ID] = true
			}
			if last := events[len(events)-1].Kind; len(events) != want || (last == "unblocked") != (i > 0) {
				t.Fatalf("ticket %d: %+v", i, events)
			}
		}
	})
}

// A finished blocker makes room for a new one, and undoing it then holds the ticket no more.
func TestPostgresBlockerLimitAndUndo(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		id := boardTicket(t, s, "waits")
		blockers := make([]string, 21)
		for i := range blockers {
			blockers[i] = boardTicket(t, s, fmt.Sprint("blocker ", i))
		}
		for _, b := range blockers[:20] {
			if err := s.SetBlockerAs(id, b, "alice", false, true); err != nil {
				t.Fatal(err)
			}
		}
		// The second one finishes first, but the first link is the oldest.
		for _, b := range []string{blockers[1], blockers[0]} {
			if _, err := s.FinishKeptThreadAs(b, "alice", false, NoRun, "kept"); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.SetBlockerAs(id, blockers[20], "alice", false, true); err != nil {
			t.Fatal(err)
		}
		for i, want := range []int{19, 20} {
			if _, err := s.ReopenKeptThreadAs(blockers[i], "alice", false, "kept"); err != nil {
				t.Fatal(err)
			}
			links, err := s.Blockers(t.Context(), []string{id, blockers[0]})
			if err != nil || len(links[id].WaitingFor) != want || len(links[blockers[0]].Blocks) != 0 {
				t.Fatalf("after undo %d the ticket waits for %d: %v", i, len(links[id].WaitingFor), err)
			}
		}
	})
}

func TestPostgresBlockerLimitRace(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		id := boardTicket(t, s, "waits")
		for i := range 19 {
			if err := s.SetBlockerAs(id, boardTicket(t, s, fmt.Sprint("blocker ", i)), "alice", false, true); err != nil {
				t.Fatal(err)
			}
		}
		left, right := boardTicket(t, s, "left"), boardTicket(t, s, "right")
		x, y := raceBlockers(func() error { return s.SetBlockerAs(id, left, "alice", false, true) }, func() error { return s.SetBlockerAs(id, right, "alice", false, true) })
		if !(x == nil && errors.Is(y, ErrBlockerLimit) || y == nil && errors.Is(x, ErrBlockerLimit)) {
			t.Fatal(x, y)
		}
		if links, err := s.Blockers(t.Context(), []string{id}); err != nil || len(links[id].WaitingFor) != 20 {
			t.Fatal(len(links[id].WaitingFor), err)
		}
	})
}

// Several links go in one change, which the Board hears about once.
func TestPostgresBlockerRemoveSeveral(t *testing.T) {
	cfg := testConfig()
	cfg.MaxEventsPerJob = 50
	eachBlockerStoreWith(t, cfg, func(t *testing.T, s blockerTestStore) {
		id := boardTicket(t, s, "waits")
		blockers := make([]string, 4)
		for i := range blockers {
			blockers[i] = boardTicket(t, s, fmt.Sprint("blocker ", i))
			if err := s.SetBlockerAs(id, blockers[i], "alice", false, true); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.AssignThreadAgentAs(id, "", "alice", false, "codex", true); err != nil {
			t.Fatal(err)
		}
		if err := s.RemoveBlockersAs(id, blockers, "mallory", false, nil); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		watch := watchChanges(t, s.(ThreadChangeStore))
		watch.quiet(300 * time.Millisecond)
		for _, step := range []struct {
			remove         []string
			waiting, ready int
			kinds          []string
		}{
			{blockers[:2], 2, 0, []string{"blocker_removed", "blocker_removed"}},
			{blockers, 0, 1, []string{"blocker_removed", "blocker_removed", "unblocked"}},
			{blockers, 0, 1, nil},
		} {
			before, err := s.BlockerEvents(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.RemoveBlockersAs(id, step.remove, "alice", false, nil); err != nil {
				t.Fatal(err)
			}
			after, err := s.BlockerEvents(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, event := range after[len(before):] {
				kinds = append(kinds, event.Kind)
			}
			links, err := s.Blockers(t.Context(), []string{id})
			if err != nil {
				t.Fatal(err)
			}
			ready, err := s.ReadyStarts(t.Context())
			if err != nil || len(links[id].WaitingFor) != step.waiting || len(ready) != step.ready || !slices.Equal(kinds, step.kinds) {
				t.Fatalf("%v %v %v %v", links[id], ready, kinds, err)
			}
			var seen []string
			if step.kinds != nil {
				seen = watch.expect("a removal", id)
			}
			seen = slices.DeleteFunc(append(seen, watch.quiet(1300*time.Millisecond)...), func(other string) bool { return other != id })
			if len(seen) > 1 {
				t.Fatalf("%d Board notices for %v", len(seen), step.kinds)
			}
		}
	})
}
