package restjobs

import (
	"errors"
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

func TestBlockerAdmissionAccess(t *testing.T) {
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

func TestBlockerReopenConcurrency(t *testing.T) {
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

func TestBlockerHandInFullQueue(t *testing.T) {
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
func TestBlockerCompletionIsReported(t *testing.T) {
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
