package restjobs

import (
	"os"
	"path/filepath"
	"testing"
)

const storedWebsiteDetail = "about.html links to images/team.jpg, which is missing"

// runVerificationDetailRoundTrip checks that a website check's detail is kept
// when evidence is recorded, finished, and read back in every persistence mode.
func runVerificationDetailRoundTrip(t *testing.T, store interface {
	Admit(string, Request) (Snapshot, bool, error)
	ClaimNext() (Snapshot, error)
	RecordVerificationEvidence(string, VerificationEvidence) error
	Finish(string, Status) error
	Get(string) (Snapshot, error)
}) {
	t.Helper()
	job, _, err := store.Admit("verification-detail", Request{Repository: "widget", Task: "check the site"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	evidence := VerificationEvidence{Checks: []VerificationCheck{{Name: VerificationCheckWebsite, Outcome: VerificationFailed, Detail: storedWebsiteDetail}}}
	if err := store.RecordVerificationEvidence(job.ID, evidence); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Verification == nil || len(got.Verification.Checks) != 1 || got.Verification.Checks[0].Detail != storedWebsiteDetail {
		t.Fatalf("stored verification = %+v, %v; want the website detail", got.Verification, err)
	}
}

func TestVerificationDetailRoundTripsInMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runVerificationDetailRoundTrip(t, manager)
}

func TestVerificationDetailRoundTripsInSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "verification-detail.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runVerificationDetailRoundTrip(t, store)
}

func TestVerificationDetailRoundTripsInPostgres(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL verification detail coverage")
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
	runVerificationDetailRoundTrip(t, store)
}
