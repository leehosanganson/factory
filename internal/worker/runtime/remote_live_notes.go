package runtime

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

const (
	// liveNoteRequestTimeout bounds one take, ack or close request to the Controller.
	liveNoteRequestTimeout = 15 * time.Second
)

// liveNotePollInterval is how often a running ticket attempt asks for waiting steer notes.
var liveNotePollInterval = 2 * time.Second

// liveNoteStopGrace is how long an interrupted turn on the Worker's host has to stop. When it does not, the
// job fails and no second agent starts. A paused runner bounds its own stop.
var liveNoteStopGrace = 15 * time.Second

// errLiveNotesInterrupt is the cause that ends one agent turn so a batch of steer notes can reach the agent.
// The job goes on; this is not a stop.
var errLiveNotesInterrupt = errors.New("steer notes interrupt the agent turn")

var errLiveStopFailed = errors.New("the agent did not stop for steer notes")

type remoteWorkerLiveAck struct {
	remoteWorkerAttemptRequest
	Batch     int64 `json:"batch"`
	Delivered bool  `json:"delivered"`
}

func liveAttemptRequest(attempt remoteWorkerAttempt) remoteWorkerAttemptRequest {
	return remoteWorkerAttemptRequest{Generation: attempt.Generation, OwnerToken: attempt.OwnerToken, WorkerID: attempt.WorkerID, BootID: attempt.BootID}
}

func liveNotesPath(attempt remoteWorkerAttempt, action string) string {
	return "/v1/worker/attempts/" + attempt.JobID + "/live-notes/" + action
}

// remoteWorkerLiveTake asks for waiting notes. Final is set once the agent's turn has ended, so
// the notes are taken without the settle time.
type remoteWorkerLiveTake struct {
	remoteWorkerAttemptRequest
	Final bool `json:"final,omitempty"`
}

func (c *remoteWorkerClient) takeLiveNotes(ctx context.Context, attempt remoteWorkerAttempt, final bool) (restjobs.LiveNoteBatch, int, error) {
	var batch restjobs.LiveNoteBatch
	status, err := c.do(ctx, http.MethodPost, liveNotesPath(attempt, "take"), remoteWorkerLiveTake{remoteWorkerAttemptRequest: liveAttemptRequest(attempt), Final: final}, &batch)
	return batch, status, err
}

func (c *remoteWorkerClient) ackLiveNotes(ctx context.Context, attempt remoteWorkerAttempt, batch int64, delivered bool) error {
	_, err := c.do(ctx, http.MethodPost, liveNotesPath(attempt, "ack"), remoteWorkerLiveAck{remoteWorkerAttemptRequest: liveAttemptRequest(attempt), Batch: batch, Delivered: delivered}, nil)
	return err
}

func (c *remoteWorkerClient) closeLiveNotes(ctx context.Context, attempt remoteWorkerAttempt) error {
	_, err := c.do(ctx, http.MethodPost, liveNotesPath(attempt, "close"), liveAttemptRequest(attempt), nil)
	return err
}

// liveNotes is one attempt's steer note channel. Takes run one at a time, and only while no batch is
// pending. A batch stays pending until an agent process has started with it and its acknowledgement
// has been sent. mu guards pending, stopTurn, inFlight, closing and acking; idle wakes waiters on those.
type liveNotes struct {
	client   *remoteWorkerClient
	attempt  remoteWorkerAttempt
	mu       sync.Mutex
	idle     *sync.Cond
	inFlight bool
	closing  bool
	disabled bool
	// acking counts the acknowledgements sent in the background that are in flight.
	acking  int
	pending *restjobs.LiveNoteBatch
	// sent holds the notes of every batch that reached an agent in this attempt, in order. sentBatches
	// names those batches. A batch stays here even when its acknowledgement was lost, so a take that
	// returns it again only acknowledges it and never interrupts the agent a second time.
	sent        []restjobs.PromptComment
	sentBatches map[int64]bool
	stopTurn    context.CancelCauseFunc
	// lost records that a turn lost its work after an interrupt and started again; see lostWork.
	lost atomic.Bool
}

// liveCloseAttempts is how many times a close is sent before the Worker gives up and says so.
var liveCloseAttempts = 3

// liveAckAttempts is how many times a batch acknowledgement is sent before the Worker gives up and says so.
var liveAckAttempts = 3

// liveRetryDelay is the wait before a retry, multiplied by the attempt number.
var liveRetryDelay = time.Second

func newLiveNotes(client *remoteWorkerClient, attempt remoteWorkerAttempt) *liveNotes {
	l := &liveNotes{client: client, attempt: attempt, sentBatches: map[int64]bool{}}
	l.idle = sync.NewCond(&l.mu)
	return l
}

// liveNotesFor returns the attempt's live channel, or nil when its notes wait for the next run. A
// ticket run whose agent cannot resume closes live notes at once and says why.
func liveNotesFor(client *remoteWorkerClient, claim remoteWorkerClaim, ticketRun bool) *liveNotes {
	if !ticketRun || !client.offersLiveNotes() {
		return nil
	}
	live := newLiveNotes(client, claim.Attempt)
	if !claim.liveNotesAdapter {
		log.Printf("job %s: its agent cannot resume, so live steer notes are closed and wait for the next run", claim.Job.ID)
		live.closeAttempt()
		return nil
	}
	return live
}

// poll asks for waiting notes until the attempt ends or the Controller stops answering takes.
func (l *liveNotes) poll(ctx context.Context) {
	ticker := time.NewTicker(liveNotePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		l.mu.Lock()
		if l.closing || l.disabled || l.pending != nil {
			l.mu.Unlock()
			continue
		}
		l.inFlight = true
		l.mu.Unlock()
		// A take outlives the attempt's cancellation: once the Controller has marked a batch taken, the
		// Worker must receive it, so abandon waits for this request rather than dropping its answer.
		takeCtx, cancel := context.WithTimeout(context.Background(), liveNoteRequestTimeout)
		batch, status, err := l.client.takeLiveNotes(takeCtx, l.attempt, false)
		cancel()
		l.mu.Lock()
		l.inFlight = false
		l.idle.Broadcast()
		switch {
		case err == nil && len(batch.Notes) > 0 && l.sentBatches[batch.Batch]:
			// The agent already has this batch; only its acknowledgement was lost.
			l.ackInBackgroundLocked(batch, false)
		case err == nil && len(batch.Notes) > 0:
			l.pending = &batch
			if l.stopTurn != nil && !l.closing {
				l.stopTurn(errLiveNotesInterrupt)
			}
		case err == nil:
		case status == http.StatusNotFound || status == http.StatusConflict || status == http.StatusNotImplemented:
			// The Controller no longer serves this attempt's notes, so polling ends and the notes wait for the next run.
			l.disabled = true
			log.Printf("live steer notes are off for job %s: the Controller refused the take", l.attempt.JobID)
		default:
			log.Printf("live steer notes not taken for job %s this time: %v", l.attempt.JobID, err)
		}
		l.mu.Unlock()
	}
}

// startTurn arms the turn's stop and returns the pending batch, if any, in one step. A batch that
// arrives later finds the stop and interrupts the turn, so no batch can fall between the two.
func (l *liveNotes) startTurn(stop context.CancelCauseFunc) *restjobs.LiveNoteBatch {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopTurn = stop
	if l.pending == nil {
		return nil
	}
	batch := *l.pending
	return &batch
}

// endTurn disarms the turn's stop.
func (l *liveNotes) endTurn() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopTurn = nil
}

// delivered records that an agent process started with a batch's prompt, and acknowledges it. The
// batch is remembered as sent even if the acknowledgement is lost. The acknowledgement runs in the
// background so the adapter's start path never waits on the Controller; quiesce waits for it, so it
// is complete or known to have failed before the channel closes.
func (l *liveNotes) delivered(batch restjobs.LiveNoteBatch) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.markSentLocked(batch)
	l.ackInBackgroundLocked(batch, true)
}

// markSentLocked remembers that batch reached an agent in this attempt. Callers hold mu.
func (l *liveNotes) markSentLocked(batch restjobs.LiveNoteBatch) {
	if l.sentBatches[batch.Batch] {
		return
	}
	l.sentBatches[batch.Batch] = true
	l.sent = append(l.sent, batch.Notes...)
}

// ackInBackgroundLocked sends a batch's acknowledgement in the background. When clearPending is set,
// the batch leaves pending whatever the acknowledgement's outcome, because the agent has it. Callers hold mu.
func (l *liveNotes) ackInBackgroundLocked(batch restjobs.LiveNoteBatch, clearPending bool) {
	l.acking++
	go func() {
		l.ack(batch, true)
		l.mu.Lock()
		if clearPending && l.pending != nil && l.pending.Batch == batch.Batch {
			l.pending = nil
		}
		l.acking--
		l.idle.Broadcast()
		l.mu.Unlock()
	}()
}

// ack sends an acknowledgement, retrying a lost one a few times. A batch whose acknowledgement never
// arrives is still remembered as sent, so the Worker does not interrupt the agent with it again.
func (l *liveNotes) ack(batch restjobs.LiveNoteBatch, delivered bool) {
	for try := 1; ; try++ {
		ctx, cancel := context.WithTimeout(context.Background(), liveNoteRequestTimeout)
		err := l.client.ackLiveNotes(ctx, l.attempt, batch.Batch, delivered)
		cancel()
		if err == nil {
			return
		}
		if try >= liveAckAttempts {
			log.Printf("live steer batch %d for job %s was not acknowledged after %d tries: %v", batch.Batch, l.attempt.JobID, try, err)
			return
		}
		time.Sleep(liveRetryDelay * time.Duration(try))
	}
}

// attemptNotes returns every note delivered to the agent in this attempt, in order. batch, when
// set and not yet delivered, is the batch about to start, and its notes come last.
func (l *liveNotes) attemptNotes(batch *restjobs.LiveNoteBatch) []restjobs.PromptComment {
	l.mu.Lock()
	defer l.mu.Unlock()
	notes := slices.Clone(l.sent)
	if batch != nil && !l.sentBatches[batch.Batch] {
		notes = append(notes, batch.Notes...)
	}
	return notes
}

// stopTaking ends takes for the rest of the attempt. A batch already taken stays pending and is
// still delivered; the attempt then runs no more interruptions.
func (l *liveNotes) stopTaking() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.disabled = true
	l.stopTurn = nil
}

// quiesce stops new takes and waits for a take in flight and for any acknowledgement, so the
// pending batch, if any, is settled. Callers hold mu, which is held again on return.
func (l *liveNotes) quiesce() {
	l.closing = true
	for l.inFlight || l.acking > 0 {
		l.idle.Wait()
	}
}

// closeAttempt withdraws the announcement and ends waiting notes. A close the Controller refuses is
// retried; when every try fails, the notes keep their waiting state until the Job ends, which reads
// them as ordinary next-run notes.
func (l *liveNotes) closeAttempt() {
	for try := 1; ; try++ {
		ctx, cancel := context.WithTimeout(context.Background(), liveNoteRequestTimeout)
		err := l.client.closeLiveNotes(ctx, l.attempt)
		cancel()
		if err == nil {
			return
		}
		if try >= liveCloseAttempts {
			log.Printf("live steer notes were not closed for job %s after %d tries: %v", l.attempt.JobID, try, err)
			return
		}
		time.Sleep(liveRetryDelay * time.Duration(try))
	}
}

// finish ends the agent's turn. A batch that is already pending, or one the Controller takes now
// without the settle time, is returned to the caller, which runs one more turn for it. Otherwise
// live notes close before checks start.
func (l *liveNotes) finish() bool {
	l.mu.Lock()
	l.quiesce()
	if l.pending != nil {
		l.closing = false
		l.mu.Unlock()
		return true
	}
	disabled := l.disabled
	l.mu.Unlock()
	if disabled {
		l.closeAttempt()
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveNoteRequestTimeout)
	batch, status, err := l.client.takeLiveNotes(ctx, l.attempt, true)
	cancel()
	if err == nil && len(batch.Notes) > 0 && l.wasSent(batch) {
		// The agent already has this batch, so only its acknowledgement is sent again.
		l.ack(batch, true)
		l.closeAttempt()
		return false
	}
	if err == nil && len(batch.Notes) > 0 {
		l.mu.Lock()
		l.pending = &batch
		l.closing = false
		l.mu.Unlock()
		return true
	}
	if err != nil && status != http.StatusNotFound && status != http.StatusConflict && status != http.StatusNotImplemented {
		log.Printf("final live steer take for job %s failed: %v", l.attempt.JobID, err)
	}
	l.closeAttempt()
	return false
}

// wasSent reports whether batch already reached an agent in this attempt.
func (l *liveNotes) wasSent(batch restjobs.LiveNoteBatch) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sentBatches[batch.Batch]
}

// abandon ends live notes when the job stops early. A batch that never reached an agent goes back to the next run.
func (l *liveNotes) abandon() {
	l.mu.Lock()
	l.quiesce()
	batch := l.pending
	l.pending = nil
	l.mu.Unlock()
	if batch != nil {
		l.ack(*batch, false)
	}
	l.closeAttempt()
}

// liveNotesPromptFallback is the prompt for a run without the session: the original task with every
// note the attempt has delivered, so notes from earlier batches are not lost with the session.
func liveNotesPromptFallback(original string, notes []restjobs.PromptComment) string {
	return original + "\n\n" + restjobs.LiveNotesPrompt(notes)
}

// runLiveTurns runs the agent in turns. Without live notes it is one run, as before. A batch stops the
// running turn, and the next turn carries the notes to the same session, or to a fresh run of the task
// when the session is gone. The live channel closes before checks start.
func runLiveTurns(ctx context.Context, runner harness.Runner, task harness.Task, live *liveNotes) (harness.Reply, error) {
	if live == nil {
		return runHarnessTask(ctx, runner, task)
	}
	pollCtx, stopPoll := context.WithCancel(ctx)
	defer stopPoll()
	go live.poll(pollCtx)
	original := task.Prompt
	for {
		if ctx.Err() != nil || stopRequested(ctx) {
			live.abandon()
			return harness.Reply{}, contextCause(ctx)
		}
		reply, interrupted, err := runLiveTurn(ctx, runner, task, original, live)
		if interrupted && ctx.Err() == nil && !stopRequested(ctx) {
			continue
		}
		if err == nil && ctx.Err() != nil {
			err = contextCause(ctx)
		}
		if err != nil {
			live.abandon()
			return reply, err
		}
		if !live.finish() {
			return reply, nil
		}
	}
}

// pausedRunner is a harness.Runner whose turns after a steer note carry the whole attempt's notes, and
// whose session loss is handled inside the run. A sandboxed agent is one: each turn is a new container, so
// the prompt says the agent was paused, and the sandbox retries a lost session itself.
type pausedRunner interface {
	harness.Runner
	pausedPrompt(original string, notes []restjobs.PromptComment) string
}

// interrupted reports whether ctx ended because a steer note interrupted its turn.
func interrupted(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errLiveNotesInterrupt)
}

// runLiveTurn runs one turn. A turn that carries a batch is resumed with the notes. It falls back to the
// original task with the notes when the session is gone (ErrSessionUnavailable), or when the resumed
// process started and produced no reply. The second case is decided by evidence, not by the error text:
// adapters print a failed resume's cause on stderr, so only the missing reply and the started process
// count. The fallback runs once, and its own failure is the turn's failure. A paused runner keeps its own
// session fallback. It reports whether a batch interrupted the turn.
//
// A paused run that loses its work after an interrupt starts again from the kept worktree with the
// original task and every note; no more notes are taken in the attempt, and the lost work is recorded.
func runLiveTurn(ctx context.Context, runner harness.Runner, turn harness.Task, original string, live *liveNotes) (harness.Reply, bool, error) {
	turnCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	batch := live.startTurn(stop)
	defer live.endTurn()
	paused, isPaused := runner.(pausedRunner)
	var processStarted atomic.Bool
	if batch != nil {
		turn.Resume = true
		turn.Started = func() {
			processStarted.Store(true)
			live.delivered(*batch)
		}
		if isPaused {
			turn.Prompt = paused.pausedPrompt(original, live.attemptNotes(batch))
		} else {
			turn.Prompt = restjobs.LiveNotesPrompt(batch.Notes)
		}
		// The session already knows the ticket's history. It goes along only in case that session is gone.
		turn.FreshHistory = ticketHistory(turn.Prompt, turn.FreshHistory)
	}
	type result struct {
		reply     harness.Reply
		err       error
		restarted bool
	}
	done := make(chan result, 1)
	go func() {
		reply, err := runTurn(turnCtx, runner, turn)
		if !isPaused && turn.Resume && turnCtx.Err() == nil && err != nil && (errors.Is(err, harness.ErrSessionUnavailable) || (processStarted.Load() && reply.Text == "")) {
			turn.Resume = false
			if batch != nil {
				turn.Prompt = liveNotesPromptFallback(original, live.attemptNotes(batch))
			} else {
				turn.Prompt = original
			}
			turn.FreshHistory = ticketHistory(turn.Prompt, turn.FreshHistory)
			reply, err = runTurn(turnCtx, runner, turn)
		}
		restarted := false
		if errors.Is(err, sandbox.ErrWorkLost) && !errors.Is(err, sandbox.ErrNotRemoved) && interrupted(turnCtx) && ctx.Err() == nil && !stopRequested(ctx) {
			next := live.lostWork()
			turn.Resume = false
			turn.Prompt = liveNotesPromptFallback(original, live.attemptNotes(next))
			turn.FreshHistory = ticketHistory(turn.Prompt, turn.FreshHistory)
			turn.Started = nil
			if next != nil {
				turn.Started = func() { live.delivered(*next) }
			}
			reply, err = runTurn(ctx, runner, turn)
			restarted = true
		}
		done <- result{reply, err, restarted}
	}()
	var res result
	if isPaused {
		// The sandbox bounds its own stop: it kills a container that does not hand back its work in time.
		// Removing the container, network, and grant comes on top, and the next turn waits for all of it.
		res = <-done
	} else {
		select {
		case res = <-done:
		case <-turnCtx.Done():
			select {
			case res = <-done:
			case <-time.After(liveNoteStopGrace):
				return harness.Reply{}, false, errLiveStopFailed
			}
		}
	}
	// An attempt ending during a pause must still report any lost work.
	if res.restarted || (ctx.Err() != nil && errors.Is(res.err, sandbox.ErrWorkLost)) {
		return res.reply, false, res.err
	}
	// The old container may still run, so nothing starts beside it: the attempt fails.
	if errors.Is(res.err, sandbox.ErrNotRemoved) {
		return res.reply, false, res.err
	}
	if interrupted(turnCtx) {
		return res.reply, true, nil
	}
	return res.reply, false, res.err
}

// contextCause is the reason an attempt's context ended, as a plain error.
func contextCause(ctx context.Context) error {
	if stopRequested(ctx) {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

// lostWork records that an interrupted turn lost its work, so the attempt starts again from the kept
// worktree. No more notes are taken in the attempt. It returns the batch that is waiting to reach the agent,
// which the restarted run carries.
func (l *liveNotes) lostWork() *restjobs.LiveNoteBatch {
	l.lost.Store(true)
	l.stopTaking()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending == nil {
		return nil
	}
	batch := *l.pending
	return &batch
}

// workLost reports whether an attempt's turn lost its work and started again. A nil notes ran no live steer.
func (l *liveNotes) workLost() bool {
	return l != nil && l.lost.Load()
}
