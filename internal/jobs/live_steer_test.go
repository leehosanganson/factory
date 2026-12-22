package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type liveSteerStore interface {
	discussionStore
	Cancel(string) (Snapshot, error)
	AnnounceLiveNotes(AttemptHandle) error
	TakeLiveNotes(AttemptHandle) (LiveNoteBatch, error)
	AckLiveNotes(AttemptHandle, int64, bool) error
	CloseLiveNotes(AttemptHandle) error
}

var _ leaseExpirer = (*LocalManager)(nil)

// leaseExpirer simulates a Worker that stops renewing its lease.
type leaseExpirer interface {
	expireLeaseForTest(jobID string)
}

func TestLiveSteerMemory(t *testing.T) {
	checkLiveSteer(t, func(t *testing.T) liveSteerStore { return testManager(t, testConfig()) })
	checkLiveSteerRaces(t, func(t *testing.T) liveSteerStore { return testManager(t, raceConfig()) })
}

func TestLiveSteerSQLite(t *testing.T) {
	checkLiveSteer(t, func(t *testing.T) liveSteerStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "live.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.CloseStore() })
		return s
	})
	checkLiveSteerRaces(t, func(t *testing.T) liveSteerStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "live-race.db"), raceConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.CloseStore() })
		return s
	})
}

func TestPostgresLiveSteer(t *testing.T) {
	checkLiveSteer(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
	checkLiveSteerRaces(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
}

// liveFixture starts one claimed Job on a new ticket. The caller finishes it.
func liveFixture(t *testing.T, s liveSteerStore, announce bool) (threadID, jobID string, claim AttemptClaim) {
	t.Helper()
	th, _, err := s.AdmitThreadAs(t.Name(), "alice", Request{Repository: "widget", Task: "original"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err = s.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if announce {
		if err := s.AnnounceLiveNotes(claim.Attempt); err != nil {
			t.Fatal(err)
		}
	}
	return th.Thread.ID, claim.Job.ID, claim
}

func addLiveSteer(t *testing.T, s liveSteerStore, threadID, jobID, body string) ThreadEntry {
	t.Helper()
	entry, err := s.AddComment(context.Background(), Comment{ThreadID: threadID, Author: "alice", Key: "key-" + body, Body: body, SteerJobID: jobID, CanStart: true})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

func liveEntries(t *testing.T, s liveSteerStore, threadID string) map[string]ThreadEntry {
	t.Helper()
	entries, err := s.ThreadComments(context.Background(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]ThreadEntry)
	for _, e := range entries {
		out[e.Body] = e
	}
	return out
}

// raceConfig keeps every note on the timeline, so eviction cannot hide a lost note.
func raceConfig() Config {
	return Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 64, MaxEventsPerJob: 64}
}

// Concurrent notes, takes and acknowledgements never put one note in two batches.
func checkLiveSteerRaces(t *testing.T, newStore func(*testing.T) liveSteerStore) {
	s := newStore(t)
	threadID, jobID, claim := liveFixture(t, s, true)
	defer s.FinishAttempt(claim.Attempt, StatusFailed)
	const notes = 12
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < notes; i++ {
			if _, err := s.AddComment(context.Background(), Comment{ThreadID: threadID, Author: "alice", Key: "race-" + string(rune('a'+i)), Body: "note-" + string(rune('a'+i)), SteerJobID: jobID, CanStart: true}); err != nil {
				t.Errorf("add note %d: %v", i, err)
				return
			}
		}
	}()
	seen := map[string]int64{}
	take := func() bool {
		batch, err := s.TakeLiveNotes(claim.Attempt)
		if err != nil {
			t.Errorf("take: %v", err)
			return false
		}
		if len(batch.Notes) == 0 {
			return false
		}
		for _, note := range batch.Notes {
			if previous, ok := seen[note.Body]; ok && previous != batch.Batch {
				t.Errorf("%s in batches %d and %d", note.Body, previous, batch.Batch)
			}
			seen[note.Body] = batch.Batch
		}
		if err := s.AckLiveNotes(claim.Attempt, batch.Batch, true); err != nil {
			t.Errorf("ack batch %d: %v", batch.Batch, err)
		}
		return true
	}
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		take()
	}
	for take() {
	}
	live := 0
	for body, entry := range liveEntries(t, s, threadID) {
		if entry.LiveState == "live" {
			live++
			if entry.Delivery != "delivered" || seen[body] == 0 {
				t.Errorf("%s is live but was not taken: %+v", body, entry)
			}
		} else if entry.LiveState != "" || entry.Delivery != "next_run" {
			t.Errorf("%s left in state %+v", body, entry)
		}
	}
	if live != len(seen) || live == 0 || len(seen) > notes {
		t.Fatalf("live=%d taken=%d", live, len(seen))
	}
}

func checkLiveSteer(t *testing.T, newStore func(*testing.T) liveSteerStore) {
	t.Run("two notes share one interruption", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		if e := addLiveSteer(t, s, threadID, jobID, "one"); e.LiveState != "waiting" || e.Delivery != "next_run" {
			t.Fatalf("note state = %+v", e)
		}
		addLiveSteer(t, s, threadID, jobID, "two")
		batch, err := s.TakeLiveNotes(claim.Attempt)
		if err != nil {
			t.Fatal(err)
		}
		if batch.Batch != 1 || len(batch.Notes) != 2 || batch.Notes[0].Body != "one" || batch.Notes[1].Body != "two" {
			t.Fatalf("batch = %+v", batch)
		}
		if got := liveEntries(t, s, threadID)["one"].LiveState; got != "waiting" {
			t.Fatalf("sending note shows %q", got)
		}
		again, err := s.TakeLiveNotes(claim.Attempt)
		if err != nil || again.Batch != 1 || len(again.Notes) != 2 {
			t.Fatalf("lost answer replay = %+v %v", again, err)
		}
		if err := s.AckLiveNotes(claim.Attempt, 1, true); err != nil {
			t.Fatal(err)
		}
		if err := s.AckLiveNotes(claim.Attempt, 1, true); err != nil {
			t.Fatalf("repeated acknowledgement: %v", err)
		}
		for _, body := range []string{"one", "two"} {
			e := liveEntries(t, s, threadID)[body]
			if e.LiveState != "live" || e.Delivery != "delivered" || e.DeliveredJobID != jobID {
				t.Fatalf("%s after acknowledgement = %+v", body, e)
			}
		}
		if empty, err := s.TakeLiveNotes(claim.Attempt); err != nil || len(empty.Notes) != 0 {
			t.Fatalf("nothing should wait after delivery: %+v %v", empty, err)
		}
	})

	t.Run("an undelivered batch returns to the next run and the limit ends live waiting", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		for i, body := range []string{"a", "b", "c"} {
			addLiveSteer(t, s, threadID, jobID, body)
			batch, err := s.TakeLiveNotes(claim.Attempt)
			if err != nil || batch.Batch != int64(i+1) || len(batch.Notes) != 1 {
				t.Fatalf("take %d = %+v %v", i+1, batch, err)
			}
			if err := s.AckLiveNotes(claim.Attempt, batch.Batch, i != 1); err != nil {
				t.Fatal(err)
			}
		}
		if got := liveEntries(t, s, threadID)["b"]; got.LiveState != "" || got.Delivery != "next_run" {
			t.Fatalf("undelivered note = %+v", got)
		}
		addLiveSteer(t, s, threadID, jobID, "d")
		if batch, err := s.TakeLiveNotes(claim.Attempt); err != nil || len(batch.Notes) != 0 {
			t.Fatalf("limit should refuse batch four: %+v %v", batch, err)
		}
		if got := liveEntries(t, s, threadID)["d"]; got.LiveState != "" || got.Delivery != "next_run" {
			t.Fatalf("note past the limit = %+v", got)
		}
	})

	t.Run("a stale or refused acknowledgement stays uncertain", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		addLiveSteer(t, s, threadID, jobID, "sent")
		if _, err := s.TakeLiveNotes(claim.Attempt); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
			t.Fatal(err)
		}
		if got := liveEntries(t, s, threadID)["sent"]; got.LiveState != "uncertain" || got.Delivery != "next_run" {
			t.Fatalf("batch after the run ended = %+v", got)
		}
		if err := s.AckLiveNotes(claim.Attempt, 1, true); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("late acknowledgement = %v", err)
		}
		if got := liveEntries(t, s, threadID)["sent"]; got.LiveState != "uncertain" || got.Delivery != "next_run" {
			t.Fatalf("refused acknowledgement changed the note: %+v", got)
		}
	})

	t.Run("cancellation wins over a waiting note", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		addLiveSteer(t, s, threadID, jobID, "late")
		if _, err := s.Cancel(jobID); err != nil {
			t.Fatal(err)
		}
		if batch, err := s.TakeLiveNotes(claim.Attempt); err != nil || len(batch.Notes) != 0 {
			t.Fatalf("take after cancel = %+v %v", batch, err)
		}
	})

	t.Run("without an announcement a note waits for the next run", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, false)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		if e := addLiveSteer(t, s, threadID, jobID, "plain"); e.LiveState != "" || e.Delivery != "next_run" {
			t.Fatalf("unannounced note = %+v", e)
		}
		if batch, err := s.TakeLiveNotes(claim.Attempt); err != nil || len(batch.Notes) != 0 {
			t.Fatalf("take without announcement = %+v %v", batch, err)
		}
	})

	t.Run("closing live waiting before checks returns notes to the next run", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		addLiveSteer(t, s, threadID, jobID, "closing")
		if err := s.CloseLiveNotes(claim.Attempt); err != nil {
			t.Fatal(err)
		}
		if got := liveEntries(t, s, threadID)["closing"]; got.LiveState != "" || got.Delivery != "next_run" {
			t.Fatalf("closed note = %+v", got)
		}
	})

	t.Run("a note written after the close is not waiting for the closed attempt", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		if err := s.CloseLiveNotes(claim.Attempt); err != nil {
			t.Fatal(err)
		}
		addLiveSteer(t, s, threadID, jobID, "during checks")
		if got := liveEntries(t, s, threadID)["during checks"]; got.LiveState != "" || got.Delivery != "next_run" {
			t.Fatalf("note during checks = %+v, want an ordinary next_run note", got)
		}
	})

	t.Run("a Worker that loses its lease leaves its batch uncertain", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		addLiveSteer(t, s, threadID, jobID, "lost")
		if _, err := s.TakeLiveNotes(claim.Attempt); err != nil {
			t.Fatal(err)
		}
		s.(leaseExpirer).expireLeaseForTest(jobID)
		if got := liveEntries(t, s, threadID)["lost"]; got.LiveState != "uncertain" || got.Delivery != "next_run" {
			t.Fatalf("batch after the lease expired = %+v", got)
		}
		if err := s.AckLiveNotes(claim.Attempt, 1, true); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("acknowledgement after the lease expired = %v", err)
		}
		if _, err := s.TakeLiveNotes(claim.Attempt); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("take after the lease expired = %v", err)
		}
	})

	t.Run("a finished Job refuses a steer note", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		if err := s.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(context.Background(), Comment{ThreadID: threadID, Author: "alice", Key: "after", Body: "after", SteerJobID: jobID, CanStart: true}); err == nil {
			t.Fatal("steer note on a finished Job was saved")
		}
	})
}

func (m *LocalManager) expireLeaseForTest(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[jobID].leaseUntil = time.Now().UTC().Add(-time.Second)
}

func (s *SQLiteStore) expireLeaseForTest(jobID string) {
	past := time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	if _, err := s.db.Exec(`UPDATE factory_worker_ownership SET lease_until=? WHERE job_id=?`, past, jobID); err != nil {
		panic(err)
	}
}

func (s *PostgresStore) expireLeaseForTest(jobID string) {
	if _, err := s.db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE job_id=$1`, jobID); err != nil {
		panic(err)
	}
}
