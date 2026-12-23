package restjobs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func goalTestConfig() Config {
	config := testConfig()
	config.MaxTaskBytes = 256
	return config
}

// goalLimitConfig admits the 201 requests the request cap needs without
// tripping the queue or record limits.
func goalLimitConfig() Config {
	config := goalTestConfig()
	config.QueueCapacity = 1000
	config.MaxRecords = 1000
	return config
}

func goalTestThread(t *testing.T, store ThreadStore, key, repository string) string {
	t.Helper()
	created, _, err := store.AdmitThreadAs(key, "alice", Request{Repository: repository, Task: "Plan the spring menu"})
	if err != nil {
		t.Fatalf("admit thread %s: %v", key, err)
	}
	return created.Thread.ID
}

func checkGoalAssignment(t *testing.T, store GoalStore) {
	t.Helper()
	g, err := store.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Menu", Owner: "bob", DueDate: "2028-02-29"})
	if err != nil || g.Owner != "bob" || g.DueDate != "2028-02-29" {
		t.Fatalf("create: %+v %v", g, err)
	}
	if err := store.DeleteGoal(g.ID, "bob", false); !errors.Is(err, ErrGoalForbidden) {
		t.Fatalf("owner delete: %v", err)
	}
	update := GoalUpdate{Name: new("Lunch"), Closed: new(true)}
	saved, err := store.UpdateGoal(g.ID, "bob", false, update)
	if err != nil || saved.ClosedAt == nil || saved.Owner != g.Owner || saved.DueDate != g.DueDate {
		t.Fatalf("owner update: %+v %v", saved, err)
	}
	due := "2028-03-01"
	dated, err := store.UpdateGoal(g.ID, "alice", false, GoalUpdate{DueDate: &due})
	if err != nil || dated.DueDate != due || dated.Name != "Lunch" || dated.Owner != "bob" || dated.ClosedAt == nil || !dated.ClosedAt.Equal(*saved.ClosedAt) {
		t.Fatalf("a date change must keep the name, owner and closed state: %+v %v", dated, err)
	}
	invalid := "2027-02-29"
	update.DueDate = &invalid
	if _, err := store.UpdateGoal(g.ID, "alice", false, update); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad date: %v", err)
	}
	empty := ""
	update.Owner, update.DueDate = &empty, &empty
	if _, err := store.UpdateGoal(g.ID, "bob", false, update); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateGoal(g.ID, "bob", false, update); !errors.Is(err, ErrGoalForbidden) {
		t.Fatalf("former owner update: %v", err)
	}
	if got, err := store.GetGoal(g.ID); err != nil || got.Owner != "" || got.DueDate != "" {
		t.Fatalf("clear: %+v %v", got, err)
	}
	if err := store.DeleteGoal(g.ID, "alice", false); err != nil {
		t.Fatal(err)
	}
}

// runGoalContract holds every store backend to the same Goal rules.
func runGoalContract(t *testing.T, store interface {
	GoalStore
	ThreadStore
}) {
	t.Helper()
	checkGoalAssignment(t, store)
	goal, err := store.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Launch the spring menu", Description: "Menu is live\nPrices checked"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(goal.ID, "goal_") || goal.Repository != "widget" || goal.Name != "Launch the spring menu" || goal.Description != "Menu is live\nPrices checked" || goal.CreatedBy != "alice" || goal.Owner != "" || goal.DueDate != "" || goal.ClosedAt != nil {
		t.Fatalf("created goal = %+v", goal)
	}
	other, err := store.CreateGoal("bob", GoalInput{Repository: "gadget", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetGoal(goal.ID); err != nil || got.Name != goal.Name {
		t.Fatalf("get goal = %+v err=%v", got, err)
	}
	if _, err := store.GetGoal("goal_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing goal error = %v, want ErrNotFound", err)
	}
	if widget, err := store.ListGoals("widget"); err != nil || len(widget) != 1 || widget[0].ID != goal.ID {
		t.Fatalf("widget goals = %+v err=%v", widget, err)
	}
	if all, err := store.ListGoals(""); err != nil || len(all) != 2 || all[1].ID != other.ID {
		t.Fatalf("all goals = %+v err=%v", all, err)
	}
	for name, input := range map[string]GoalInput{
		"blank name":          {Repository: "widget", Name: "  "},
		"name too long":       {Repository: "widget", Name: strings.Repeat("n", 81)},
		"control in name":     {Repository: "widget", Name: "bad\nname"},
		"description too big": {Repository: "widget", Name: "name", Description: strings.Repeat("d", 1001)},
		"blank project":       {Repository: " ", Name: "name"},
	} {
		if _, err := store.CreateGoal("alice", input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: create error = %v, want ErrInvalidInput", name, err)
		}
	}
	if _, err := store.CreateGoal(legacySharedPrincipalID, GoalInput{Repository: "widget", Name: "shared"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("legacy shared creator error = %v, want ErrInvalidInput", err)
	}

	if _, err := store.UpdateGoal(goal.ID, "bob", false, GoalUpdate{Name: new("Hijacked")}); !errors.Is(err, ErrGoalForbidden) {
		t.Fatalf("non-owner update error = %v, want ErrGoalForbidden", err)
	}
	if err := store.DeleteGoal(goal.ID, "bob", false); !errors.Is(err, ErrGoalForbidden) {
		t.Fatalf("non-owner delete error = %v, want ErrGoalForbidden", err)
	}
	renamed, err := store.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Name: new("Spring menu"), Description: new("Done")})
	if err != nil || renamed.Name != "Spring menu" || renamed.Description != "Done" || renamed.Repository != "widget" || renamed.ClosedAt != nil {
		t.Fatalf("owner update = %+v err=%v", renamed, err)
	}
	closed, err := store.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Name: new("Spring menu"), Closed: new(true)})
	if err != nil || closed.ClosedAt == nil {
		t.Fatalf("close goal = %+v err=%v", closed, err)
	}
	stillClosed, err := store.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Name: new("Spring menu"), Closed: new(true)})
	if err != nil || stillClosed.ClosedAt == nil || !stillClosed.ClosedAt.Equal(*closed.ClosedAt) {
		t.Fatalf("repeated close = %+v err=%v, want the original closed time", stillClosed, err)
	}
	reopened, err := store.UpdateGoal(goal.ID, "bob", true, GoalUpdate{Name: new("Spring menu"), Closed: new(false)})
	if err != nil || reopened.ClosedAt != nil {
		t.Fatalf("operator reopen = %+v err=%v", reopened, err)
	}

	first := goalTestThread(t, store, "goal-first", "widget")
	second := goalTestThread(t, store, "goal-second", "widget")
	foreign := goalTestThread(t, store, "goal-foreign", "gadget")
	if err := store.SetThreadGoal("alice", first, goal.ID, "gadget", false); !errors.Is(err, ErrGoalProjectMismatch) {
		t.Fatalf("cross-project attach error = %v, want ErrGoalProjectMismatch", err)
	}
	if err := store.SetThreadGoal("alice", foreign, goal.ID, "gadget", false); !errors.Is(err, ErrGoalProjectMismatch) {
		t.Fatalf("foreign request attach error = %v, want ErrGoalProjectMismatch", err)
	}
	if err := store.SetThreadGoal("alice", "thread_missing", goal.ID, "widget", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing request attach error = %v, want ErrNotFound", err)
	}
	if err := store.SetThreadGoal("alice", first, goal.ID, "widget", false); err != nil {
		t.Fatalf("attach first = %v", err)
	}
	if err := store.SetThreadGoal("alice", second, goal.ID, "widget", false); err != nil {
		t.Fatalf("attach second = %v", err)
	}
	if goalID, err := store.ThreadGoalID(first); err != nil || goalID != goal.ID {
		t.Fatalf("first goal = %q err=%v", goalID, err)
	}
	if ids, err := store.ListGoalThreadIDs(goal.ID); err != nil || len(ids) != 2 {
		t.Fatalf("goal requests = %v err=%v, want two", ids, err)
	}

	if _, err := store.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Name: new("Spring menu"), Closed: new(true)}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetThreadGoal("alice", foreign, other.ID, "gadget", false); err != nil {
		t.Fatalf("attach to open gadget goal = %v", err)
	}
	if err := store.SetThreadGoal("alice", goalTestThread(t, store, "goal-closed", "widget"), goal.ID, "widget", false); !errors.Is(err, ErrGoalClosed) {
		t.Fatalf("closed goal attach error = %v, want ErrGoalClosed", err)
	}
	if err := store.SetThreadGoal("alice", first, "", "widget", false); err != nil {
		t.Fatalf("detach while closed = %v", err)
	}
	if goalID, err := store.ThreadGoalID(first); err != nil || goalID != "" {
		t.Fatalf("detached goal = %q err=%v, want empty", goalID, err)
	}
	if _, err := store.UpdateGoal(goal.ID, "alice", false, GoalUpdate{Name: new("Spring menu"), Closed: new(false)}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetThreadGoal("alice", first, goal.ID, "widget", false); err != nil {
		t.Fatalf("re-attach after reopen = %v", err)
	}

	if err := store.DeleteGoal(goal.ID, "alice", false); err != nil {
		t.Fatalf("delete goal = %v", err)
	}
	if goalID, err := store.ThreadGoalID(first); err != nil || goalID != "" {
		t.Fatalf("request after goal delete = %q err=%v, want detached", goalID, err)
	}
	if ids, err := store.ListGoalThreadIDs(goal.ID); !errors.Is(err, ErrNotFound) || ids != nil {
		t.Fatalf("deleted goal requests = %v err=%v, want ErrNotFound", ids, err)
	}
	if _, err := store.GetThread(first); err != nil {
		t.Fatalf("request survives goal delete: %v", err)
	}
}

func runGoalLimits(t *testing.T, store interface {
	GoalStore
	ThreadStore
}) {
	t.Helper()
	for i := 0; i < MaxGoals; i++ {
		if _, err := store.CreateGoal("alice", GoalInput{Repository: "widget", Name: fmt.Sprintf("Goal %d", i)}); err != nil {
			t.Fatalf("goal %d: %v", i, err)
		}
	}
	if _, err := store.CreateGoal("alice", GoalInput{Repository: "widget", Name: "one too many"}); !errors.Is(err, ErrGoalLimit) {
		t.Fatalf("goal limit error = %v, want ErrGoalLimit", err)
	}
	full, err := store.ListGoals("widget")
	if err != nil || len(full) != MaxGoals {
		t.Fatalf("goals = %d err=%v", len(full), err)
	}
	target := full[0].ID
	for i := 0; i < MaxGoalRequests; i++ {
		id := goalTestThread(t, store, fmt.Sprintf("cap-%d", i), "widget")
		if err := store.SetThreadGoal("alice", id, target, "widget", false); err != nil {
			t.Fatalf("attach %d: %v", i, err)
		}
	}
	overflow := goalTestThread(t, store, "cap-overflow", "widget")
	if err := store.SetThreadGoal("alice", overflow, target, "widget", false); !errors.Is(err, ErrGoalLimit) {
		t.Fatalf("request cap error = %v, want ErrGoalLimit", err)
	}
}

func TestGoalContractMemory(t *testing.T) {
	manager := testManager(t, goalTestConfig())
	runGoalContract(t, manager)
}

// Only the memory store removes Requests, so this removal case is not part of the shared contract.
func TestGoalMembershipEndsWhenRequestIsRemoved(t *testing.T) {
	manager := testManager(t, goalTestConfig())
	goal, err := manager.CreateGoal("alice", GoalInput{Repository: "widget", Name: "Menu"})
	if err != nil {
		t.Fatal(err)
	}
	removed := goalTestThread(t, manager, "goal-removed", "widget")
	if err := manager.SetThreadGoal("alice", removed, goal.ID, "widget", false); err != nil {
		t.Fatalf("attach error = %v", err)
	}
	manager.mu.Lock()
	manager.removeJobLocked(manager.jobs[manager.threads[removed].initialJobID])
	manager.mu.Unlock()
	if _, err := manager.GetThread(removed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed request error = %v, want ErrNotFound", err)
	}
	if ids, err := manager.ListGoalThreadIDs(goal.ID); err != nil || len(ids) != 0 {
		t.Fatalf("goal members after removal = %v err=%v, want none", ids, err)
	}
	if goalID, err := manager.ThreadGoalID(removed); err != nil || goalID != "" {
		t.Fatalf("removed request goal = %q err=%v, want none", goalID, err)
	}
}

func TestGoalContractSQLite(t *testing.T) {
	store, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "goals.db"), goalTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runGoalContract(t, store)
}

func TestGoalLimitsMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("creates the full goal and request caps")
	}
	runGoalLimits(t, testManager(t, goalLimitConfig()))
}

func TestGoalLimitsSQLite(t *testing.T) {
	if testing.Short() {
		t.Skip("creates the full goal and request caps")
	}
	store, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "goal-limits.db"), goalLimitConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runGoalLimits(t, store)
}

func TestPostgresGoalContract(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL goal coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), goalTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runGoalContract(t, store)
}
