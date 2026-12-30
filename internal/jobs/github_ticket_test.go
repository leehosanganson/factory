package restjobs

import (
	"path/filepath"
	"testing"
	"time"
)

func raceGitHubTicket(t *testing.T, store ThreadStore) string {
	t.Helper()
	report := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", Body: "old", State: "open"}
	results := make(chan ThreadSnapshot, 2)
	for _, person := range []string{"alice", "bob"} {
		go func() {
			s, _, err := store.CreateTicketAs("import-"+person, person, Ticket{Repository: "widget", Backlog: true, Task: "quoted", GitHub: &report})
			if err != nil {
				t.Error(err)
			}
			results <- s
		}()
	}
	a, b := <-results, <-results
	if a.Thread.ID == "" || a.Thread.ID != b.Thread.ID || a.Thread.GitHub == nil || !a.Thread.Backlog || a.Thread.Owner != "" || len(a.Jobs) != 0 || SnapshotTitle(a) != "Fix" {
		t.Fatal("expected one idle ticket")
	}
	github := store.(GitHubTicketStore)
	ids, err := github.DueGitHubTickets(t.Context(), time.Now().Add(time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != a.Thread.ID {
		t.Fatalf("due: %v %v", ids, err)
	}
	next := report
	next.Title = "Edited"
	next.Version = "revision"
	next.State = "closed"
	if err := github.RefreshGitHubTicket(t.Context(), a.Thread.ID, report, next, "new quoted"); err != nil {
		t.Fatal(err)
	}
	if err := github.RefreshGitHubTicket(t.Context(), a.Thread.ID, report, report, "stale"); err != nil {
		t.Fatal(err)
	}
	checkGitHubTicket(t, store, a.Thread.ID)
	return a.Thread.ID
}
func checkGitHubTicket(t *testing.T, store ThreadStore, id string) {
	t.Helper()
	s, err := store.GetThread(id)
	if err != nil || s.Thread.GitHub == nil || s.Thread.GitHub.State != "closed" || SnapshotTitle(s) != "Edited" || s.Thread.Task != "new quoted" {
		t.Fatalf("missing update: %v", err)
	}
}
func TestGitHubTicketAssignmentChecksLockedVersion(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		initial := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", State: "open", Version: "v1"}
		ticket, _, err := store.CreateTicketAs("issue", "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: &initial})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Thread.ID
		updated := initial
		updated.Version = "v2"
		updated.Changed = true
		if err := store.(GitHubTicketStore).RefreshGitHubTicket(t.Context(), id, initial, updated, "updated"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true, initial.Version); err != ErrIssueChanged {
			t.Fatalf("stale start: %v", err)
		}
		assignment, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true, updated.Version)
		if err != nil || assignment.Job == nil || assignment.Job.Request.Task != "updated" || assignment.Thread.Thread.GitHub.Changed || len(assignment.Thread.Jobs) != 1 {
			t.Fatalf("current start: %v", err)
		}
	})
}

func TestGitHubTicketCancelsWaitingStart(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, store blockerTestStore) {
		ctx := t.Context()
		report := GitHubIssue{ID: 123, Repository: "octo/widget", Number: 42, Title: "Fix", State: "open", Version: "v1"}
		ticket, _, err := store.CreateTicketAs("issue", "alice", Ticket{Repository: "widget", Task: "quoted", GitHub: &report})
		if err != nil {
			t.Fatal(err)
		}
		blocker, _, err := store.CreateTicketAs("check", "alice", Ticket{Repository: "widget", Task: "Check"})
		if err != nil {
			t.Fatal(err)
		}
		id := ticket.Thread.ID
		if err := store.SetBlockerAs(id, blocker.Thread.ID, "alice", false, true); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadAgentAs(id, "assign", "alice", false, "codex", true, report.Version); err != nil {
			t.Fatal(err)
		}
		if err := store.SetBlockerAs(id, blocker.Thread.ID, "alice", false, false); err != nil {
			t.Fatal(err)
		}
		ready, err := store.ReadyStarts(ctx)
		if err != nil || len(ready) != 1 {
			t.Fatalf("waiting starts: %v, %v", ready, err)
		}
		if err := store.ReleaseStart(ready[0], ""); err != nil {
			t.Fatal(err)
		}
		if s, err := store.GetThread(id); err != nil || len(s.Jobs) != 0 {
			t.Fatal("cached report started without release check")
		}
		// Reassign so the close/reopen check starts from a live waiting request.
		if err := store.SetBlockerAs(id, blocker.Thread.ID, "alice", false, true); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AssignThreadAgentAs(id, "reassign", "alice", false, "codex", true, report.Version); err != nil {
			t.Fatal(err)
		}
		if err := store.SetBlockerAs(id, blocker.Thread.ID, "alice", false, false); err != nil {
			t.Fatal(err)
		}
		ready, err = store.ReadyStarts(ctx)
		if err != nil || len(ready) != 1 {
			t.Fatal("missing reassignment")
		}
		ready[0].IssueVersion = report.Version
		closed := report
		closed.State = "closed"
		github := store.(GitHubTicketStore)
		if err := github.RefreshGitHubTicket(ctx, id, report, closed, "quoted"); err != nil {
			t.Fatal(err)
		}
		if err := github.RefreshGitHubTicket(ctx, id, closed, report, "quoted"); err != nil {
			t.Fatal(err)
		}
		if err := store.ReleaseStart(ready[0], ""); err != nil {
			t.Fatal(err)
		}
		snap, err := store.GetThread(id)
		if err != nil || len(snap.Jobs) != 0 {
			t.Fatalf("a reopened issue must not start from an earlier assignment: %v, %v", snap.Jobs, err)
		}
	})
}

func TestGitHubTicketMemory(t *testing.T) { raceGitHubTicket(t, testManager(t, testConfig())) }
func TestGitHubTicketSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "tickets.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	id := raceGitHubTicket(t, store)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	again, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer again.CloseStore()
	checkGitHubTicket(t, again, id)
}
func TestPostgresGitHubTicket(t *testing.T) { raceGitHubTicket(t, postgresTicketStore(t)) }
