package restjobs

import (
	"os"
	"path/filepath"
	"testing"
)

// runProjectCheckPresetStore checks the contract every persistence mode shares:
// a project without a saved preset is automatic, a saved preset is returned
// from then on, and invalid input is refused without changing the saved value.
func runProjectCheckPresetStore(t *testing.T, store ProjectCheckPresetStore) {
	t.Helper()
	got, err := store.ProjectCheckPreset("site")
	if err != nil || got != ProjectChecksAutomatic {
		t.Fatalf("unsaved preset = %q, %v; want automatic", got, err)
	}
	if err := store.SetProjectCheckPreset("site", ProjectChecksWebsite); err != nil {
		t.Fatalf("save website preset: %v", err)
	}
	if err := store.SetProjectCheckPreset("site", ProjectChecksNone); err != nil {
		t.Fatalf("replace preset: %v", err)
	}
	if got, err := store.ProjectCheckPreset("site"); err != nil || got != ProjectChecksNone {
		t.Fatalf("saved preset = %q, %v; want none", got, err)
	}
	if got, err := store.ProjectCheckPreset("other"); err != nil || got != ProjectChecksAutomatic {
		t.Fatalf("other project preset = %q, %v; want automatic", got, err)
	}
	if err := store.SetProjectCheckPreset("site", "free text"); err == nil {
		t.Fatal("unknown preset was saved")
	}
	if err := store.SetProjectCheckPreset("", ProjectChecksWebsite); err == nil {
		t.Fatal("empty project alias was saved")
	}
	if got, err := store.ProjectCheckPreset("site"); err != nil || got != ProjectChecksNone {
		t.Fatalf("preset after refused input = %q, %v; want none", got, err)
	}
}

func TestProjectCheckPresetMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runProjectCheckPresetStore(t, manager)
}

func TestProjectCheckPresetSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "project-checks.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runProjectCheckPresetStore(t, store)
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.CloseStore()
	if got, err := reopened.ProjectCheckPreset("site"); err != nil || got != ProjectChecksNone {
		t.Fatalf("preset after reopen = %q, %v; want none", got, err)
	}
}

func TestProjectCheckPresetPostgres(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL project check preset coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runProjectCheckPresetStore(t, store)
}

func TestValidProjectChecksPreset(t *testing.T) {
	for _, preset := range []string{ProjectChecksAutomatic, ProjectChecksWebsite, ProjectChecksNone} {
		if !ValidProjectChecksPreset(preset) {
			t.Fatalf("%q should be valid", preset)
		}
	}
	for _, preset := range []string{"", "Website", "npm test", "none "} {
		if ValidProjectChecksPreset(preset) {
			t.Fatalf("%q should be invalid", preset)
		}
	}
}

func TestVerificationDetailAndNewNamesAreValidEvidence(t *testing.T) {
	valid := []VerificationCheck{{Name: VerificationCheckWebsite, Outcome: VerificationFailed, Detail: "about.html links to images/team.jpg, which is missing"}}
	if !ValidVerificationChecks(valid) {
		t.Fatal("website check with a plain detail should be valid evidence")
	}
	if !ValidVerificationLimitations([]string{LimitationChecksChosenNone, LimitationNoWebPagesFound, LimitationNotebookChecksSkipped}) {
		t.Fatal("new limitations should be known")
	}
	tooLong := []VerificationCheck{{Name: VerificationCheckWebsite, Outcome: VerificationFailed, Detail: string(make([]byte, MaxVerificationDetailBytes+1))}}
	if ValidVerificationChecks(tooLong) {
		t.Fatal("an overlong detail should be refused")
	}
}
