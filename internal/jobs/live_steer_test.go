package restjobs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type liveSteerStore interface {
	discussionStore
	Cancel(string) (Snapshot, error)
	AnnounceLiveNotes(AttemptHandle) error
	TakeLiveNotes(AttemptHandle, bool) (LiveNoteBatch, error)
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
	checkLiveSteerSettle(t, func(t *testing.T) liveSteerStore { return testManager(t, testConfig()) })
	checkLiveSteerFences(t, func(t *testing.T) liveSteerStore { return testManager(t, testConfig()) })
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
	checkLiveSteerSettle(t, func(t *testing.T) liveSteerStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "live-settle.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.CloseStore() })
		return s
	})
	checkLiveSteerFences(t, func(t *testing.T) liveSteerStore {
		s, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "live-fence.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.CloseStore() })
		return s
	})
	t.Run("a batch sent before a restart reads uncertain after the store reopens", func(t *testing.T) {
		path := filepath.Join(privateSQLiteDir(t), "live-restart.db")
		s, err := OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		threadID, jobID, claim := liveFixture(t, s, true)
		addLiveSteer(t, s, threadID, jobID, "kept")
		if _, err := s.TakeLiveNotes(claim.Attempt, true); err != nil {
			t.Fatal(err)
		}
		s.expireLeaseForTest(jobID)
		if err := s.CloseStore(); err != nil {
			t.Fatal(err)
		}
		reopened, err := OpenSQLiteStore(path, testConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.CloseStore()
		if got := liveEntries(t, reopened, threadID)["kept"]; got.LiveState != "uncertain" || got.Delivery != "next_run" {
			t.Fatalf("batch after restart = %+v", got)
		}
	})
}

func TestPostgresLiveSteer(t *testing.T) {
	checkLiveSteer(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
	checkLiveSteerRaces(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
	checkLiveSteerSettle(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
	checkLiveSteerFences(t, func(t *testing.T) liveSteerStore { return postgresTicketStore(t) })
}

// otherToken returns a well-formed owner token that differs from token.
func otherToken(token string) string {
	last := byte('a')
	if token[len(token)-1] == last {
		last = 'b'
	}
	return token[:len(token)-1] + string(last)
}

// checkLiveSteerFences covers identities that must not act on a batch, and Job endings.
func checkLiveSteerFences(t *testing.T, newStore func(*testing.T) liveSteerStore) {
	t.Run("a wrong owner, worker or generation cannot take, acknowledge or close", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		addLiveSteer(t, s, threadID, jobID, "fenced")
		wrong := map[string]AttemptHandle{}
		owner := claim.Attempt
		owner.OwnerToken = otherToken(owner.OwnerToken)
		wrong["owner"] = owner
		if claim.Attempt.WorkerID != "" {
			worker := claim.Attempt
			worker.WorkerID = worker.WorkerID + "-other"
			wrong["worker"] = worker
		}
		generation := claim.Attempt
		generation.Generation++
		wrong["generation"] = generation
		for name, handle := range wrong {
			if _, err := s.TakeLiveNotes(handle, true); !errors.Is(err, ErrStaleAttempt) {
				t.Errorf("%s take = %v", name, err)
			}
			if err := s.AckLiveNotes(handle, 1, true); !errors.Is(err, ErrStaleAttempt) {
				t.Errorf("%s ack = %v", name, err)
			}
			if err := s.CloseLiveNotes(handle); !errors.Is(err, ErrStaleAttempt) {
				t.Errorf("%s close = %v", name, err)
			}
		}
		batch, err := s.TakeLiveNotes(claim.Attempt, true)
		if err != nil || len(batch.Notes) != 1 {
			t.Fatalf("owner take after refused identities = %+v, %v", batch, err)
		}
		if err := s.AckLiveNotes(claim.Attempt, batch.Batch, true); err != nil {
			t.Fatal(err)
		}
		if got := liveEntries(t, s, threadID)["fenced"]; got.LiveState != "live" || got.Delivery != "delivered" {
			t.Fatalf("note after the owner acknowledged = %+v", got)
		}
	})

	t.Run("a second Job cannot acknowledge or close another Job's batch", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		addLiveSteer(t, s, threadID, jobID, "owned")
		if _, _, err := s.AdmitThreadAs(t.Name()+" second", "alice", Request{Repository: "widget", Task: "second"}); err != nil {
			t.Fatal(err)
		}
		other, err := s.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AnnounceLiveNotes(other.Attempt); err != nil {
			t.Fatal(err)
		}
		defer s.FinishAttempt(other.Attempt, StatusFailed)
		batch, err := s.TakeLiveNotes(claim.Attempt, true)
		if err != nil || len(batch.Notes) != 1 {
			t.Fatalf("take = %+v, %v", batch, err)
		}
		if err := s.AckLiveNotes(other.Attempt, batch.Batch, true); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("other Job acknowledged = %v", err)
		}
		if err := s.CloseLiveNotes(other.Attempt); err != nil {
			t.Fatalf("other Job close = %v", err)
		}
		if got := liveEntries(t, s, threadID)["owned"]; got.LiveState == "live" || got.Delivery == "delivered" {
			t.Fatalf("other Job changed the batch: %+v", got)
		}
		if err := s.AckLiveNotes(claim.Attempt, batch.Batch, true); err != nil {
			t.Fatalf("owner acknowledgement = %v", err)
		}
	})

	t.Run("a Job that ends with a waiting note returns it to the next run", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		addLiveSteer(t, s, threadID, jobID, "late")
		if err := s.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
			t.Fatal(err)
		}
		if got := liveEntries(t, s, threadID)["late"]; got.LiveState != "" || got.Delivery != "next_run" {
			t.Fatalf("waiting note after the Job ended = %+v", got)
		}
	})

	t.Run("a note from a run that ended uncertain reaches the next claim marked as possibly seen", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		addLiveSteer(t, s, threadID, jobID, "maybe")
		if _, err := s.TakeLiveNotes(claim.Attempt, true); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishAttempt(claim.Attempt, StatusFailed); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(context.Background(), Comment{ThreadID: threadID, Author: "alice", Key: "next-run", Body: "next run", CanStart: true}); err != nil {
			t.Fatal(err)
		}
		next, err := s.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if next.Job.Comments == nil {
			t.Fatal("next claim has no ticket comments")
		}
		var found bool
		for _, note := range next.Job.Comments.Notes {
			if note.Body == "maybe" {
				found = true
				if !note.Uncertain {
					t.Fatalf("possibly seen note is not marked: %+v", note)
				}
			}
		}
		if !found {
			t.Fatalf("next claim lost the note: %+v", next.Job.Comments.Notes)
		}
		if prompt := next.Job.Comments.Prompt("task"); !strings.Contains(prompt, `delivery="may-have-been-seen"`) {
			t.Fatalf("prompt does not mark the note: %s", prompt)
		}
	})

	t.Run("a cancelled Job keeps a batch the agent already acknowledged", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		addLiveSteer(t, s, threadID, jobID, "acked")
		batch, err := s.TakeLiveNotes(claim.Attempt, true)
		if err != nil || len(batch.Notes) != 1 {
			t.Fatalf("take = %+v, %v", batch, err)
		}
		if _, err := s.Cancel(jobID); err != nil {
			t.Fatal(err)
		}
		if err := s.AckLiveNotes(claim.Attempt, batch.Batch, true); err != nil {
			t.Fatalf("ack after cancel = %v", err)
		}
		if err := s.FinishAttempt(claim.Attempt, StatusCanceled); err != nil {
			t.Fatal(err)
		}
		if got := liveEntries(t, s, threadID)["acked"]; got.LiveState != "live" || got.Delivery != "delivered" {
			t.Fatalf("acknowledged note after cancel = %+v", got)
		}
	})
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
	readerDone := make(chan struct{})
	stopReader := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-stopReader:
				return
			default:
			}
			if _, err := s.ThreadComments(context.Background(), threadID); err != nil {
				t.Errorf("timeline read during take and ack: %v", err)
				return
			}
		}
	}()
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
		batch, err := s.TakeLiveNotes(claim.Attempt, true)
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
	close(stopReader)
	<-readerDone
	live := 0
	accounted := 0
	for body, entry := range liveEntries(t, s, threadID) {
		if strings.HasPrefix(body, "note-") {
			accounted++
		}
		if entry.LiveState == "live" {
			live++
			if entry.Delivery != "delivered" || seen[body] == 0 {
				t.Errorf("%s is live but was not taken: %+v", body, entry)
			}
		} else if entry.LiveState != "" || entry.Delivery != "next_run" {
			t.Errorf("%s left in state %+v", body, entry)
		}
	}
	if accounted != notes {
		t.Fatalf("timeline has %d of %d notes", accounted, notes)
	}
	if live != len(seen) || len(seen) > notes {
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
		batch, err := s.TakeLiveNotes(claim.Attempt, true)
		if err != nil {
			t.Fatal(err)
		}
		if batch.Batch != 1 || len(batch.Notes) != 2 || batch.Notes[0].Body != "one" || batch.Notes[1].Body != "two" {
			t.Fatalf("batch = %+v", batch)
		}
		if got := liveEntries(t, s, threadID)["one"].LiveState; got != "waiting" {
			t.Fatalf("sending note shows %q", got)
		}
		again, err := s.TakeLiveNotes(claim.Attempt, true)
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
		if empty, err := s.TakeLiveNotes(claim.Attempt, true); err != nil || len(empty.Notes) != 0 {
			t.Fatalf("nothing should wait after delivery: %+v %v", empty, err)
		}
	})

	t.Run("an undelivered batch returns to the next run and the limit ends live waiting", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		for i, body := range []string{"a", "b", "c"} {
			addLiveSteer(t, s, threadID, jobID, body)
			batch, err := s.TakeLiveNotes(claim.Attempt, true)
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
		if batch, err := s.TakeLiveNotes(claim.Attempt, true); err != nil || len(batch.Notes) != 0 {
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
		if _, err := s.TakeLiveNotes(claim.Attempt, true); err != nil {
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
		if batch, err := s.TakeLiveNotes(claim.Attempt, true); err != nil || len(batch.Notes) != 0 {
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
		if batch, err := s.TakeLiveNotes(claim.Attempt, true); err != nil || len(batch.Notes) != 0 {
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
		if _, err := s.TakeLiveNotes(claim.Attempt, true); err != nil {
			t.Fatal(err)
		}
		s.(leaseExpirer).expireLeaseForTest(jobID)
		if got := liveEntries(t, s, threadID)["lost"]; got.LiveState != "uncertain" || got.Delivery != "next_run" {
			t.Fatalf("batch after the lease expired = %+v", got)
		}
		if err := s.AckLiveNotes(claim.Attempt, 1, true); !errors.Is(err, ErrStaleAttempt) {
			t.Fatalf("acknowledgement after the lease expired = %v", err)
		}
		if _, err := s.TakeLiveNotes(claim.Attempt, true); !errors.Is(err, ErrStaleAttempt) {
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

// checkLiveSteerSettle controls the store's clock. Notes written near base settle
// once five seconds pass; a take that is not final waits for them, and a final take does not.
func checkLiveSteerSettle(t *testing.T, newStore func(*testing.T) liveSteerStore) {
	base := time.Now().UTC()
	var offset time.Duration
	liveNow = func() time.Time { return base.Add(offset) }
	t.Cleanup(func() { liveNow = func() time.Time { return time.Now().UTC() } })
	t.Run("three quick notes share one interruption", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		for _, body := range []string{"one", "two", "three"} {
			addLiveSteer(t, s, threadID, jobID, body)
		}
		// A busy machine may take seconds to write the notes, so the clock starts after the last one.
		base, offset = time.Now().UTC(), 2*time.Second
		if batch, err := s.TakeLiveNotes(claim.Attempt, false); err != nil || len(batch.Notes) != 0 {
			t.Fatalf("take before the quiet time = %+v %v, want nothing", batch, err)
		}
		offset = 6 * time.Second
		batch, err := s.TakeLiveNotes(claim.Attempt, false)
		if err != nil || batch.Batch != 1 || len(batch.Notes) != 3 {
			t.Fatalf("take after the quiet time = %+v %v, want all three notes in batch 1", batch, err)
		}
	})
	t.Run("a final take does not wait", func(t *testing.T) {
		s := newStore(t)
		threadID, jobID, claim := liveFixture(t, s, true)
		defer s.FinishAttempt(claim.Attempt, StatusFailed)
		addLiveSteer(t, s, threadID, jobID, "late")
		offset = 0
		batch, err := s.TakeLiveNotes(claim.Attempt, true)
		if err != nil || batch.Batch != 1 || len(batch.Notes) != 1 {
			t.Fatalf("final take = %+v %v, want the note now", batch, err)
		}
	})
}

func TestLiveSettledRules(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	cases := []struct {
		name  string
		times []time.Time
		now   time.Time
		want  bool
	}{
		{"no notes", nil, at(60), false},
		{"quiet for five seconds", []time.Time{at(0), at(1), at(2)}, at(7), true},
		{"newest note still fresh", []time.Time{at(0), at(1), at(2)}, at(6), false},
		{"steady stream hits the cap", []time.Time{at(0), at(4), at(8), at(12)}, at(15), true},
		{"steady stream before the cap", []time.Time{at(0), at(4), at(8), at(12)}, at(14), false},
	}
	for _, tc := range cases {
		if got := liveSettled(tc.times, tc.now); got != tc.want {
			t.Errorf("%s: liveSettled = %t, want %t", tc.name, got, tc.want)
		}
	}
}
