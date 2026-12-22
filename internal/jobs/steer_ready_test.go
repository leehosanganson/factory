package restjobs

import (
	"context"
	"path/filepath"
	"testing"
)

func TestLiveSteerReadyMemory(t *testing.T) {
	checkLiveSteerReady(t, func(t *testing.T) liveSteerStore { return testManager(t, testConfig()) })
}

func TestLiveSteerReadySQLite(t *testing.T) {
	checkLiveSteerReady(t, func(t *testing.T) liveSteerStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "ready.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.CloseStore() })
		return s
	})
}

func TestPostgresLiveSteerReady(t *testing.T) {
	checkLiveSteerReady(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
}

// checkLiveSteerReady pins when a note to a running Job can reach its agent before the next run.
func checkLiveSteerReady(t *testing.T, newStore func(*testing.T) liveSteerStore) {
	ready := func(t *testing.T, s liveSteerStore, jobID string) bool {
		t.Helper()
		ok, err := s.(interface {
			LiveSteerReady(context.Context, string) (bool, error)
		}).LiveSteerReady(context.Background(), jobID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	t.Run("needs an announced attempt", func(t *testing.T) {
		s := newStore(t)
		_, jobID, claim := liveFixture(t, s, false)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		if ready(t, s, jobID) {
			t.Fatal("unannounced attempt reported ready")
		}
		if err := s.AnnounceLiveNotes(claim.Attempt); err != nil {
			t.Fatal(err)
		}
		if !ready(t, s, jobID) {
			t.Fatal("announced attempt not ready")
		}
	})
	t.Run("stops at the interruption limit", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		for batch := 1; batch <= MaxLiveSteerBatches; batch++ {
			if !ready(t, s, jobID) {
				t.Fatalf("not ready before batch %d", batch)
			}
			addLiveSteer(t, s, threadID, jobID, "note "+string(rune('0'+batch)))
			taken, err := s.TakeLiveNotes(claim.Attempt, true)
			if err != nil || len(taken.Notes) != 1 {
				t.Fatalf("take %d: %+v %v", batch, taken, err)
			}
			if err := s.AckLiveNotes(claim.Attempt, taken.Batch, true); err != nil {
				t.Fatal(err)
			}
		}
		if ready(t, s, jobID) {
			t.Fatal("ready after the interruption limit")
		}
	})
	t.Run("stops when a stop is requested", func(t *testing.T) {
		s := newStore(t)
		_, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		if _, err := s.Cancel(jobID); err != nil {
			t.Fatal(err)
		}
		if ready(t, s, jobID) {
			t.Fatal("ready after a stop was requested")
		}
	})
	t.Run("stops when the lease expires", func(t *testing.T) {
		s := newStore(t)
		_, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		s.(leaseExpirer).expireLeaseForTest(jobID)
		if ready(t, s, jobID) {
			t.Fatal("ready with an expired lease")
		}
	})
}
