package restjobs

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotJSONOmitsCheckOutputButKeepsTheTime(t *testing.T) {
	job := Snapshot{ID: "job-1", Status: StatusFailed, Verification: &VerificationEvidence{Checks: []VerificationCheck{storedCheckOutput}}}
	encoded, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "FAIL") || strings.Contains(string(encoded), `"output`) || !strings.Contains(string(encoded), `"duration_ms":1234`) {
		t.Fatalf("snapshot JSON = %s, want the time and no output", encoded)
	}
	if job.Verification.Checks[0] != storedCheckOutput {
		t.Fatal("marshalling the snapshot changed the stored evidence")
	}
}

func TestValidCheckOutputBounds(t *testing.T) {
	lines := strings.Repeat("x\n", MaxVerificationOutputLines-1) + "x"
	for _, tc := range []struct {
		name     string
		output   string
		cut      bool
		duration int64
		valid    bool
	}{
		{"absent", "", false, 0, true},
		{"only a time", "", false, 12, true},
		{"text with tabs and lines", "a\n\tb", true, 0, true},
		{"at the byte limit", strings.Repeat("x", MaxVerificationOutputBytes), true, 0, true},
		{"over the byte limit", strings.Repeat("x", MaxVerificationOutputBytes+1), true, 0, false},
		{"at the line limit", lines, false, 0, true},
		{"over the line limit", lines + "\nx", false, 0, false},
		{"terminal codes", "\x1b[31mred", false, 0, false},
		{"invalid UTF-8", "\xff", false, 0, false},
		{"cut, but nothing kept", "", true, 0, false},
		{"longest time", "", false, MaxVerificationDurationMS, true},
		{"too long a time", "", false, MaxVerificationDurationMS + 1, false},
		{"negative time", "", false, -1, false},
	} {
		checks := []VerificationCheck{{Name: "tests", Outcome: VerificationFailed, Output: tc.output, OutputTruncated: tc.cut, DurationMS: tc.duration}}
		if got := ValidVerificationChecks(checks); got != tc.valid {
			t.Errorf("%s: valid = %v, want %v", tc.name, got, tc.valid)
		}
	}
}

// A row written before checks had output still reads.
func TestAnOldRowHasNoCheckOutput(t *testing.T) {
	path := filepath.Join(privateSQLiteDir(t), "old-row.db")
	store, err := OpenSQLiteStore(path, testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("old-row", Request{Repository: "widget", Task: "run the checks"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordVerificationEvidence(job.ID, VerificationEvidence{Checks: []VerificationCheck{{Name: "tests", Outcome: VerificationPassed, Output: "ok", DurationMS: 5}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	result, err := store.db.Exec(`UPDATE factory_job_verification_evidence SET evidence_json=? WHERE job_id=?`, `{"checks":[{"name":"tests","outcome":"passed"}],"limitations":[]}`, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		t.Fatalf("changed %d rows, want the old row in place", changed)
	}
	got, err := store.Get(job.ID)
	if want := (VerificationCheck{Name: "tests", Outcome: VerificationPassed}); err != nil || got.Verification == nil || len(got.Verification.Checks) != 1 || got.Verification.Checks[0] != want {
		t.Fatalf("old row = %+v, %v", got.Verification, err)
	}
}
