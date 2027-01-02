package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leehosanganson/factory/internal/postgrestest"
)

// latestVersion is the schema version a store has once every embedded migration ran.
func latestVersion(t *testing.T, names func() ([]string, error)) int {
	t.Helper()
	files, err := names()
	if err != nil || len(files) == 0 {
		t.Fatalf("embedded migrations=(%d,%v)", len(files), err)
	}
	return len(files)
}

func rewindAgentTaskCount(ledger string) []string {
	stmts := []string{`ALTER TABLE factory_threads DROP COLUMN agent_tasks_added`, `DELETE FROM ` + ledger + ` WHERE name LIKE '%agent_tasks_added.sql'`}
	if ledger == "factory_rest_schema_migrations" {
		stmts = append(stmts, `ALTER TABLE factory_notebook_homes DROP COLUMN import_undoable`, `DELETE FROM `+ledger+` WHERE name LIKE '%notebook_import.sql'`)
	}
	return stmts
}

func rewindTicketSteps(postgres bool) []string {
	ledger := "factory_schema_migrations"
	if postgres {
		ledger = "factory_rest_schema_migrations"
	}
	stmts := []string{
		`ALTER TABLE factory_thread_jobs DROP COLUMN line`,
		`DELETE FROM ` + ledger + ` WHERE name LIKE '%run_lines.sql'`,
		`DROP TABLE factory_ticket_task_idempotency`,
		`DROP TABLE factory_ticket_task_waits`,
		`DROP TABLE factory_ticket_tasks`,
		// The migration after it goes too: the ledger has no gaps.
		`DELETE FROM ` + ledger + ` WHERE name LIKE '%ticket_tasks.sql' OR name LIKE '%note_work_without_ticket.sql'`,
		`DROP TABLE factory_returned_files`,
		`DROP TABLE factory_retired_parts`,
		`DELETE FROM ` + ledger + ` WHERE name LIKE '%returned_files.sql'`,
		`DROP TABLE factory_job_proof`,
		`DELETE FROM ` + ledger + ` WHERE name LIKE '%job_proof.sql'`,
		`DROP TABLE IF EXISTS factory_github_connections`,
		`DROP INDEX factory_github_ticket`,
		`DROP INDEX factory_github_due`,
		`ALTER TABLE factory_threads DROP COLUMN github_key`,
		`ALTER TABLE factory_threads DROP COLUMN github_issue`,
		`ALTER TABLE factory_threads DROP COLUMN github_reviewed`,
		`ALTER TABLE factory_threads DROP COLUMN github_checked`,
		`DELETE FROM ` + ledger + ` WHERE name LIKE '%github_issues.sql'`,
		`DROP TABLE IF EXISTS factory_github_check_waits`,
		`DELETE FROM ` + ledger + ` WHERE name LIKE '%github_checks.sql'`,
		`DROP TABLE factory_ticket_steps`,
	}
	if postgres {
		stmts = append([]string{
			`DROP TABLE factory_worker_codes, factory_worker_keys, factory_shared_workers, factory_worker_join_tries`,
			`DELETE FROM ` + ledger + ` WHERE name LIKE '%worker_keys.sql'`,
			`ALTER TABLE factory_ticket_steps DROP COLUMN new_plan, DROP COLUMN stuck`,
			`DELETE FROM ` + ledger + ` WHERE name LIKE '%ticket_corrections.sql'`,
		}, stmts...)
		stmts = append(stmts, `DROP TABLE factory_note_proposal_pictures, factory_removed_note_copies, factory_note_proposals, factory_note_snapshot_pages, factory_note_snapshot_pictures, factory_note_snapshots`,
			`DELETE FROM factory_rest_schema_migrations WHERE name LIKE '%note_proposals.sql' OR name LIKE '%note_proposal_pictures.sql' OR name LIKE '%note_decision.sql' OR name LIKE '%note_replies.sql'`,
			`DROP TABLE factory_project_check_problems`, `DELETE FROM factory_rest_schema_migrations WHERE name LIKE '%project_check_problems.sql'`,
			`ALTER TABLE factory_threads DROP COLUMN personal_step`,
			`ALTER TABLE factory_threads ADD CONSTRAINT factory_threads_check CHECK (NOT backlog OR (started_at IS NULL AND completed_at IS NULL AND initial_job_id IS NULL))`)
	}
	return append(append(rewindAgentTaskCount(ledger),
		`DROP TABLE factory_ticket_task_runs`,
		`ALTER TABLE factory_threads DROP COLUMN tasks_wait`,
		`ALTER TABLE factory_threads DROP COLUMN tasks_stopped`,
		`ALTER TABLE factory_threads DROP COLUMN tasks_started_by`,
		`DELETE FROM `+ledger+` WHERE name LIKE '%task_runs.sql' OR name LIKE '%task_answers.sql'`,
	), stmts...)
}

func rewindReviews(postgres bool) []string {
	return append(rewindTicketSteps(postgres), `DROP TABLE factory_review_claims`, `DROP TABLE factory_job_reviews`)
}

// rewindLastUpdated removes what the last-updated migration and the later ones added.
func rewindLastUpdated(postgres bool) []string {
	trigger := `DROP TRIGGER factory_job_status_time`
	if postgres {
		trigger = `DROP FUNCTION factory_job_status_changed CASCADE`
	}
	return append(rewindReviews(postgres), trigger, `ALTER TABLE factory_jobs DROP COLUMN status_changed_at`, `ALTER TABLE factory_threads DROP COLUMN changed_at`,
		`ALTER TABLE factory_threads DROP COLUMN changed_by`, `ALTER TABLE factory_threads DROP COLUMN changed_by_kind`)
}

// rewindBoardMigration removes everything the board migration and the later ones added, so a test can write
// rows as an older version did and migrate them again.
func rewindBoardMigration(t *testing.T, db *sql.DB, postgres bool) {
	rewindBlockers(t, db, postgres)
	t.Helper()
	statements := []string{`DROP TABLE factory_work_copies`, `DROP TABLE factory_asset_ids`, `DROP TABLE factory_files`, `ALTER TABLE factory_schedules DROP COLUMN time_zone`, `DROP TABLE factory_events`, `DROP TABLE factory_canvas_places`, `DROP TABLE factory_agent_keys`, `ALTER TABLE factory_threads DROP COLUMN via`, `ALTER TABLE factory_thread_entries DROP COLUMN via`, `DROP TABLE factory_project_group_folders`, `DROP TABLE factory_project_groups`, `ALTER TABLE factory_threads DROP COLUMN kept_job_id`, `ALTER TABLE factory_schedules DROP COLUMN pause_reason`, `DROP TABLE factory_project_members`, `DROP TABLE factory_project_access`, `ALTER TABLE factory_goals DROP COLUMN owner`, `ALTER TABLE factory_goals DROP COLUMN due_date`, `DROP TABLE factory_dashboard_links`, `DROP TABLE factory_dashboard_sessions`, `DROP INDEX factory_threads_list_sequence_idx`, `DROP TABLE factory_live_page_comments`}
	statements = append(statements, `DROP INDEX factory_plans`, `ALTER TABLE factory_threads DROP COLUMN plan_goal`)
	statements = append(statements, rewindLastUpdated(postgres)...)
	collect := func(query, format string) {
		rows, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var name, table string
			if err := rows.Scan(&name, &table); err != nil {
				t.Fatal(err)
			}
			statements = append(statements, fmt.Sprintf(format, name, table))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	ledger, version := "factory_schema_migrations", 40
	if postgres {
		statements = append(statements, `DROP TABLE factory_goal_proposals, factory_goal_accept_keys`)
		statements = append(statements, `DROP TABLE factory_deliveries`, `ALTER TABLE factory_jobs DROP COLUMN assignment_steps`, `DROP INDEX factory_threads_finished_idx`, `DROP INDEX factory_jobs_agent_idx`, `DROP INDEX factory_rest_remote_claims_agent_idx`, `DROP TABLE factory_rest_hand_ins`, `DROP TABLE factory_note_version_files, factory_note_files, factory_note_versions, factory_notes, factory_notebook_homes`)
		ledger, version = "factory_rest_schema_migrations", 42 // PostgreSQL versions count the files
		collect(`SELECT p.proname,'' FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=current_schema() AND p.proname LIKE 'factory_board_%'`, `DROP FUNCTION %s%s CASCADE`)
	} else {
		collect(`SELECT name,'' FROM sqlite_master WHERE type='trigger' AND name LIKE 'factory_board_%'`, `DROP TRIGGER IF EXISTS %s%s`)
		statements = append(statements, `DROP TABLE factory_thread_changes`)
	}
	ownership := "factory_worker_ownership"
	if postgres {
		ownership = "factory_rest_worker_ownership"
	}
	statements = append(statements, `DROP TABLE factory_thread_criteria`, `DROP TABLE factory_thread_assets`, `DROP TABLE factory_job_steps`, `ALTER TABLE factory_thread_entries DROP COLUMN live_batch`, `ALTER TABLE factory_thread_entries DROP COLUMN live_generation`, `ALTER TABLE factory_thread_entries DROP COLUMN live_state`, fmt.Sprintf(`ALTER TABLE %s DROP COLUMN live_notes_generation`, ownership))
	statements = append(statements, `ALTER TABLE factory_schedules DROP COLUMN assignee_kind`, `ALTER TABLE factory_schedules DROP COLUMN assignee_agent`, `ALTER TABLE factory_schedules DROP COLUMN assignee_owner`)
	if postgres {
		statements = append(statements, `ALTER TABLE factory_schedule_runs DROP COLUMN thread_id`)
	} else {
		runs, err := migrationFiles.ReadFile("migrations/0023_schedule_runs.sql")
		if err != nil {
			t.Fatal(err)
		}
		statements = append(statements, `DROP TABLE factory_schedule_runs`, string(runs))
	}
	statements = append(statements, `ALTER TABLE factory_threads DROP COLUMN backlog`, `ALTER TABLE factory_threads DROP COLUMN started_at`, `ALTER TABLE factory_threads DROP COLUMN start_date`, `ALTER TABLE factory_thread_entries DROP COLUMN stop_agent`, `DROP INDEX factory_threads_position_idx`,
		`ALTER TABLE factory_threads DROP COLUMN priority`, `ALTER TABLE factory_threads DROP COLUMN labels`, `ALTER TABLE factory_threads DROP COLUMN position`,
		fmt.Sprintf(`DELETE FROM %s WHERE version>=%d`, ledger, version))
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("rewind %q: %v", statement, err)
		}
	}
}

func TestParseThreadLabels(t *testing.T) {
	long := strings.Repeat("é", MaxThreadLabelRunes)
	got, err := ParseThreadLabels([]string{" Design ", "bug", long})
	if err != nil || !slices.Equal(got, []string{"Design", "bug", long}) {
		t.Fatalf("labels=(%q,%v), want them trimmed in the order given", got, err)
	}
	for name, labels := range map[string][]string{
		"blank": {"  "}, "too long": {long + "e"}, "control character": {"a\tb"}, "newline at the end": {"a\n"}, "invalid text": {"\xff"},
		"same word in another case": {"Design", " design "}, "six": {"a", "b", "c", "d", "e", "f"},
	} {
		if _, err := ParseThreadLabels(labels); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: error=%v, want ErrInvalidInput", name, err)
		}
	}
}

func boardTicket(t *testing.T, store ThreadStore, key string) string {
	t.Helper()
	ticket, _, err := store.CreateTicketAs(key, "alice", Ticket{Repository: "widget", Task: key})
	if err != nil {
		t.Fatal(err)
	}
	return ticket.Thread.ID
}

func boardIDs(t *testing.T, store ThreadStore) []string {
	t.Helper()
	page, err := store.ListThreads(t.Context(), 0, 0, MaxThreadListLimit)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(page.Threads))
	for i, row := range page.Threads {
		if i > 0 && row.Position >= page.Threads[i-1].Position {
			t.Fatalf("position %d is not under %d", row.Position, page.Threads[i-1].Position)
		}
		ids = append(ids, row.ID)
	}
	return ids
}

func runThreadBoardStore(t *testing.T, store ThreadStore) {
	t.Helper()
	d, c, b, a := boardTicket(t, store, "d"), boardTicket(t, store, "c"), boardTicket(t, store, "b"), boardTicket(t, store, "a")
	expect := func(step string, want ...string) {
		t.Helper()
		if got := boardIDs(t, store); !slices.Equal(got, want) {
			t.Fatalf("%s: order=%v, want %v", step, got, want)
		}
	}
	move := func(id, above, below string) ThreadSnapshot {
		t.Helper()
		snapshot, err := store.MoveThreadAs(id, "alice", false, above, below, nil)
		if err != nil {
			t.Fatalf("move: %v", err)
		}
		return snapshot
	}
	expect("untouched board is newest first", a, b, c, d)

	t.Run("fields", func(t *testing.T) {
		fresh, err := store.GetThread(a)
		if err != nil || fresh.Thread.Priority != "" || fresh.Thread.Labels != nil {
			t.Fatalf("new ticket=(%+v,%v), want no priority or labels", fresh.Thread, err)
		}
		if diff := fresh.Thread.Position - fresh.Thread.CreatedAt.UnixMicro(); diff < 0 || diff > 10 {
			t.Fatalf("position is %d microseconds from the creation time", diff)
		}
		if _, err := store.SetThreadPriorityAs(a, "alice", false, "high"); err != nil {
			t.Fatal(err)
		}
		set, err := store.SetThreadLabelsAs(a, "alice", false, []string{" Zebra ", "Ant"})
		if err != nil || set.Thread.Priority != "high" || !slices.Equal(set.Thread.Labels, []string{"Zebra", "Ant"}) {
			t.Fatalf("set=(%+v,%v), want high and both labels in order", set.Thread, err)
		}
		page, err := store.ListThreadsForPrincipal(t.Context(), "alice", OpenProjects{All: true}, 0, 0, 1)
		if err != nil || page.Threads[0].Priority != "high" || !slices.Equal(page.Threads[0].Labels, []string{"Zebra", "Ant"}) || page.Threads[0].Position != fresh.Thread.Position {
			t.Fatalf("listing=(%+v,%v), want the same fields", page.Threads, err)
		}
		if _, err := store.SetThreadPriorityAs(a, "alice", false, "soon"); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("unknown priority error=%v", err)
		}
		if _, err := store.SetThreadLabelsAs(a, "alice", false, []string{"x", "X"}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("repeated label error=%v", err)
		}
		if _, err := store.SetThreadPriorityAs(a, "alice", false, ""); err != nil {
			t.Fatal(err)
		}
		cleared, err := store.SetThreadLabelsAs(a, "alice", false, nil)
		if err != nil || cleared.Thread.Priority != "" || cleared.Thread.Labels != nil {
			t.Fatalf("cleared=(%+v,%v), want neither", cleared.Thread, err)
		}
	})

	t.Run("who may change", func(t *testing.T) {
		if _, err := store.AssignThreadOwnerAs(a, "alice", false, "bob"); err != nil {
			t.Fatal(err)
		}
		changes := map[string]func(id, actor string, operator bool) error{
			"priority": func(id, actor string, operator bool) error {
				_, err := store.SetThreadPriorityAs(id, actor, operator, "low")
				return err
			},
			"labels": func(id, actor string, operator bool) error {
				_, err := store.SetThreadLabelsAs(id, actor, operator, []string{"x"})
				return err
			},
			"position": func(id, actor string, operator bool) error {
				_, err := store.MoveThreadAs(id, actor, operator, "", b, nil)
				return err
			},
		}
		for name, change := range changes {
			if err := errors.Join(change(a, "alice", false), change(a, "bob", false), change(a, "ops", true)); err != nil {
				t.Errorf("%s by submitter, owner and operator: %v", name, err)
			}
			if err := change(a, "mallory", false); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s by a stranger error=%v, want ErrNotFound", name, err)
			}
			if err := change("missing", "ops", true); !errors.Is(err, ErrNotFound) {
				t.Errorf("%s on a missing ticket error=%v, want ErrNotFound", name, err)
			}
		}
	})

	t.Run("refused moves", func(t *testing.T) {
		for _, pair := range [][2]string{{"", ""}, {a, ""}, {"", a}, {b, b}} {
			if _, err := store.MoveThreadAs(a, "alice", false, pair[0], pair[1], nil); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("move beside %q error=%v, want ErrInvalidInput", pair, err)
			}
		}
		if _, err := store.MoveThreadAs(a, "alice", false, "missing", b, nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("missing neighbour error=%v, want ErrNotFound", err)
		}
	})
	expect("refused moves change nothing", a, b, c, d)

	move(d, a, b)
	expect("between two", a, d, b, c)
	move(c, "", a)
	expect("to the top", c, a, d, b)
	before := move(a, b, "").Thread.Position
	expect("to the bottom", c, d, b, a)
	if again := move(a, b, "").Thread.Position; again != before {
		t.Errorf("a ticket already in place moved from %d to %d", before, again)
	}
	move(a, d, c)
	expect("above decides when the two are no longer neighbours", c, d, a, b)

	// Halving the same gap runs out of whole numbers after about twenty moves; the rows then make room.
	order := []string{c, d, a, b}
	for i := range 60 {
		order[1], order[2] = order[2], order[1]
		move(order[1], order[0], order[2])
		if got := boardIDs(t, store); !slices.Equal(got, order) {
			t.Fatalf("move %d into the same gap: order=%v, want %v", i, got, order)
		}
	}

	top := boardTicket(t, store, "new")
	expect("a new ticket goes on top", append([]string{top}, order...)...)
}

// Paging follows the shared order: a ticket moved to the top is on the first page, and making room between
// rows while someone pages never hides a row. A ticket moved above the cursor is missed until the next read.
func runThreadBoardPaging(t *testing.T, store ThreadStore) {
	t.Helper()
	ids := make([]string, 6)
	for i := range ids {
		ids[len(ids)-1-i] = boardTicket(t, store, fmt.Sprintf("page-%d", i))
	}
	oldest := ids[5]
	if _, err := store.MoveThreadAs(oldest, "alice", false, "", ids[0], nil); err != nil {
		t.Fatal(err)
	}
	first, err := store.ListThreads(t.Context(), 0, 0, 2)
	if err != nil || len(first.Threads) != 2 || first.Threads[0].ID != oldest || first.Threads[1].ID != ids[0] || !first.HasMore {
		t.Fatalf("first page=(%+v,%v), want the moved ticket on top", first, err)
	}
	// Later tickets stay out of the pages that follow, and a respaced board only moves rows down.
	later := boardTicket(t, store, "page-later")
	for range 30 {
		if _, err := store.MoveThreadAs(ids[3], "alice", false, ids[1], ids[2], nil); err != nil {
			t.Fatal(err)
		}
		if _, err := store.MoveThreadAs(ids[2], "alice", false, ids[1], ids[3], nil); err != nil {
			t.Fatal(err)
		}
	}
	seen := []string{first.Threads[0].ID, first.Threads[1].ID}
	for page := first; page.HasMore; {
		if page, err = store.ListThreads(t.Context(), page.NextSequence, page.SnapshotSequence, 2); err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Threads {
			seen = append(seen, row.ID)
		}
	}
	if want := []string{oldest, ids[0], ids[1], ids[2], ids[3], ids[4]}; !slices.Equal(seen, want) || slices.Contains(seen, later) {
		t.Fatalf("paged rows=%v, want %v", seen, want)
	}
}

// Two people drop different tickets into the same gap at once: both land there, each at its own position.
func runConcurrentMoves(t *testing.T, stores ...ThreadStore) {
	t.Helper()
	store := stores[0]
	low, two, one, high := boardTicket(t, store, "low"), boardTicket(t, store, "two"), boardTicket(t, store, "one"), boardTicket(t, store, "high")
	for round := range 25 {
		var wait sync.WaitGroup
		errs := make([]error, 2)
		for i, id := range []string{one, two} {
			wait.Go(func() {
				_, errs[i] = stores[i%len(stores)].MoveThreadAs(id, "alice", false, high, low, nil)
			})
		}
		wait.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		got := boardIDs(t, store)
		if len(got) != 4 || got[0] != high || got[3] != low {
			t.Fatalf("round %d: order=%v, want both between %s and %s", round, got, high, low)
		}
	}
}

func runBacklog(t *testing.T, store ThreadStore) {
	yes := true
	for _, handoff := range []bool{false, true} {
		id := boardTicket(t, store, fmt.Sprintf("race-%t", handoff))
		var wait sync.WaitGroup
		var move, start error
		wait.Go(func() {
			if handoff {
				_, move = store.AssignThreadOwnerWithBacklogAs(id, "alice", false, "bob", &yes)
			} else {
				_, move = store.MoveThreadAs(id, "alice", false, "", "", &yes)
			}
		})
		wait.Go(func() { _, start = store.SetThreadWorkingAs(id, "bob", true, true) })
		wait.Wait()
		got, err := store.GetThread(id)
		if err != nil || start != nil || move != nil && !errors.Is(move, ErrNotPlain) || got.Thread.StartedAt == nil || got.Thread.Backlog || got.Thread.Owner != "bob" {
			t.Fatalf("handoff=%t: start=%v move=%v read=%v ticket=%+v", handoff, start, move, err, got.Thread)
		}
	}
	id := boardTicket(t, store, "now")
	later, _, err := store.CreateTicketAs("later", "alice", Ticket{Repository: "widget", Task: "Later", Backlog: true})
	if err != nil || !later.Thread.Backlog {
		t.Fatalf("create: %v", err)
	}
	no := false
	if _, err = store.MoveThreadAs(id, "bob", false, "", "", &yes); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger: %v", err)
	}
	moved, err := store.MoveThreadAs(id, "alice", false, "", later.Thread.ID, &yes)
	if err != nil || !moved.Thread.Backlog || moved.Thread.Position <= later.Thread.Position {
		t.Fatalf("move: %v", err)
	}
	assigned, err := store.AssignThreadOwnerAs(id, "alice", false, "bob")
	if err != nil || !assigned.Thread.Backlog {
		t.Fatalf("assign person: %v", err)
	}
	if _, err = store.MoveThreadAs(id, "alice", false, "", "", &no); !errors.Is(err, ErrOwnedByOther) {
		t.Fatalf("owner: %v", err)
	}
	started, err := store.SetThreadWorkingAs(id, "bob", false, true)
	if err != nil || started.Thread.Backlog {
		t.Fatalf("start: %v", err)
	}
	if _, err = store.MoveThreadAs(id, "bob", false, "", "", &yes); !errors.Is(err, ErrNotPlain) {
		t.Fatalf("stale: %v", err)
	}
	stopped, err := store.SetThreadWorkingAs(id, "bob", false, false)
	if err != nil || stopped.Thread.Backlog {
		t.Fatalf("stop: %v", err)
	}
	if _, err = store.AssignThreadAgentAs(later.Thread.ID, "start", "alice", false, "automatic", true); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetThread(later.Thread.ID)
	if err != nil || got.Thread.Backlog || len(got.Jobs) != 1 {
		t.Fatalf("agent: %v", err)
	}

	handed := boardTicket(t, store, "handed")
	before, err := store.GetThread(handed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.AssignThreadOwnerWithBacklogAs(handed, "alice", false, "bob", &yes); err != nil {
		t.Fatalf("handoff: %v", err)
	}
	got, err = store.GetThread(handed)
	if err != nil || !got.Thread.Backlog || got.Thread.Owner != "bob" || got.Thread.OwnerChangedBy != "alice" || got.Thread.OwnerRevision() <= before.Thread.OwnerRevision() {
		t.Fatalf("handed over: %v ticket=%+v", err, got.Thread)
	}
	revision := got.Thread.OwnerRevision()
	if _, err = store.AssignThreadAgentAs(handed, "start-handed", "alice", false, "automatic", true); err != nil {
		t.Fatal(err)
	}
	got, err = store.GetThread(handed)
	if err != nil || got.Thread.Backlog || len(got.Jobs) != 1 || got.Thread.Owner != "bob" || got.Thread.OwnerChangedBy != "alice" || got.Thread.OwnerRevision() != revision {
		t.Fatalf("agent after handoff: %v ticket=%+v", err, got.Thread)
	}
}

func TestThreadBoardMemory(t *testing.T) {
	for name, run := range map[string]func(*testing.T, ThreadStore){"backlog": runBacklog, "fields and order": runThreadBoardStore, "paging": runThreadBoardPaging, "two at once": func(t *testing.T, s ThreadStore) { runConcurrentMoves(t, s) }} {
		t.Run(name, func(t *testing.T) {
			manager, err := NewManager(testConfig())
			if err != nil {
				t.Fatal(err)
			}
			defer manager.Close()
			run(t, manager)
		})
	}
}

func openBoardSQLite(t *testing.T, path string) *SQLiteStore {
	t.Helper()
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store
}

func TestThreadBoardSQLite(t *testing.T) {
	t.Run("backlog", func(t *testing.T) { runBacklog(t, openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "later.db"))) })
	path := filepath.Join(privateSQLiteDir(t), "board.db")
	store := openBoardSQLite(t, path)
	runThreadBoardStore(t, store)
	before := boardIDs(t, store)
	yes := true
	if _, err := store.MoveThreadAs(before[0], "alice", false, "", "", &yes); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetThreadLabelsAs(before[0], "alice", false, []string{"kept"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened := openBoardSQLite(t, path)
	if got := boardIDs(t, reopened); !slices.Equal(got, before) {
		t.Fatalf("order after reopen=%v, want %v", got, before)
	}
	if got, err := reopened.GetThread(before[0]); err != nil || !got.Thread.Backlog || !slices.Equal(got.Thread.Labels, []string{"kept"}) {
		t.Fatalf("labels after reopen=(%v,%v)", got.Thread.Labels, err)
	}
	t.Run("paging", func(t *testing.T) {
		runThreadBoardPaging(t, openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "paging.db")))
	})
	t.Run("two at once", func(t *testing.T) {
		runConcurrentMoves(t, openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "moves.db")))
	})
}

func TestThreadBoardPostgres(t *testing.T) {
	t.Run("backlog", func(t *testing.T) { runBacklog(t, postgresTicketStore(t)) })
	t.Run("fields and order", func(t *testing.T) { runThreadBoardStore(t, postgresTicketStore(t)) })
	t.Run("paging", func(t *testing.T) { runThreadBoardPaging(t, postgresTicketStore(t)) })
	t.Run("two at once from two processes", func(t *testing.T) {
		first, second := postgresStorePair(t)
		runConcurrentMoves(t, first, second)
	})
}

// Rows written before the board fields existed keep the order they were listed in, get different
// positions even when their creation times are equal, and can then be moved.
func runBoardMigration(t *testing.T, store ThreadStore, db *sql.DB, postgres bool, migrate func(context.Context) error) {
	t.Helper()
	run, _, err := store.AdmitThreadAs("old-run", "alice", Request{Repository: "widget", Task: "older run"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{boardTicket(t, store, "old-3"), boardTicket(t, store, "old-2"), boardTicket(t, store, "old-1"), run.Thread.ID}
	slices.Reverse(want[:3])
	rewindBoardMigration(t, db, postgres)
	// Same creation time for two, and the newest one written by a machine whose clock was behind.
	for id, created := range map[string]string{want[0]: "2025-12-31T00:00:00Z", want[1]: "2026-01-02T00:00:00.5Z", want[2]: "2026-01-02T00:00:00.5Z", want[3]: "2026-01-01T00:00:00.1234561Z"} {
		if _, err := db.Exec(`UPDATE factory_threads SET created_at=$1 WHERE id=$2`, created, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := boardIDs(t, store); !slices.Equal(got, want) {
		t.Fatalf("order after migration=%v, want the order before it %v", got, want)
	}
	oldest, err := store.GetThread(want[3])
	if err != nil || oldest.Thread.Position != 1767225600123456 || oldest.Thread.Priority != "" || oldest.Thread.Labels != nil {
		t.Fatalf("migrated row=(%+v,%v), want its creation time in microseconds and no fields", oldest.Thread, err)
	}
	if _, err := store.MoveThreadAs(want[3], "alice", false, want[1], want[2], nil); err != nil {
		t.Fatal(err)
	}
	if got := boardIDs(t, store); !slices.Equal(got, []string{want[0], want[1], want[3], want[2]}) {
		t.Fatalf("order after a move=%v", got)
	}
	if top := boardTicket(t, store, "after"); boardIDs(t, store)[0] != top {
		t.Fatal("a ticket created after the migration is not on top")
	}
}

func TestPostgresAgentTaskMigration(t *testing.T) {
	eachBlockerStore(t, func(t *testing.T, s blockerTestStore) {
		var db *sql.DB
		var migrate func(context.Context) error
		ledger := "factory_schema_migrations"
		switch store := s.(type) {
		case *PostgresStore:
			db, migrate, ledger = store.db, store.migrate, "factory_rest_schema_migrations"
		case *SQLiteStore:
			db, migrate = store.db, store.migrate
		default:
			return
		}
		b := newTaskBook(t, s, "before-counter")
		b.add("person", nil)
		text := "agent"
		for range 9 {
			b.try("alice", TaskChange{Do: TaskAdd, Text: &text, Agent: "planner"}, nil)
		}
		for _, stmt := range rewindAgentTaskCount(ledger) {
			_, err := db.Exec(stmt)
			must(t, err)
		}
		must(t, migrate(t.Context()))
		var count int
		must(t, db.QueryRow("SELECT agent_tasks_added FROM factory_threads WHERE id=$1", b.id).Scan(&count))
		if count != 9 {
			t.Fatalf("counted %d agent tasks", count)
		}
	})
}

func TestThreadBoardSQLiteMigration(t *testing.T) {
	store := openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "board-old.db"))
	runBoardMigration(t, store, store.db, false, store.migrate)
}

func TestThreadBoardPostgresMigration(t *testing.T) {
	store := postgresTicketStore(t)
	runBoardMigration(t, store, store.db, true, store.migrate)
}

// postgresStorePair opens two stores over one new schema, as two server or worker processes would.
func postgresStorePair(t *testing.T) (*PostgresStore, *PostgresStore) {
	t.Helper()
	first := postgresTicketStore(t)
	var schema string
	if err := first.db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	second, err := NewPostgresStore(postgresDBForSchema(t, postgrestest.URL(t), schema), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.CloseStore() })
	return first, second
}
