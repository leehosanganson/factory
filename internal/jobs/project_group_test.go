package restjobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type projectGroupTestStore interface {
	ProjectGroupStore
	ProjectAccessStore
	CloseStore() error
}

func TestSQLiteProjectGroups(t *testing.T) {
	runProjectGroupStore(t, func(t *testing.T) (projectGroupTestStore, *sql.DB) {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "groups.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		return store, store.db
	})
}

func TestPostgresProjectGroups(t *testing.T) {
	runProjectGroupStore(t, func(t *testing.T) (projectGroupTestStore, *sql.DB) {
		store := postgresTicketStore(t)
		store.db.SetMaxOpenConns(4) // So that two changes are in the database at the same time.
		return store, store.db
	})
}

// A read that began before a folder was limited must not answer with a name given after it. Here both changes are
// stored after the read took the access and before it reads the projects.
func TestPostgresProjectGroupsAreReadWithTheirAccess(t *testing.T) {
	store := postgresTicketStore(t)
	store.db.SetMaxOpenConns(4)
	makeGroup(t, store, "alice", "Old name", "main")
	blocker, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.Exec(`LOCK TABLE factory_project_groups IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		access ProjectAccessState
		groups []ProjectGroup
		err    error
	}
	answers := make(chan answer, 1)
	go func() {
		access, groups, err := store.StoredProjectGroups(context.Background())
		answers <- answer{access, groups, err}
	}()
	deadline := time.Now().Add(4 * time.Second)
	for waiting := 0; waiting < 1; time.Sleep(10 * time.Millisecond) {
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM pg_locks l JOIN pg_database d ON d.oid=l.database WHERE d.datname=current_database() AND NOT l.granted`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the read does not wait for the projects")
		}
	}
	for _, statement := range []string{
		`INSERT INTO factory_project_access(alias,limited,revision,changed_by,changed_at) VALUES('main',true,1,'admin','` + oldScheduleAt + `')`,
		`UPDATE factory_project_groups SET name='Secret name'`,
	} {
		if _, err := blocker.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	got := <-answers
	if got.err != nil || len(got.groups) != 1 || got.access.CanOpen("main", "bob") && got.groups[0].Name != "Old name" {
		t.Fatalf("answer=%+v, want the access and the name of one moment", got)
	}
}

func readGroups(t *testing.T, store ProjectGroupStore) []ProjectGroup {
	t.Helper()
	_, groups, err := store.StoredProjectGroups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

func changeGroups(t *testing.T, store ProjectGroupStore, actor string, change func(context.Context, *ProjectGroupTx) error) {
	t.Helper()
	if err := store.ChangeProjectGroups(t.Context(), actor, change); err != nil {
		t.Fatalf("change as %s: %v", actor, err)
	}
}

// makeGroup stores a project of actor. The first folder is its main folder.
func makeGroup(t *testing.T, store ProjectGroupStore, actor, name string, folders ...string) string {
	t.Helper()
	var id string
	changeGroups(t, store, actor, func(ctx context.Context, tx *ProjectGroupTx) (err error) {
		if id, err = tx.Create(ctx, name, ""); err != nil {
			return err
		}
		for i, alias := range folders {
			if err := tx.PlaceFolder(ctx, alias, id, i == 0); err != nil {
				return err
			}
		}
		return nil
	})
	return id
}

func groupNamed(t *testing.T, store ProjectGroupStore, name string) ProjectGroup {
	t.Helper()
	groups := readGroups(t, store)
	at := slices.IndexFunc(groups, func(group ProjectGroup) bool { return group.Name == name })
	if at < 0 {
		t.Fatalf("no project %q in %+v", name, groups)
	}
	return groups[at]
}

func runProjectGroupStore(t *testing.T, open func(t *testing.T) (projectGroupTestStore, *sql.DB)) {
	t.Run("a project keeps its name, maker and folders", func(t *testing.T) {
		store, _ := open(t)
		if groups := readGroups(t, store); len(groups) != 0 {
			t.Fatalf("groups=%+v, want none at the start", groups)
		}
		id := makeGroup(t, store, "alice", "  Größe 2027 ", "site", "app")
		empty := makeGroup(t, store, "bob", "Later")
		want := ProjectGroup{ID: id, Name: "Größe 2027", Revision: 1, CreatedBy: "alice", Main: "site", Folders: []string{"app", "site"}}
		if got := groupNamed(t, store, "Größe 2027"); !reflect.DeepEqual(got, want) || len(id) != 32 {
			t.Fatalf("project=%+v, want %+v with an ID of 32 characters", got, want)
		}
		if got := groupNamed(t, store, "Later"); got.ID != empty || got.Main != "" || len(got.Folders) != 0 {
			t.Fatalf("project=%+v, want no folders", got)
		}
	})

	t.Run("a new name, picture or main folder raises the revision, another folder does not", func(t *testing.T) {
		store, _ := open(t)
		id := makeGroup(t, store, "alice", "Plan", "site", "app")
		step := func(what, main string, revision int64, change func(context.Context, *ProjectGroupTx) error) {
			t.Helper()
			changeGroups(t, store, "bob", change)
			groups := readGroups(t, store)
			if at := slices.IndexFunc(groups, func(group ProjectGroup) bool { return group.ID == id }); groups[at].Revision != revision || groups[at].Main != main || groups[at].CreatedBy != "alice" {
				t.Fatalf("after %s: project=%+v, want main folder %q, revision %d and the same maker", what, groups[at], main, revision)
			}
		}
		place := func(alias, id string) func(context.Context, *ProjectGroupTx) error {
			return func(ctx context.Context, tx *ProjectGroupTx) error { return tx.PlaceFolder(ctx, alias, id, false) }
		}
		choose := func(alias string) func(context.Context, *ProjectGroupTx) error {
			return func(ctx context.Context, tx *ProjectGroupTx) error { return tx.ChooseMain(ctx, id, alias) }
		}
		other := makeGroup(t, store, "alice", "Other")
		step("adding a folder", "site", 1, place("docs", id))
		step("taking one out", "site", 1, place("app", ""))
		step("moving one away", "site", 1, place("docs", other))
		step("bringing it back", "site", 1, place("docs", id))
		step("choosing the main folder", "docs", 2, choose("docs"))
		step("the main folder leaving", "", 3, place("docs", ""))
		step("bringing that back", "", 3, place("docs", id))
		step("choosing it again", "docs", 4, choose("docs"))
		step("the main folder moving away", "", 5, place("docs", other))
		if got := groupNamed(t, store, "Other"); got.Revision != 1 {
			t.Fatalf("project=%+v, want revision 1 where the folder went", got)
		}
	})

	t.Run("a new name or picture raises the revision", func(t *testing.T) {
		store, _ := open(t)
		id := makeGroup(t, store, "alice", "Plan", "site")
		changeGroups(t, store, "bob", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.Relabel(ctx, id, "Launch", "") })
		if got := groupNamed(t, store, "Launch"); got.Revision != 2 || got.CreatedBy != "alice" {
			t.Fatalf("project=%+v, want revision 2 and the same maker", got)
		}
		for i, picture := range append(slices.Clone(ProjectPictures), "") {
			changeGroups(t, store, "bob", func(ctx context.Context, tx *ProjectGroupTx) error {
				return tx.Relabel(ctx, id, "Launch", picture)
			})
			if got := groupNamed(t, store, "Launch"); got.Picture != picture || got.Revision != int64(3+i) {
				t.Fatalf("project=%+v, want picture %q and revision %d", got, picture, 3+i)
			}
		}
	})

	t.Run("a project made before there were pictures has none", func(t *testing.T) {
		store, db := open(t)
		makeGroup(t, store, "alice", "Plan", "site")
		// Only this one migration runs again, so a later one cannot break the test.
		files, pattern := migrationFiles, "migrations/*_project_pictures.sql"
		if _, postgres := store.(*PostgresStore); postgres {
			files, pattern = postgresMigrationFiles, "postgres_"+pattern
		}
		names, err := fs.Glob(files, pattern)
		if err != nil || len(names) != 1 {
			t.Fatalf("migrations=%v, error=%v, want the one that adds pictures", names, err)
		}
		adding, err := files.ReadFile(names[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range []string{`ALTER TABLE factory_project_groups DROP COLUMN picture`, string(adding)} {
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
		if got := groupNamed(t, store, "Plan"); got.Picture != "" || got.Main != "site" || got.Revision != 1 {
			t.Fatalf("project=%+v, want it as it was and no picture", got)
		}
	})

	t.Run("a folder has one project", func(t *testing.T) {
		store, db := open(t)
		first, second := makeGroup(t, store, "alice", "First", "site", "app"), makeGroup(t, store, "alice", "Second")
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.PlaceFolder(ctx, "app", second, false) })
		if a, b := groupNamed(t, store, "First"), groupNamed(t, store, "Second"); !slices.Equal(a.Folders, []string{"site"}) || !slices.Equal(b.Folders, []string{"app"}) {
			t.Fatalf("projects=%+v and %+v, want app only in the second", a, b)
		}
		if _, err := db.Exec(`INSERT INTO factory_project_group_folders(alias,group_id,added_by,added_at) VALUES('app','` + first + `','alice','` + oldScheduleAt + `')`); err == nil {
			t.Fatal("the database stored a second project for one folder")
		}
	})

	t.Run("a project has one main folder", func(t *testing.T) {
		store, db := open(t)
		id := makeGroup(t, store, "alice", "Plan", "site", "app")
		if err := store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			return tx.PlaceFolder(ctx, "docs", id, true)
		}); err == nil {
			t.Fatal("a second main folder was stored")
		}
		if got := groupNamed(t, store, "Plan"); got.Main != "site" || len(got.Folders) != 2 {
			t.Fatalf("project=%+v, want it unchanged after the refusal", got)
		}
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.ChooseMain(ctx, id, "app") })
		var mains int
		if err := db.QueryRow(`SELECT COUNT(*) FROM factory_project_group_folders WHERE main=$1`, true).Scan(&mains); err != nil || mains != 1 || groupNamed(t, store, "Plan").Main != "app" {
			t.Fatalf("%d main folders, error=%v, want only app", mains, err)
		}
	})

	t.Run("a deleted project leaves its folders alone", func(t *testing.T) {
		store, db := open(t)
		id := makeGroup(t, store, "alice", "Plan", "site", "app")
		makeGroup(t, store, "alice", "Other", "docs")
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.Delete(ctx, id) })
		var left string
		if err := db.QueryRow(`SELECT alias FROM factory_project_group_folders`).Scan(&left); err != nil || left != "docs" || len(readGroups(t, store)) != 1 {
			t.Fatalf("left=%q, error=%v, want only the other project and docs", left, err)
		}
		makeGroup(t, store, "bob", "New", "site")
	})

	t.Run("a refused change stores nothing", func(t *testing.T) {
		store, _ := open(t)
		refused := errors.New("no")
		err := store.ChangeProjectGroups(t.Context(), "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			id, err := tx.Create(ctx, "Plan", "")
			if err := errors.Join(err, tx.PlaceFolder(ctx, "site", id, true)); err != nil {
				t.Error(err)
			}
			if groups, err := tx.StoredProjectGroups(ctx); err != nil || len(groups) != 1 || groups[0].Main != "site" {
				t.Errorf("groups=(%+v,%v), want the change so far", groups, err)
			}
			return refused
		})
		if !errors.Is(err, refused) || len(readGroups(t, store)) != 0 {
			t.Fatalf("error=%v, groups=%+v, want the refusal and nothing stored", err, readGroups(t, store))
		}
	})

	t.Run("bad input is refused", func(t *testing.T) {
		store, _ := open(t)
		for _, name := range []string{"", "  ", "a\nb", "\xff", strings.Repeat("é", MaxProjectGroupNameRunes+1)} {
			for what, change := range map[string]func(context.Context, *ProjectGroupTx) error{
				"create": func(ctx context.Context, tx *ProjectGroupTx) error { _, err := tx.Create(ctx, name, ""); return err },
				"rename": func(ctx context.Context, tx *ProjectGroupTx) error { return tx.Relabel(ctx, "any", name, "") },
			} {
				if err := store.ChangeProjectGroups(t.Context(), "alice", change); !errors.Is(err, ErrInvalidInput) {
					t.Errorf("%s %q: error=%v, want ErrInvalidInput", what, name, err)
				}
			}
		}
		for what, change := range map[string]func(context.Context, *ProjectGroupTx) error{
			"create": func(ctx context.Context, tx *ProjectGroupTx) error {
				_, err := tx.Create(ctx, "Plan", "House")
				return err
			},
			"relabel": func(ctx context.Context, tx *ProjectGroupTx) error { return tx.Relabel(ctx, "any", "Plan", "House") },
		} {
			if err := store.ChangeProjectGroups(t.Context(), "alice", change); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("%s with an unknown picture: error=%v, want ErrInvalidInput", what, err)
			}
		}
		makeGroup(t, store, "alice", strings.Repeat("é", MaxProjectGroupNameRunes))
		if err := store.ChangeProjectGroups(t.Context(), " ", func(context.Context, *ProjectGroupTx) error { return nil }); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("change by nobody: error=%v, want ErrInvalidInput", err)
		}
	})

	t.Run("two people move a folder at once", func(t *testing.T) {
		store, _ := open(t)
		first, second := makeGroup(t, store, "alice", "First"), makeGroup(t, store, "alice", "Second")
		entered, finished := make(chan []string, 1), make(chan error, 1)
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			go func() {
				finished <- store.ChangeProjectGroups(context.Background(), "bob", func(ctx context.Context, tx *ProjectGroupTx) error {
					groups, err := tx.StoredProjectGroups(ctx)
					var seen []string
					for _, group := range groups {
						if slices.Contains(group.Folders, "site") {
							seen = append(seen, group.ID)
						}
					}
					entered <- seen
					return errors.Join(err, tx.PlaceFolder(ctx, "site", second, false))
				})
			}()
			select {
			case <-entered:
				t.Error("the second move began while the first was still deciding")
			case <-time.After(300 * time.Millisecond):
			}
			return tx.PlaceFolder(ctx, "site", first, false)
		})
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
		if seen := <-entered; !slices.Equal(seen, []string{first}) {
			t.Fatalf("the second move saw site in %v, want the first project", seen)
		}
		if a, b := groupNamed(t, store, "First"), groupNamed(t, store, "Second"); len(a.Folders) != 0 || !slices.Equal(b.Folders, []string{"site"}) {
			t.Fatalf("projects=%+v and %+v, want site only in the second", a, b)
		}
	})

	t.Run("the first limit waits for a move and keeps the folder open", func(t *testing.T) {
		store, _ := open(t)
		id := makeGroup(t, store, "alice", "Plan")
		limited := make(chan error, 1)
		changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error {
			if !tx.Access().AllOpen {
				t.Error("something is limited before the first limit")
			}
			go func() {
				_, err := store.SetProjectAccess(context.Background(), ProjectAccessChange{Alias: "secret", Limited: true, ChangedBy: "admin"})
				limited <- err
			}()
			select {
			case <-limited:
				t.Error("the first limit was stored during the move")
				limited <- nil
			case <-time.After(300 * time.Millisecond):
			}
			return tx.PlaceFolder(ctx, "known-by-its-home", id, true)
		})
		if err := <-limited; err != nil {
			t.Fatal(err)
		}
		access, _, err := store.StoredProjectGroups(t.Context())
		if err != nil || !access.CanOpen("known-by-its-home", "bob") || access.CanOpen("secret", "bob") {
			t.Fatalf("access=(%+v,%v), want the folder of the project open and secret closed", access, err)
		}
	})

	t.Run("a removed folder leaves its project", func(t *testing.T) {
		store, _ := open(t)
		id := makeGroup(t, store, "alice", "Plan", "site", "app")
		for _, limit := range []bool{false, true} {
			if limit {
				setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true})
				changeGroups(t, store, "alice", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.PlaceFolder(ctx, "app", id, false) })
			}
			if err := store.RemoveProjectAccess(t.Context(), "app", "admin"); err != nil {
				t.Fatal(err)
			}
			if got := groupNamed(t, store, "Plan"); !slices.Equal(got.Folders, []string{"site"}) || got.Main != "site" {
				t.Fatalf("limits=%v: project=%+v, want only site", limit, got)
			}
		}
	})

	// Without a main folder the maker sees the project. A maker who lost it must not see the name it has now.
	t.Run("a maker who cannot open the main folder does not get the project back", func(t *testing.T) {
		remove := func(t *testing.T, store projectGroupTestStore) {
			if err := store.RemoveProjectAccess(t.Context(), "main", "admin"); err != nil {
				t.Fatal(err)
			}
		}
		move := func(t *testing.T, store projectGroupTestStore) {
			changeGroups(t, store, "bob", func(ctx context.Context, tx *ProjectGroupTx) error { return tx.PlaceFolder(ctx, "main", "", false) })
		}
		for name, leave := range map[string]func(*testing.T, projectGroupTestStore){"removed": remove, "moved out": move} {
			for _, members := range [][]string{{"bob"}, {"alice", "bob"}} {
				store, _ := open(t)
				makeGroup(t, store, "alice", "Plan", "main", "app")
				setAccess(t, store, ProjectAccessChange{Alias: "main", Limited: true, Members: members})
				leave(t, store)
				want := ""
				if slices.Contains(members, "alice") {
					want = "alice"
				}
				if got := groupNamed(t, store, "Plan"); got.CreatedBy != want || got.Main != "" || !slices.Equal(got.Folders, []string{"app"}) {
					t.Errorf("main %s, open to %v: project=%+v, want maker %q", name, members, got, want)
				}
			}
		}
	})

	t.Run("a store that cannot be read or is closed is an error", func(t *testing.T) {
		var store projectGroupTestStore
		for _, table := range []string{"factory_project_group_folders", "factory_project_members"} {
			var db *sql.DB
			store, db = open(t)
			makeGroup(t, store, "alice", "Plan", "site")
			if _, err := db.Exec(`DROP TABLE ` + table); err != nil {
				t.Fatal(err)
			}
			if access, groups, err := store.StoredProjectGroups(t.Context()); err == nil || access.AllOpen || groups != nil {
				t.Fatalf("without %s: (%+v,%+v,%v), want an error and nothing open", table, access, groups, err)
			}
		}
		change := func(context.Context, *ProjectGroupTx) error { t.Error("a change ran without the access"); return nil }
		if err := store.ChangeProjectGroups(t.Context(), "alice", change); err == nil {
			t.Fatal("a change was stored without the access")
		}
		if err := store.CloseStore(); err != nil {
			t.Fatal(err)
		}
		_, _, err := store.StoredProjectGroups(t.Context())
		if change := store.ChangeProjectGroups(t.Context(), "alice", change); !errors.Is(err, ErrManagerClosed) || !errors.Is(change, ErrManagerClosed) {
			t.Fatalf("errors=%v and %v, want ErrManagerClosed", err, change)
		}
	})
}

func TestMemoryStoreKeepsNoProjectGroups(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	_, groups, err := manager.StoredProjectGroups(t.Context())
	change := manager.ChangeProjectGroups(t.Context(), "alice", func(context.Context, *ProjectGroupTx) error { t.Error("the change ran"); return nil })
	if !errors.Is(err, ErrProjectGroupsUnsupported) || !errors.Is(change, ErrProjectGroupsUnsupported) || groups != nil {
		t.Fatalf("groups=%+v, errors=%v and %v, want ErrProjectGroupsUnsupported", groups, err, change)
	}
}

// A restart, a backup and the recovery bundle all keep the projects.
func TestSQLiteProjectGroupsSurviveRestartBackupAndRecovery(t *testing.T) {
	dir := privateSQLiteDir(t)
	path, backup, restored := filepath.Join(dir, "groups.db"), filepath.Join(dir, "copy.db"), filepath.Join(dir, "restored")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	makeGroup(t, store, "alice", "Plan", "site", "app")
	changeGroups(t, store, "bob", func(ctx context.Context, tx *ProjectGroupTx) error {
		_, err := tx.Create(ctx, "Later", "rocket")
		return err
	})
	want := readGroups(t, store)
	if err := store.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	results, bundle := filepath.Join(dir, "results"), filepath.Join(dir, "recovery.tar.gz")
	digest := sha256.Sum256([]byte("site"))
	siteDir := hex.EncodeToString(digest[:])
	for _, path := range []string{results, filepath.Join(results, siteDir), filepath.Join(results, siteDir, "results")} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := CreateRecoveryBundle(t.Context(), path, results, map[string]string{"site": siteDir}, bundle); err != nil {
		t.Fatal(err)
	}
	if err := RestoreRecoveryBundle(bundle, restored); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, backup, filepath.Join(restored, "factory", "rest-server", "jobs.db")} {
		reopened, err := OpenSQLiteStore(name, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		if got := readGroups(t, reopened); len(got) != 2 || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: projects=%+v, want %+v", filepath.Base(name), got, want)
		}
		if err := reopened.CloseStore(); err != nil {
			t.Fatal(err)
		}
	}
}
