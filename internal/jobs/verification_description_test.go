package restjobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const storedCheckDescription = "npm test"

var storedCheckOutput = VerificationCheck{Name: "check-02", Outcome: VerificationFailed, Output: "FAIL <b>\n\tline", OutputTruncated: true, DurationMS: 1234}

func TestSnapshotJSONOmitsCheckDescriptionsButKeepsStoredEvidence(t *testing.T) {
	job := Snapshot{
		ID:     "job-1",
		Status: StatusSucceeded,
		Verification: &VerificationEvidence{
			Checks: []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed, Description: storedCheckDescription}},
		},
	}
	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(encoded), storedCheckDescription) || strings.Contains(string(encoded), `"description"`) {
		t.Fatalf("snapshot JSON exposes a check description: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"name":"check-01"`) {
		t.Fatalf("snapshot JSON dropped the check name: %s", encoded)
	}
	if job.Verification.Checks[0].Description != storedCheckDescription {
		t.Fatal("marshalling the snapshot changed the stored evidence")
	}
}

// runVerificationDescriptionRoundTrip checks that a configured check's description
// and what a check printed are kept when evidence is recorded, finished, and read back in every persistence mode.
func runVerificationDescriptionRoundTrip(t *testing.T, store interface {
	Admit(string, Request) (Snapshot, bool, error)
	ClaimNext() (Snapshot, error)
	RecordVerificationEvidence(string, VerificationEvidence) error
	Finish(string, Status) error
	Get(string) (Snapshot, error)
}) {
	t.Helper()
	job, _, err := store.Admit("verification-description", Request{Repository: "widget", Task: "run the checks"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	evidence := VerificationEvidence{Checks: []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed, Description: storedCheckDescription}, storedCheckOutput}}
	if err := store.RecordVerificationEvidence(job.ID, evidence); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Verification == nil || len(got.Verification.Checks) != 2 || got.Verification.Checks[0].Description != storedCheckDescription || got.Verification.Checks[1] != storedCheckOutput {
		t.Fatalf("stored verification = %+v, %v; want the check description and output", got.Verification, err)
	}
}

func TestVerificationDescriptionRoundTripsInMemory(t *testing.T) {
	manager, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runVerificationDescriptionRoundTrip(t, manager)
}

func TestVerificationDescriptionRoundTripsInSQLite(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "verification-description.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runVerificationDescriptionRoundTrip(t, store)
}

func TestVerificationDescriptionRoundTripsInPostgres(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL verification description coverage")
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
	runVerificationDescriptionRoundTrip(t, store)
}

func TestValidVerificationCheckDescriptionBounds(t *testing.T) {
	cases := []struct {
		name        string
		description string
		valid       bool
	}{
		{name: "absent", description: "", valid: true},
		{name: "short command", description: "npm test", valid: true},
		{name: "at the bound", description: strings.Repeat("a", MaxVerificationDescriptionBytes), valid: true},
		{name: "over the bound", description: strings.Repeat("a", MaxVerificationDescriptionBytes+1), valid: false},
		{name: "control character", description: "npm\x00test", valid: false},
		{name: "newline", description: "npm\ntest", valid: false},
		{name: "invalid UTF-8", description: "npm \xff", valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checks := []VerificationCheck{{Name: "check-01", Outcome: VerificationPassed, Description: tc.description}}
			if got := ValidVerificationChecks(checks); got != tc.valid {
				t.Fatalf("ValidVerificationChecks(description %d bytes) = %v, want %v", len(tc.description), got, tc.valid)
			}
		})
	}
}
