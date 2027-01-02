package restjobs

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/postgrestest"
)

func TestPostgresGitHubTicketBlocksStandaloneDispatch(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		req := provenanceRequest("work")
		p := req.IssueProvenance
		issue := GitHubIssue{Repository: strings.ToUpper(p.SourceRepository), Number: p.IssueNumber, State: "open", Version: "initial"}
		if _, _, err := s.CreateTicketAs("import", "alice", Ticket{Repository: req.Repository, Task: "quoted", GitHub: &issue}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.(Manager).AdmitAs("dispatch", "bob", req); !errors.Is(err, ErrProvenanceConflict) {
			t.Fatalf("standalone: %v", err)
		}
	})
}

func TestPostgresGitHubWebhookUpgrade(t *testing.T) {
	s := postgresTicketStore(t)
	ctx := t.Context()
	owner, err := s.RegisterIntakeOwner(ctx, "Acme/Widget", "ready", IntakeOwnerWebhook)
	if err != nil {
		t.Fatal(err)
	}
	req := provenanceRequest("work\n\n--- BEGIN UNTRUSTED ISSUE CONTEXT ---\nSource repository: Acme/Widget\nIssue number: 42\nTitle:\nFix")
	req.IssueProvenance = nil
	ticket, _, err := s.AdmitGitHubIssueWebhook(ctx, "old", strings.Repeat("a", 64), "admin", req, owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range rewindReviews(true) {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`DELETE FROM factory_rest_schema_migrations WHERE version >= (SELECT version FROM factory_rest_schema_migrations WHERE name LIKE '%job_reviews.sql')`); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if id, err := s.GitHubTicket(ctx, "acme/widget#42"); err != nil || id != ticket.Thread.ID {
		t.Fatalf("older webhook: %q %v", id, err)
	}
}

func TestPostgresGitHubEntryPairs(t *testing.T) {
	cfg := testConfig()
	cfg.QueueCapacity = 100
	cfg.MaxRecords = 100
	first := postgresTicketStoreWithConfig(t, cfg)
	second, err := NewPostgresStore(postgresDBForSchema(t, postgrestest.URL(t), currentTestSchema(t, first.db)), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer second.CloseStore()
	ctx := t.Context()
	if _, err := first.EnablePollerIntakeSource(ctx, "acme/issues", "dashboard", "admin"); err != nil {
		t.Fatal(err)
	}
	hook, err := first.RegisterIntakeOwner(ctx, "Acme/Issues", "hook", IntakeOwnerWebhook)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := first.RegisterIntakeOwner(ctx, "acme/issues", "cli", IntakeOwnerPoller)
	if err != nil {
		t.Fatal(err)
	}
	ways := []string{"manual", "hook", "dashboard", "cli", "jobs"}
	number := 0
	for i, a := range ways {
		for _, b := range ways[i:] {
			for _, order := range []string{"forward", "reverse", "race"} {
				number++
				t.Run(a+"-"+b+"-"+order, func(t *testing.T) {
					counts := func() (int, int) {
						var tickets, jobs int
						if err := first.db.QueryRow(`SELECT (SELECT count(*) FROM factory_threads),(SELECT count(*) FROM factory_jobs)`).Scan(&tickets, &jobs); err != nil {
							t.Fatal(err)
						}
						return tickets, jobs
					}
					beforeTickets, beforeJobs := counts()
					report := GitHubIssue{Repository: "ACME/issues", Number: number, State: "open", Version: "manual"}
					type result struct {
						way, id string
						replay  bool
						err     error
					}
					admit := func(s *PostgresStore, way, suffix string) result {
						key := fmt.Sprintf("issue-%d-%s", number, suffix)
						p := &IssueProvenance{Tracker: "github", SourceRepository: "acme/issues", IssueNumber: number, Version: strings.Repeat(suffix, 64), URL: fmt.Sprintf("https://github.com/acme/issues/issues/%d", number)}
						req := Request{Repository: "widget", Task: "work", Issue: &number, IssueProvenance: p}
						var snap ThreadSnapshot
						var replay bool
						var err error
						switch way {
						case "manual":
							snap, replay, err = s.CreateTicketAs(key, "alice", Ticket{Repository: "widget", GitHub: &report, Task: "quoted", Backlog: true})
						case "hook":
							req.IssueProvenance = nil
							snap, replay, err = s.AdmitGitHubIssueWebhook(ctx, key, p.Version, "admin", req, hook)
						case "dashboard":
							snap, replay, err = s.AdmitIssuePollerThread(ctx, key, "admin", req, way, IntakeOwner{SourceRepository: p.SourceRepository, TriggerLabel: way, Kind: IntakeOwnerPoller, Generation: 1})
						case "cli":
							snap, replay, err = s.AdmitIssuePollerThread(ctx, key, "github-issue-poller", req, way, cli)
						case "jobs":
							_, replay, err = s.AdmitAs(key, "alice", req)
						}
						return result{way, snap.Thread.ID, replay, err}
					}
					left, right := a, b
					if order == "reverse" {
						left, right = b, a
					}
					var one, two result
					if order == "race" {
						start := make(chan struct{})
						ch := make(chan result, 2)
						go func() { <-start; ch <- admit(first, left, "a") }()
						go func() { <-start; ch <- admit(second, right, "b") }()
						close(start)
						one, two = <-ch, <-ch
						if one.err != nil || one.replay || two.way == "jobs" && two.err == nil {
							one, two = two, one
						}
					} else {
						one = admit(first, left, "a")
						two = admit(second, right, "b")
					}
					if one.err != nil || one.replay {
						t.Fatalf("first: %+v", one)
					}
					wantID := one.id
					if two.way == "manual" {
						if one.way == "jobs" {
							wantID = two.id
						}
						if two.err != nil || two.id != wantID || two.replay != (one.way != "jobs") {
							t.Fatalf("manual: %+v after %+v", two, one)
						}
					} else if one.way == "jobs" && two.way == "jobs" {
						if two.err != nil {
							t.Fatal(two.err)
						}
					} else if !errors.Is(two.err, ErrProvenanceConflict) {
						t.Fatalf("second: %+v after %+v", two, one)
					}
					if got, err := first.GitHubTicket(ctx, report.Key()); err != nil || got != wantID {
						t.Fatalf("picker %q want %q: %v", got, wantID, err)
					}
					tickets, jobs := counts()
					wantTickets, wantJobs := 1, 1
					if one.way == "manual" {
						wantJobs = 0
					}
					if one.way == "jobs" && two.way != "manual" {
						wantTickets = 0
						if two.way == "jobs" {
							wantJobs = 2
						}
					}
					if tickets-beforeTickets != wantTickets || jobs-beforeJobs != wantJobs {
						t.Fatalf("added %d tickets and %d jobs, want %d and %d", tickets-beforeTickets, jobs-beforeJobs, wantTickets, wantJobs)
					}
					if wantID != "" {
						var n int
						if err := first.db.QueryRow(`SELECT count(*) FROM factory_thread_jobs WHERE thread_id=$1`, wantID).Scan(&n); err != nil || (n == 0) != (one.way == "manual" || one.way == "jobs") {
							t.Fatalf("jobs %d: %v", n, err)
						}
					}
				})
			}
		}
	}
	if due, err := first.DueGitHubTickets(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	} else {
		for _, id := range due {
			var report string
			if err := first.db.QueryRow(`SELECT github_issue FROM factory_threads WHERE id=$1`, id).Scan(&report); err != nil || report == "" {
				t.Fatalf("automatic ticket selected for refresh: %s", id)
			}
		}
	}
}
