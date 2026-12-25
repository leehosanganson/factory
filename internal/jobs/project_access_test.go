package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

type projectAccessTestStore interface {
	ProjectAccessStore
	ThreadStore
	GoalStore
	RequestTemplateStore
	ScheduleStore
	AdmitAs(key, principalID string, request Request) (Snapshot, bool, error)
	CloseStore() error
	EventStore
}

type openProjectAccessStore func(t *testing.T) (projectAccessTestStore, *sql.DB)

func TestSQLiteProjectAccess(t *testing.T) {
	runProjectAccessStore(t, func(t *testing.T) (projectAccessTestStore, *sql.DB) {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "access.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store, store.db
	})
}

func TestPostgresProjectAccess(t *testing.T) {
	runProjectAccessStore(t, func(t *testing.T) (projectAccessTestStore, *sql.DB) {
		store := postgresTicketStore(t)
		return store, store.db
	})
}

// The shared test runs on one connection. Here both changes are in the database at the same time: a table
// lock stops the first write until the other change is waiting too.
func TestPostgresProjectAccessFirstLimitRace(t *testing.T) {
	for name, aliases := range map[string][2]string{"the same project": {"one", "one"}, "different projects": {"one", "two"}} {
		t.Run(name, func(t *testing.T) {
			store := postgresTicketStore(t)
			store.db.SetMaxOpenConns(4)
			blocker, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer blocker.Rollback()
			if _, err := blocker.Exec(`LOCK TABLE factory_project_access IN SHARE MODE`); err != nil {
				t.Fatal(err)
			}
			results := make(chan error, 2)
			for _, alias := range aliases {
				go func() {
					_, err := store.SetProjectAccess(context.Background(), ProjectAccessChange{Alias: alias, Limited: true, KnownAliases: []string{"one", "two", "three"}, ChangedBy: "admin"})
					results <- err
				}()
			}
			deadline := time.Now().Add(4 * time.Second)
			for waiting := 0; waiting < 2; time.Sleep(10 * time.Millisecond) {
				if err := store.db.QueryRow(`SELECT COUNT(*) FROM pg_locks l JOIN pg_database d ON d.oid=l.database WHERE d.datname=current_database() AND NOT l.granted`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d changes are waiting, want 2", waiting)
				}
			}
			if err := blocker.Rollback(); err != nil {
				t.Fatal(err)
			}
			first, second := <-results, <-results
			if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), ErrProjectAccessConflict) {
				t.Fatalf("errors=%v and %v, want one success and one conflict", first, second)
			}
			if state := readAccess(t, store); len(state.Projects) != 3 || len(openAliases(state)) != 2 {
				t.Fatalf("state=%+v, want one project limited", state)
			}
		})
	}
}

func readAccess(t *testing.T, store ProjectAccessStore) ProjectAccessState {
	t.Helper()
	state, err := store.ProjectAccess(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func setAccess(t *testing.T, store ProjectAccessStore, change ProjectAccessChange) ProjectAccess {
	t.Helper()
	change.ChangedBy = "admin"
	saved, err := store.SetProjectAccess(t.Context(), change)
	if err != nil {
		t.Fatalf("set access %+v: %v", change, err)
	}
	return saved
}

// openAliases lists the projects open to everyone, in order.
func openAliases(state ProjectAccessState) []string {
	var aliases []string
	for alias, access := range state.Projects {
		if !access.Limited {
			aliases = append(aliases, alias)
		}
	}
	slices.Sort(aliases)
	return aliases
}

func runProjectAccessStore(t *testing.T, open openProjectAccessStore) {
	t.Run("every project is open until one is limited", func(t *testing.T) {
		store, _ := open(t)
		setAccess(t, store, ProjectAccessChange{Alias: "widget", KnownAliases: []string{"widget", "site"}})
		if err := store.RemoveProjectAccess(t.Context(), "widget", "admin"); err != nil {
			t.Fatal(err)
		}
		state := readAccess(t, store)
		if !state.AllOpen || len(state.Projects) != 0 || !state.CanOpen("widget", "alice") || !state.CanOpen("never seen", "alice") {
			t.Fatalf("state=%+v, want no rows and every project open", state)
		}
	})

	t.Run("the first limit keeps known projects open", func(t *testing.T) {
		store, _ := open(t)
		if _, _, err := store.CreateTicketAs("ticket", "alice", Ticket{Repository: "old-ticket", Task: "work"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.AdmitAs("job", "alice", Request{Repository: "old-job", Task: "work"}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateGoal("alice", GoalInput{Repository: "old-goal", Name: "Launch"}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateRequestTemplate("alice", RequestTemplateInput{Repository: "old-template", Name: "Weekly", Task: "work"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "0 9 * * *", Repository: "old-schedule", Task: "work"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.CreateEvent("alice", "", EventInput{Title: "Open day", AllDay: true, Start: "2026-12-25", End: "2026-12-25", Repository: "old-event"}); err != nil {
			t.Fatal(err)
		}
		saved := setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"bob", "alice", "bob"}, KnownAliases: []string{"live", "old-goal", "secret"}})
		if !saved.Limited || saved.Revision != 1 || saved.ChangedBy != "admin" || saved.ChangedAt.IsZero() || !slices.Equal(saved.Members, []string{"alice", "bob"}) {
			t.Fatalf("saved=%+v, want secret limited to alice and bob", saved)
		}
		state := readAccess(t, store)
		if got, want := openAliases(state), []string{"live", "old-event", "old-goal", "old-job", "old-schedule", "old-template", "old-ticket"}; !slices.Equal(got, want) {
			t.Fatalf("open projects=%v, want %v", got, want)
		}
		if state.AllOpen || !reflect.DeepEqual(state.Projects["secret"], saved) {
			t.Fatalf("state=%+v, want limiting started with %+v", state, saved)
		}
		if !state.CanOpen("secret", "alice") || state.CanOpen("secret", "carol") || !state.CanOpen("live", "carol") {
			t.Fatalf("state=%+v opens the wrong projects", state)
		}

		// Work in a project nobody opened, and a later limit, open nothing else.
		if _, _, err := store.CreateTicketAs("later", "alice", Ticket{Repository: "renamed", Task: "work"}); err != nil {
			t.Fatal(err)
		}
		setAccess(t, store, ProjectAccessChange{Alias: "live", Limited: true, Revision: state.Projects["live"].Revision, KnownAliases: []string{"live", "renamed", "secret"}})
		state = readAccess(t, store)
		if _, ok := state.Projects["renamed"]; ok || state.CanOpen("renamed", "alice") {
			t.Fatalf("state=%+v, want a project first seen after the first limit closed", state)
		}
		if state.CanOpen("live", "alice") {
			t.Fatal("a limited project without members is open")
		}
		setAccess(t, store, ProjectAccessChange{Alias: "renamed"})
		if state = readAccess(t, store); !state.CanOpen("renamed", "carol") {
			t.Fatal("a new project stays closed after it is opened")
		}
	})

	t.Run("an old revision changes nothing", func(t *testing.T) {
		store, _ := open(t)
		first := setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"site"}})
		second := setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"bob"}, Revision: first.Revision})
		before := readAccess(t, store)
		for name, change := range map[string]ProjectAccessChange{
			"replaced since":     {Alias: "secret", Revision: first.Revision},
			"not made yet":       {Alias: "secret", Revision: second.Revision + 1},
			"seen before a row":  {Alias: "site", Limited: true},
			"row that is absent": {Alias: "new", Revision: 1},
		} {
			change.ChangedBy = "admin"
			if _, err := store.SetProjectAccess(t.Context(), change); !errors.Is(err, ErrProjectAccessConflict) {
				t.Errorf("%s: err=%v, want a conflict", name, err)
			}
		}
		if after := readAccess(t, store); !reflect.DeepEqual(after, before) {
			t.Fatalf("state after conflicts=%+v, want %+v", after, before)
		}
	})

	t.Run("two people limiting at once", func(t *testing.T) {
		for name, aliases := range map[string][2]string{"the same project": {"one", "one"}, "different projects": {"one", "two"}} {
			t.Run(name, func(t *testing.T) {
				store, _ := open(t)
				people := []string{"alice", "bob"}
				errs := make([]error, 2)
				start := make(chan struct{})
				var wait sync.WaitGroup
				for i, person := range people {
					wait.Add(1)
					go func() {
						defer wait.Done()
						<-start
						_, errs[i] = store.SetProjectAccess(context.Background(), ProjectAccessChange{Alias: aliases[i], Limited: true, Members: []string{person}, KnownAliases: []string{"one", "two", "three"}, ChangedBy: person})
					}()
				}
				close(start)
				wait.Wait()
				winner := slices.Index(errs, nil)
				if winner < 0 || !errors.Is(errs[1-winner], ErrProjectAccessConflict) {
					t.Fatalf("errors=%v, want one success and one conflict", errs)
				}
				state := readAccess(t, store)
				if len(state.Projects) != 3 || len(openAliases(state)) != 2 {
					t.Fatalf("state=%+v, want only the winner's project limited", state)
				}
				if access := state.Projects[aliases[winner]]; !access.Limited || !slices.Equal(access.Members, []string{people[winner]}) {
					t.Fatalf("access=%+v, want the winner's members", access)
				}
				for alias, access := range state.Projects {
					if access.ChangedBy != people[winner] || access.Revision != 1 {
						t.Fatalf("%s=%+v, want one seed, by the winner", alias, access)
					}
				}
			})
		}
	})

	t.Run("members are replaced", func(t *testing.T) {
		store, _ := open(t)
		change := ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice", "bob"}}
		change.Revision = setAccess(t, store, change).Revision
		change.Members = []string{"carol", "bob"}
		change.Revision = setAccess(t, store, change).Revision
		if got := readAccess(t, store).Projects["secret"].Members; !slices.Equal(got, []string{"bob", "carol"}) {
			t.Fatalf("members=%v, want bob and carol", got)
		}
		change.Limited, change.Members = false, nil
		change.Revision = setAccess(t, store, change).Revision
		if state := readAccess(t, store); state.AllOpen || !state.CanOpen("secret", "alice") || len(state.Projects["secret"].Members) != 0 {
			t.Fatalf("state=%+v, want secret open without members and limiting still started", state)
		}
		change.Limited = true
		setAccess(t, store, change)
		if state := readAccess(t, store); state.CanOpen("secret", "bob") {
			t.Fatal("limiting again brought back an old member")
		}
	})

	t.Run("a removed project is closed to its old members", func(t *testing.T) {
		store, _ := open(t)
		limited := setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"site"}})
		for range 2 { // Removing twice is harmless.
			for _, alias := range []string{"secret", "site", "never seen"} {
				if err := store.RemoveProjectAccess(t.Context(), alias, "admin"); err != nil {
					t.Fatal(err)
				}
			}
		}
		state := readAccess(t, store)
		if state.AllOpen || len(state.Projects) != 2 || len(state.Projects["secret"].Members) != 0 {
			t.Fatalf("state=%+v, want the two known projects without members", state)
		}
		for _, alias := range []string{"secret", "site", "never seen"} {
			if state.CanOpen(alias, "alice") {
				t.Errorf("alice can open a new project that reuses the alias %q", alias)
			}
		}
		if _, err := store.SetProjectAccess(t.Context(), ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, Revision: limited.Revision, ChangedBy: "admin"}); !errors.Is(err, ErrProjectAccessConflict) {
			t.Fatalf("err=%v, want a page from before the removal to conflict", err)
		}
	})

	t.Run("bad input is refused", func(t *testing.T) {
		store, _ := open(t)
		for name, change := range map[string]ProjectAccessChange{
			"no alias":                    {Limited: true, ChangedBy: "admin"},
			"no person":                   {Alias: "secret", Limited: true},
			"empty member":                {Alias: "secret", Limited: true, Members: []string{" "}, ChangedBy: "admin"},
			"shared key as a member":      {Alias: "secret", Limited: true, Members: []string{legacySharedPrincipalID}, ChangedBy: "admin"},
			"members of an open project":  {Alias: "secret", Members: []string{"alice"}, ChangedBy: "admin"},
			"empty known project":         {Alias: "secret", Limited: true, KnownAliases: []string{""}, ChangedBy: "admin"},
			"revision that cannot happen": {Alias: "secret", Limited: true, Revision: -1, ChangedBy: "admin"},
		} {
			if _, err := store.SetProjectAccess(t.Context(), change); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s: err=%v, want ErrInvalidInput", name, err)
			}
		}
		if state := readAccess(t, store); !state.AllOpen {
			t.Fatalf("state=%+v, want nothing written", state)
		}
	})

	t.Run("a failed first limit leaves no rows", func(t *testing.T) {
		store, db := open(t)
		if _, err := db.Exec(`DROP TABLE factory_project_members`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.SetProjectAccess(t.Context(), ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"site"}, ChangedBy: "admin"}); err == nil {
			t.Fatal("limiting without a members table succeeded")
		}
		var rows int
		if err := db.QueryRow(`SELECT COUNT(*) FROM factory_project_access`).Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, want none", rows, err)
		}
		checkAccessReadFails(t, store)
	})

	t.Run("a closed store is an error", func(t *testing.T) {
		store, _ := open(t)
		if err := store.CloseStore(); err != nil {
			t.Fatal(err)
		}
		checkAccessReadFails(t, store)
		if _, err := store.SetProjectAccess(t.Context(), ProjectAccessChange{Alias: "secret", Limited: true, ChangedBy: "admin"}); !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("set err=%v, want ErrManagerClosed", err)
		}
		if err := store.RemoveProjectAccess(t.Context(), "secret", "admin"); !errors.Is(err, ErrManagerClosed) {
			t.Fatalf("remove err=%v, want ErrManagerClosed", err)
		}
	})
}

func checkAccessReadFails(t *testing.T, store ProjectAccessStore) {
	t.Helper()
	state, err := store.ProjectAccess(t.Context())
	if err == nil || state.AllOpen || state.CanOpen("site", "alice") {
		t.Fatalf("state=%+v err=%v, want an error and nothing open", state, err)
	}
}

func TestMemoryProjectAccessCannotBeLimited(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if _, err := manager.SetProjectAccess(t.Context(), ProjectAccessChange{Alias: "secret", Limited: true, ChangedBy: "admin"}); !errors.Is(err, ErrProjectAccessUnsupported) {
		t.Fatalf("err=%v, want ErrProjectAccessUnsupported", err)
	}
	if err := manager.RemoveProjectAccess(t.Context(), "secret", "admin"); err != nil {
		t.Fatal(err)
	}
	if state := readAccess(t, manager); !state.CanOpen("secret", "alice") {
		t.Fatalf("state=%+v, want every project open", state)
	}
	manager.Close()
	checkAccessReadFails(t, manager)
}

func TestSQLiteProjectAccessSurvivesRestartAndBackup(t *testing.T) {
	dir := privateSQLiteDir(t)
	path, backup := filepath.Join(dir, "access.db"), filepath.Join(dir, "copy.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"site"}})
	want := readAccess(t, store)
	if err := store.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, backup} {
		reopened, err := OpenSQLiteStore(name, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if got := readAccess(t, reopened); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: access=%+v, want %+v", filepath.Base(name), got, want)
		}
		if err := reopened.CloseStore(); err != nil {
			t.Fatal(err)
		}
	}
}

// oldProjectWork names a different project in each kind of stored work.
var oldProjectWork = []string{
	`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) VALUES('job-1','{"repository":"old-job","task":"work"}','succeeded','` + oldScheduleAt + `','` + oldScheduleAt + `',1,'alice')`,
	`INSERT INTO factory_threads(id,submitter,created_at,task,repository) VALUES('thread-1','alice','` + oldScheduleAt + `','work','old-ticket')`,
	`INSERT INTO factory_threads(id,submitter,created_at,initial_job_id) VALUES('thread-2','alice','` + oldScheduleAt + `','job-1')`,
	`INSERT INTO factory_goals(id,project,name,created_by,created_at,updated_at) VALUES('goal-1','old-goal','Launch','alice','` + oldScheduleAt + `','` + oldScheduleAt + `')`,
	`INSERT INTO factory_request_templates(id,project,name,task,created_by,created_at,updated_at) VALUES('template-1','old-template','Weekly','work','alice','` + oldScheduleAt + `','` + oldScheduleAt + `')`,
	`INSERT INTO factory_schedules(id,owner,cron,repository,task,status,revision,created_at,updated_at,next_occurrence_at) VALUES('schedule-1','alice','0 9 * * *','old-schedule','work','active',1,'` + oldScheduleAt + `','` + oldScheduleAt + `','2099-01-01T09:00:00Z')`,
}

func checkUpgradedProjectAccess(t *testing.T, store projectGroupTestStore) {
	t.Helper()
	if groups := readGroups(t, store); len(groups) != 0 {
		t.Fatalf("projects after upgrade=%+v, want none", groups)
	}
	if state := readAccess(t, store); !state.AllOpen || len(state.Projects) != 0 || !state.CanOpen("old-ticket", "alice") {
		t.Fatalf("state after upgrade=%+v, want no rows and every project open", state)
	}
	setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, KnownAliases: []string{"live"}})
	if got, want := openAliases(readAccess(t, store)), []string{"live", "old-goal", "old-job", "old-schedule", "old-template", "old-ticket"}; !slices.Equal(got, want) {
		t.Fatalf("open projects after the first limit=%v, want %v", got, want)
	}
}

func execAll(t *testing.T, db *sql.DB, statements []string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func TestSQLiteProjectAccessMigrationKeepsOldProjectsOpen(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "old.db")
	dsn, err := sqliteDSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	files, err := MigrationNames()
	if err != nil {
		t.Fatal(err)
	}
	access := slices.IndexFunc(files, func(name string) bool { return filepath.Base(name) == "0048_project_access.sql" })
	if access != 47 {
		t.Fatalf("0048_project_access.sql is at index %d, want 47", access)
	}
	statements := []string{`CREATE TABLE factory_schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`}
	for _, name := range files[:access] {
		payload, err := migrationFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		statements = append(statements, string(payload), `INSERT INTO factory_schema_migrations SELECT COUNT(*)+1,'`+filepath.Base(name)+`','`+oldScheduleAt+`' FROM factory_schema_migrations`)
	}
	execAll(t, db, append(statements, oldProjectWork...))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkUpgradedProjectAccess(t, store)
}

func TestPostgresProjectAccessMigrationKeepsOldProjectsOpen(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL project access migration coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	db := scopedPostgresDB(t, admin, dsn)
	files, err := postgresMigrationNames()
	if err != nil {
		t.Fatal(err)
	}
	access := slices.Index(files, "0049_project_access.sql")
	if access < 0 {
		t.Fatal("0049_project_access.sql is missing from the PostgreSQL migrations")
	}
	statements := []string{`CREATE TABLE factory_rest_schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT clock_timestamp())`}
	for _, name := range files[:access] {
		payload, err := postgresMigrationFiles.ReadFile("postgres_migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		statements = append(statements, string(payload), `INSERT INTO factory_rest_schema_migrations(version,name) SELECT COUNT(*)+1,'`+name+`' FROM factory_rest_schema_migrations`)
	}
	execAll(t, db, append(statements, oldProjectWork...))
	store, err := NewPostgresStore(db, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	checkUpgradedProjectAccess(t, store)
}

// A run may read a notebook only if everyone who may open the run's own folder may open the notebook too.
func TestOpenToAllOf(t *testing.T) {
	open := ProjectAccess{}
	to := func(members ...string) ProjectAccess { return ProjectAccess{Limited: true, Members: members} }
	for name, tt := range map[string]struct {
		state ProjectAccessState
		want  bool
	}{
		"nothing is limited":           {ProjectAccessState{AllOpen: true}, true},
		"both open":                    {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": open, "code": open}}, true},
		"limited code, open notes":     {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": open, "code": to("alice")}}, true},
		"open code, limited notes":     {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("alice", "bob"), "code": open}}, false},
		"the same people":              {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("alice", "bob"), "code": to("alice", "bob")}}, true},
		"more people may open notes":   {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("alice", "bob"), "code": to("bob")}}, true},
		"fewer people may open notes":  {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("bob"), "code": to("alice", "bob")}}, false},
		"other people may open notes":  {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("bob"), "code": to("alice")}}, false},
		"only the admin opens the run": {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("bob"), "code": to()}}, true},
		"unknown notes":                {ProjectAccessState{Projects: map[string]ProjectAccess{"code": open}}, false},
		"unknown code, limited notes":  {ProjectAccessState{Projects: map[string]ProjectAccess{"notes": to("alice")}}, false},
		"access was not read":          {ProjectAccessState{}, false},
	} {
		if got := tt.state.OpenToAllOf("notes", "code"); got != tt.want {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
	}
}
