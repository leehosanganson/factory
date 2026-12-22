package restjobs

import "time"

// Live steer notes move through these stored states (see docs/roadmap/ticket-comments.md).
// The public live_state is derived from them when a timeline is read.
const (
	liveWaiting   = "waiting"
	liveSending   = "sending"
	liveDelivered = "live"
	liveUncertain = "uncertain"
)

// MaxLiveSteerBatches bounds the interruptions one Job may take. Later notes wait for a claim.
const MaxLiveSteerBatches = 3

// Waiting notes settle before they interrupt the agent: a batch is taken once the newest
// waiting note is this old, so notes sent close together share one interruption...
const liveSettleQuiet = 5 * time.Second

// ...and never later than this after the oldest waiting note, so a steady stream still gets through.
const liveSettleCap = 15 * time.Second

// liveNow is the store's clock for settling. Tests replace it.
var liveNow = func() time.Time { return time.Now().UTC() }

// liveSettled reports whether waiting notes written at times may interrupt the agent at now.
func liveSettled(times []time.Time, now time.Time) bool {
	if len(times) == 0 {
		return false
	}
	oldest, newest := times[0], times[0]
	for _, at := range times[1:] {
		if at.Before(oldest) {
			oldest = at
		}
		if at.After(newest) {
			newest = at
		}
	}
	return now.Sub(newest) >= liveSettleQuiet || now.Sub(oldest) >= liveSettleCap
}

// LiveNoteBatch is one interruption: the waiting notes a Worker sends to the running agent together.
type LiveNoteBatch struct {
	Batch int64           `json:"batch"`
	Notes []PromptComment `json:"notes"`
}

// publicLiveState derives what the timeline may say. A waiting or sending note is
// live only while its Job runs. Every claim settles earlier sending batches to
// uncertain first, so a running Job's sending batch belongs to its current generation.
func publicLiveState(stored string, jobRunning bool) string {
	switch stored {
	case liveWaiting, liveSending:
		if jobRunning {
			return liveWaiting
		}
		if stored == liveSending {
			return liveUncertain
		}
	case liveDelivered, liveUncertain:
		return stored
	}
	return ""
}

// AnnounceLiveNotes records that the attempt's Worker can take live steer notes.
// Only the current attempt's announcement counts, so a new claim starts without it.
func (m *LocalManager) AnnounceLiveNotes(attempt AttemptHandle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	entry.liveNotesGeneration = attempt.Generation
	return nil
}

func (m *LocalManager) liveAnnouncedLocked(jobID string) bool {
	entry := m.jobs[jobID]
	return entry != nil && entry.snapshot.Status == StatusRunning && entry.generation > 0 && entry.liveNotesGeneration == entry.generation
}

// TakeLiveNotes moves the Job's waiting notes to sending under this attempt's
// generation and returns them as one batch. Repeating the take before an
// acknowledgement returns the same batch. It returns nothing while cancellation
// is requested, once the interruption limit is reached, and while the waiting
// notes have not settled. final marks a take at the end of an agent turn, which
// takes them without the settle time.
func (m *LocalManager) TakeLiveNotes(attempt AttemptHandle, final bool) (LiveNoteBatch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return LiveNoteBatch{}, err
	}
	attemptThread := entry.threadID
	var highest int64
	var replay LiveNoteBatch
	for i := range m.comments {
		e := &m.comments[i].entry
		if e.SteerJobID != attempt.JobID {
			continue
		}
		highest = max(highest, e.liveBatch)
		switch {
		case e.liveState != liveSending:
		case e.liveGeneration != attempt.Generation:
			e.liveState = liveUncertain
		default:
			replay.Batch = e.liveBatch
			replay.Notes = append(replay.Notes, m.promptCommentLocked(attemptThread, *e))
		}
	}
	if replay.Batch != 0 {
		return replay, nil
	}
	if entry.snapshot.CancellationRequested || highest >= MaxLiveSteerBatches {
		m.endWaitingLocked(attempt.JobID)
		return LiveNoteBatch{}, nil
	}
	var waiting []*ThreadEntry
	for i := range m.comments {
		e := &m.comments[i].entry
		if e.SteerJobID == attempt.JobID && e.liveState == liveWaiting && e.Delivery == "next_run" {
			waiting = append(waiting, e)
		}
	}
	if len(waiting) == 0 {
		return LiveNoteBatch{}, nil
	}
	if !final && !liveSettled(entryTimes(waiting), liveNow()) {
		return LiveNoteBatch{}, nil
	}
	batch := LiveNoteBatch{Batch: highest + 1}
	var bytes int
	var taken []*ThreadEntry
	for _, e := range waiting {
		if len(taken) == maxPromptComments || bytes+len(e.Body) > maxPromptCommentBytes {
			break
		}
		bytes += len(e.Body)
		taken = append(taken, e)
	}
	for _, e := range taken {
		e.liveState, e.liveGeneration, e.liveBatch = liveSending, attempt.Generation, batch.Batch
		batch.Notes = append(batch.Notes, m.promptCommentLocked(attemptThread, *e))
	}
	return batch, nil
}

// AckLiveNotes records whether the Worker delivered a batch to the agent. A
// refused or stale acknowledgement changes nothing, so the note stays uncertain.
func (m *LocalManager) AckLiveNotes(attempt AttemptHandle, batch int64, delivered bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.ownsAttemptLocked(attempt); err != nil {
		return err
	}
	if batch < 1 {
		return ErrInvalidInput
	}
	// A batch that is neither sending nor live is refused: it was settled uncertain, or fell back.
	// A repeated acknowledgement of a live batch is a harmless no-op.
	held := false
	for i := range m.comments {
		e := &m.comments[i].entry
		if e.SteerJobID != attempt.JobID || e.liveBatch != batch || e.liveGeneration != attempt.Generation {
			continue
		}
		if e.liveState != liveSending && e.liveState != liveDelivered {
			continue
		}
		held = true
		if e.liveState == liveSending {
			if delivered {
				e.liveState, e.Delivery, e.DeliveredJobID = liveDelivered, "delivered", attempt.JobID
			} else {
				e.liveState = ""
			}
		}
	}
	if !held {
		return ErrStaleAttempt
	}
	return nil
}

// CloseLiveNotes stops live waiting for the attempt's Job and withdraws its announcement, for example before checks start.
func (m *LocalManager) CloseLiveNotes(attempt AttemptHandle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	entry.liveNotesGeneration = 0
	m.endWaitingLocked(attempt.JobID)
	return nil
}

func entryTimes(entries []*ThreadEntry) []time.Time {
	times := make([]time.Time, len(entries))
	for i, e := range entries {
		times[i] = e.CreatedAt
	}
	return times
}

func (m *LocalManager) endWaitingLocked(jobID string) {
	for i := range m.comments {
		if e := &m.comments[i].entry; e.SteerJobID == jobID && e.liveState == liveWaiting {
			e.liveState = ""
		}
	}
}

// memoryRole matches the role the claim prompt gives the same author.
func (m *LocalManager) memoryRole(threadID string, e ThreadEntry) string {
	thread := m.threads[threadID]
	switch {
	case thread == nil:
		return "teammate"
	case e.Author == thread.submitter:
		return "submitter"
	case e.Author == thread.owner:
		return "owner"
	}
	return "teammate"
}

func (m *LocalManager) promptCommentLocked(threadID string, e ThreadEntry) PromptComment {
	return PromptComment{Author: e.Author, Role: m.memoryRole(threadID, e), At: e.CreatedAt, Body: e.Body}
}

// memoryPublic fills the public live state of a stored entry. It derives the state as liveReadStateSQL
// does, so a read writes nothing: a sending batch whose attempt is gone reads as uncertain, and a
// waiting note without a live lease reads as an ordinary note.
func (m *LocalManager) memoryPublic(e ThreadEntry) ThreadEntry {
	if e.SteerJobID != "" {
		job := m.jobs[e.SteerJobID]
		running := job != nil && job.snapshot.Status == StatusRunning
		leased := running && time.Now().UTC().Before(job.leaseUntil)
		state := e.liveState
		switch {
		case state == liveSending && !(leased && job.generation == e.liveGeneration):
			state = liveUncertain
		case state == liveWaiting && !leased:
			state = ""
		}
		e.LiveState = publicLiveState(state, running)
	}
	return e
}

// settleSendingLocked stores uncertain for a Job's sending batches when its attempt finishes.
func (m *LocalManager) settleSendingLocked(jobID string) {
	for i := range m.comments {
		if e := &m.comments[i].entry; e.SteerJobID == jobID && e.liveState == liveSending {
			e.liveState = liveUncertain
		}
	}
}

// settleLiveLocked runs when a new claim starts. A batch still sending belongs
// to an earlier generation, so it is uncertain. Waiting notes are ordinary notes now.
func (m *LocalManager) settleLiveLocked(jobID string) {
	for i := range m.comments {
		e := &m.comments[i].entry
		if e.SteerJobID != jobID {
			continue
		}
		switch e.liveState {
		case liveSending:
			e.liveState = liveUncertain
		case liveWaiting:
			e.liveState = ""
		}
	}
}
