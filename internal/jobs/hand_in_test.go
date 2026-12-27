package restjobs

import (
	"errors"
	"slices"
	"testing"
)

func postgresHandIn(t *testing.T, store *PostgresStore) AttemptHandle {
	t.Helper()
	if _, _, err := store.AdmitSessionThreadAs("run", "alice", Request{Repository: "widget", Task: "Decide"}); err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRemoteAttempt(t.Context(), "claim", "worker", "boot", []string{"widget"}, true)
	if err != nil {
		t.Fatal(err)
	}
	return claim.Attempt
}

func TestPostgresHandInRecordsStand(t *testing.T) {
	store := postgresTicketStore(t)
	attempt := postgresHandIn(t, store)
	if state, err := store.BeginHandIn(attempt, 2); err != nil || !slices.Equal(state.Results, []string{"", ""}) {
		t.Fatalf("begin: %+v, %v", state, err)
	}
	// What the first request wrote down stands, whatever a later one says.
	for _, want := range []struct {
		record func(AttemptHandle, int, string) (string, error)
		first  string
	}{{store.PlaceHandIn, "plan"}, {store.SettleHandIn, "+made"}} {
		for _, value := range []string{want.first, "other"} {
			if got, err := want.record(attempt, 1, value); err != nil || got != want.first {
				t.Errorf("%q is recorded as %q: %v", value, got, err)
			}
		}
	}
	if state, err := store.BeginHandIn(attempt, 2); err != nil || !slices.Equal(state.Results, []string{"", "+made"}) || state.Age < 0 {
		t.Errorf("begin again: %+v, %v", state, err)
	}
	// Another number of files is another request.
	if state, err := store.BeginHandIn(attempt, 3); err == nil {
		t.Errorf("begin with another number of files: %+v", state)
	}
	stale := attempt
	stale.OwnerToken = "0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := store.BeginHandIn(stale, 2); err == nil {
		t.Error("another owner began the hand-in")
	}
	if _, err := store.SettleHandIn(stale, 0, "+other"); err == nil {
		t.Error("another owner settled the hand-in")
	}
}

// The Worker may ask again after the run ended. Only a hand-in that was decided before is answered.
func TestPostgresHandInOfAnEndedRun(t *testing.T) {
	for _, decided := range []bool{true, false} {
		store := postgresTicketStore(t)
		attempt := postgresHandIn(t, store)
		if _, err := store.BeginHandIn(attempt, 2); err != nil {
			t.Fatal(err)
		}
		for position := range 2 {
			if position > 0 && !decided {
				break
			}
			if _, err := store.SettleHandIn(attempt, position, "+made"); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.FinishRemoteAttempt(attempt, StatusFailed, VerificationEvidence{}); err != nil {
			t.Fatal(err)
		}
		state, err := store.BeginHandIn(attempt, 2)
		if decided && (err != nil || !slices.Equal(state.Results, []string{"+made", "+made"})) || !decided && !errors.Is(err, ErrStaleAttempt) {
			t.Errorf("decided %v: %+v, %v", decided, state, err)
		}
	}
}

func TestPostgresHandInStopsAtACancellationAndAnExpiredLease(t *testing.T) {
	store := postgresTicketStore(t)
	attempt := postgresHandIn(t, store)
	if _, err := store.Cancel(attempt.JobID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginHandIn(attempt, 1); err == nil {
		t.Error("a canceled run began a hand-in")
	}

	store = postgresTicketStore(t)
	attempt = postgresHandIn(t, store)
	store.expireLeaseForTest(attempt.JobID)
	if _, err := store.BeginHandIn(attempt, 1); err == nil || errors.Is(err, ErrInvalidInput) {
		t.Errorf("a run whose lease is over began a hand-in: %v", err)
	}
}
