package restjobs

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

func TestPostgresGoalLimits(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL goal limit coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), goalLimitConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runGoalLimits(t, store)
}

func TestPostgresGoalProposalCapacity(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("needs PostgreSQL")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	s, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), goalLimitConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.CloseStore() }()
	g, err := s.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Launch"})
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := s.CreateTicketAs("plan", "alice", Ticket{Task: "Plan", Repository: "widget", PlanGoal: g.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Interrupt the admission after inserting the ticket, before committing the link.
	if _, err = s.db.Exec(`ALTER TABLE factory_goal_threads ADD CONSTRAINT interrupted CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= MaxGoalRequests; i++ {
		id := fmt.Sprintf("proposal-%d", i)
		p := GoalProposal{ID: id, Title: "Work", By: "pi", ByName: "Planner", ThreadID: plan.Thread.ID}
		if err = s.Propose(t.Context(), g.ID, "alice", p); err != nil {
			t.Fatal(err)
		}
		input := Ticket{Task: "Work", Repository: "widget", Proposal: id, ProposalGoal: g.ID}
		if i == 0 {
			if _, _, err = s.CreateTicketAs(id, "alice", input); err == nil {
				t.Fatal("expected interruption")
			}
			schema := currentTestSchema(t, s.db)
			if err = s.CloseStore(); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewPostgresStore(postgresDBForSchema(t, dsn, schema), goalLimitConfig())
			if err != nil {
				t.Fatal(err)
			}
			s = reopened
			var n int
			if err = s.db.QueryRow(`SELECT count(*) FROM factory_threads`).Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if _, err = s.db.Exec(`ALTER TABLE factory_goal_threads DROP CONSTRAINT interrupted`); err != nil {
				t.Fatal(err)
			}
		}
		_, _, err = s.CreateTicketAs(id, "alice", input)
		if i < MaxGoalRequests && err != nil || i == MaxGoalRequests && !errors.Is(err, ErrGoalLimit) {
			t.Fatal(i, err)
		}
	}
	ids, err := s.ListGoalThreadIDs(g.ID)
	if err != nil || len(ids) != MaxGoalRequests {
		t.Fatal(len(ids), err)
	}
	var n int
	if err = s.db.QueryRow(`SELECT count(*) FROM factory_threads`).Scan(&n); err != nil || n != MaxGoalRequests+1 {
		t.Fatal(n, err)
	}
}
