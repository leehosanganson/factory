package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/a2api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

// liveFake is the Controller's live-notes routes. Each take returns the next queued batch, if any.
type liveFake struct {
	queue     chan restjobs.LiveNoteBatch
	taken     chan struct{}
	mu        sync.Mutex
	acks      []string
	closes    int
	ackStatus int
	// ackFailures refuses that many acknowledgements, then accepts them.
	ackFailures int
	// ackDelay slows every acknowledgement, as a slow Controller would.
	ackDelay time.Duration
	// closeFailures refuses that many closes before accepting one.
	closeFailures int
	// batchLimit, when set, is how many batches the Controller hands out.
	batchLimit, handedOut int
}

func newLiveFake() *liveFake {
	return &liveFake{queue: make(chan restjobs.LiveNoteBatch, 10), taken: make(chan struct{}, 100)}
}

func (f *liveFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch path.Base(r.URL.Path) {
	case "take":
		var batch restjobs.LiveNoteBatch
		f.mu.Lock()
		if f.batchLimit == 0 || f.handedOut < f.batchLimit {
			select {
			case batch = <-f.queue:
				f.handedOut++
			default:
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(batch)
		select {
		case f.taken <- struct{}{}:
		default:
		}
	case "ack":
		var body remoteWorkerLiveAck
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		time.Sleep(f.ackDelay)
		f.mu.Lock()
		f.acks = append(f.acks, fmt.Sprintf("%d:%t", body.Batch, body.Delivered))
		status := f.ackStatus
		if f.ackFailures > 0 {
			f.ackFailures--
			status = http.StatusInternalServerError
		}
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "close":
		f.mu.Lock()
		refused := f.closeFailures > 0
		if refused {
			f.closeFailures--
		} else {
			f.closes++
		}
		f.mu.Unlock()
		if refused {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *liveFake) recorded() (acks []string, closes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.acks...), f.closes
}

// turnRunner scripts each turn of an agent. It records the task each turn got.
type turnRunner struct {
	mu     sync.Mutex
	tasks  []harness.Task
	script func(ctx context.Context, n int, task harness.Task) (harness.Reply, error)
}

func (r *turnRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.mu.Lock()
	n := len(r.tasks)
	r.tasks = append(r.tasks, task)
	r.mu.Unlock()
	return r.script(ctx, n, task)
}

func (r *turnRunner) turns() []harness.Task {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]harness.Task(nil), r.tasks...)
}

// started tells the Worker the agent process started with this turn's prompt.
func started(task harness.Task) {
	if task.Started != nil {
		task.Started()
	}
}

func liveTestLive(t *testing.T, f *liveFake) *liveNotes {
	t.Helper()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	client := &remoteWorkerClient{baseURL: server.URL, secret: "test-secret", client: server.Client(), workerID: "worker-a", bootID: "boot-a"}
	attempt := remoteWorkerAttempt{JobID: "00000000-0000-4000-8000-000000000001", Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}
	return newLiveNotes(client, attempt)
}

func withFastLiveNotes(t *testing.T) {
	t.Helper()
	poll, grace, retry := liveNotePollInterval, liveNoteStopGrace, liveRetryDelay
	liveNotePollInterval, liveRetryDelay = time.Millisecond, time.Millisecond
	t.Cleanup(func() { liveNotePollInterval, liveNoteStopGrace, liveRetryDelay = poll, grace, retry })
}

var noteTime = time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)

func TestProcessSilentTurn(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	var usage harness.UsageLog
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			task.Usage.Add(harness.Usage{Input: new(int64(5))})
			f.queue <- note(1, "continue")
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		started(task)
		return harness.Reply{Text: "done"}, nil
	}}
	reply, err := runLiveTurns(t.Context(), runner, harness.Task{Prompt: "original task", Usage: &usage}, live)
	if err != nil || reply.Text != "done" || usage.Report() != nil {
		t.Fatalf("reply=%q err=%v usage=%+v", reply.Text, err, usage.Report())
	}
}

// reportedTurn is a turn whose agent answers and says what it used.
func reportedTurn(task harness.Task) (harness.Reply, error) {
	started(task)
	task.Usage.Add(harness.Usage{Input: new(int64(5))})
	return harness.Reply{Text: "done"}, nil
}

// wantUsage checks the run's input count. 0 means that it must be unknown.
func wantUsage(t *testing.T, usage *harness.UsageLog, want int64) {
	t.Helper()
	got := usage.Report()
	if want == 0 && got != nil || want != 0 && (got == nil || got.Input == nil || *got.Input != want) {
		t.Fatalf("usage=%+v, want input %d", got, want)
	}
}

func TestProcessRetryCountsOnlyWhatIsKnown(t *testing.T) {
	for name, test := range map[string]struct {
		live, starts bool
		err          error
		want         int64
	}{
		"session gone, never started":          {err: harness.ErrSessionUnavailable, want: 5},
		"session gone, started":                {err: harness.ErrSessionUnavailable, starts: true},
		"steered, session gone, never started": {live: true, err: harness.ErrSessionUnavailable, want: 10},
		"steered, session gone, started":       {live: true, err: harness.ErrSessionUnavailable, starts: true},
		"steered, started without a reply":     {live: true, err: errors.New("no such session"), starts: true},
	} {
		t.Run(name, func(t *testing.T) {
			var f *liveFake
			var live *liveNotes
			if test.live {
				withFastLiveNotes(t)
				f = newLiveFake()
				live = liveTestLive(t, f)
			}
			runner := &turnRunner{}
			runner.script = func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
				if test.live && n == 0 {
					reply, _ := reportedTurn(task)
					f.queue <- note(1, "continue")
					<-ctx.Done()
					return reply, context.Cause(ctx)
				}
				if task.Resume {
					if test.starts {
						started(task)
					}
					return harness.Reply{}, test.err
				}
				return reportedTurn(task)
			}
			task := harness.Task{Prompt: "original task", Resume: !test.live, Usage: &harness.UsageLog{}}
			if reply, err := runLiveTurns(t.Context(), runner, task, live); err != nil || reply.Text != "done" {
				t.Fatalf("reply=%q err=%v", reply.Text, err)
			}
			wantUsage(t, task.Usage, test.want)
		})
	}
}

// The agent of the second turn does not stop in time, so what it uses is not known when the job fails.
func TestProcessUsageIsUnknownWhenAnAgentDoesNotStop(t *testing.T) {
	withFastLiveNotes(t)
	liveNoteStopGrace = 10 * time.Millisecond
	f := newLiveFake()
	release := make(chan struct{})
	defer close(release)
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		started(task)
		f.queue <- note(int64(n+1), "continue")
		<-ctx.Done()
		if n == 0 {
			_, _ = reportedTurn(task)
		} else {
			<-release
		}
		return harness.Reply{}, context.Cause(ctx)
	}}
	task := harness.Task{Prompt: "original task", Usage: &harness.UsageLog{}}
	if _, err := runLiveTurns(t.Context(), runner, task, liveTestLive(t, f)); !errors.Is(err, errLiveStopFailed) {
		t.Fatalf("err=%v", err)
	}
	wantUsage(t, task.Usage, 0)
}

func TestLiveTurnsResumeCarriesEveryNoteInTheBatchAndAcksOnceStarted(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{
		{Author: "alice", Role: "owner", At: noteTime, Body: "use the cache"},
		{Author: "bob", Role: "teammate", At: noteTime, Body: "and log it"},
	}}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{Text: "first"}, context.Cause(ctx)
		}
		started(task)
		return harness.Reply{Text: "second"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "second" {
		t.Fatalf("reply=%+v err=%v, want the resumed turn's reply", reply, err)
	}
	turns := runner.turns()
	if len(turns) != 2 || !turns[1].Resume {
		t.Fatalf("turns=%+v, want a resumed second turn", turns)
	}
	if !strings.Contains(turns[1].Prompt, "use the cache") || !strings.Contains(turns[1].Prompt, "and log it") || strings.Contains(turns[1].Prompt, "original task") {
		t.Fatalf("resumed prompt = %q, want both notes and no restated task", turns[1].Prompt)
	}
	if acks, closes := f.recorded(); strings.Join(acks, ",") != "1:true" || closes != 1 {
		t.Fatalf("acks=%v closes=%d, want the batch delivered once and live notes closed", acks, closes)
	}
}

func TestLiveTurnsRunsTheTaskWithTheNotesWhenTheSessionIsGone(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "try the cache"}}}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		switch n {
		case 0:
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		case 1:
			// The session is gone before the agent starts, so nothing was delivered yet.
			return harness.Reply{}, harness.ErrSessionUnavailable
		}
		started(task)
		return harness.Reply{Text: "fresh"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "fresh" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	turns := runner.turns()
	last := turns[len(turns)-1]
	if last.Resume || !strings.HasPrefix(last.Prompt, "original task\n\n") || !strings.Contains(last.Prompt, "try the cache") {
		t.Fatalf("fallback task = %+v, want the original task with the note", last)
	}
	if acks, _ := f.recorded(); strings.Join(acks, ",") != "1:true" {
		t.Fatalf("acks=%v, want the batch delivered once the fallback started", acks)
	}
}

// Outside the sandbox, Compose and Kubernetes run Pi through its local bridge, which must behave as Pi does.
func TestLiveTurnsThroughThePiBridge(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	native := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		switch n {
		case 0:
			// The note comes once Pi works; a note that came sooner would stop the bridge before it started Pi.
			f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "use the cache"}}}
			<-ctx.Done()
			return harness.Reply{}, ctx.Err()
		case 1:
			return harness.Reply{}, harness.ErrSessionUnavailable
		}
		started(task)
		return harness.Reply{Text: "fresh"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), a2api.Runner{Native: native}, harness.Task{Prompt: "original task", ReplyLimit: 128}, live)
	if err != nil || reply.Text != "fresh" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	turns := native.turns()
	if len(turns) != 3 || !turns[1].Resume || turns[2].Resume || !strings.Contains(turns[1].Prompt, "use the cache") || !strings.Contains(turns[2].Prompt, "use the cache") {
		t.Fatalf("turns=%+v, want the session resumed with the note, then the task started again with it", turns)
	}
	if acks, closes := f.recorded(); strings.Join(acks, ",") != "1:true" || closes != 1 {
		t.Fatalf("acks=%v closes=%d", acks, closes)
	}
}

// A Worker asks for live notes only when one of its agents can resume.
func TestLiveNotesAreOfferedByAgentsThatResume(t *testing.T) {
	for adapter, want := range map[string]bool{"pi": true, "a2a-pi": true, "claude": true, "codex": true, "opencode": true, "gemini": false} {
		client := &remoteWorkerClient{harnessRuns: newHarnessRuns(map[string]nativeHarness{"agent": {executable: "/bin/sh", adapter: adapter}})}
		if got := client.offersLiveNotes(); got != want {
			t.Errorf("%s offers live notes = %v, want %v", adapter, got, want)
		}
	}
}

func TestLiveTurnsGivesOneMoreTurnToABatchThatRacesTheFinish(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	batch := restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "one more thing"}}}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			// A take lands after the turn finished and before live notes close.
			live.mu.Lock()
			live.pending = &batch
			live.mu.Unlock()
			return harness.Reply{Text: "first"}, nil
		}
		started(task)
		return harness.Reply{Text: "second"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "second" || len(runner.turns()) != 2 {
		t.Fatalf("reply=%+v err=%v turns=%d, want one more turn for the racing batch", reply, err, len(runner.turns()))
	}
	if acks, closes := f.recorded(); strings.Join(acks, ",") != "1:true" || closes != 1 {
		t.Fatalf("acks=%v closes=%d", acks, closes)
	}
}

func TestLiveTurnsCancelWinsOverAPendingBatch(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "too late"}}}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		<-f.taken
		cancel(errStopRequested)
		<-ctx.Done()
		return harness.Reply{}, ctx.Err()
	}}
	_, err := runLiveTurns(ctx, runner, harness.Task{Prompt: "original task"}, live)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want the cancellation", err)
	}
	if n := len(runner.turns()); n != 1 {
		t.Fatalf("agent turns=%d, want no new agent after the cancel", n)
	}
	if acks, closes := f.recorded(); strings.Join(acks, ",") != "1:false" || closes != 1 {
		t.Fatalf("acks=%v closes=%d, want the undelivered batch returned to the next run", acks, closes)
	}
}

func TestLiveTurnsStartsNoSecondAgentWhenTheStopFails(t *testing.T) {
	withFastLiveNotes(t)
	liveNoteStopGrace = 10 * time.Millisecond
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "stop please"}}}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		// The agent ignores the stop until the test lets it go.
		<-release
		return harness.Reply{}, nil
	}}
	_, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if !errors.Is(err, errLiveStopFailed) {
		t.Fatalf("err=%v, want the failed stop", err)
	}
	if n := len(runner.turns()); n != 1 {
		t.Fatalf("agent turns=%d, want no second agent beside the stuck one", n)
	}
	if acks, _ := f.recorded(); strings.Join(acks, ",") != "1:false" {
		t.Fatalf("acks=%v, want the batch returned to the next run", acks)
	}
}

func TestLiveTurnsTheJobTimeLimitCoversEveryTurn(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "keep going"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		<-ctx.Done()
		return harness.Reply{}, ctx.Err()
	}}
	_, err := runLiveTurns(ctx, runner, harness.Task{Prompt: "original task"}, live)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want the job's time limit", err)
	}
	if n := len(runner.turns()); n != 2 {
		t.Fatalf("agent turns=%d, want the time limit to end the second turn and no third", n)
	}
}

func TestLiveTurnsKeepsTheTurnWhenAnAckIsLost(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	f.ackStatus = http.StatusInternalServerError
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "lost ack"}}}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		started(task)
		return harness.Reply{Text: "done"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "done" {
		t.Fatalf("reply=%+v err=%v, want the agent's turn to finish despite the lost ack", reply, err)
	}
	if acks, _ := f.recorded(); strings.Join(acks, ",") != strings.Join([]string{"1:true", "1:true", "1:true"}, ",") {
		t.Fatalf("acks=%v, want every try of the one acknowledgement and no interruption", acks)
	}
}

func TestLiveTurnsWithoutLiveNotesIsOneRunAsBefore(t *testing.T) {
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		return harness.Reply{Text: "only"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, nil)
	if err != nil || reply.Text != "only" || len(runner.turns()) != 1 {
		t.Fatalf("reply=%+v err=%v turns=%d", reply, err, len(runner.turns()))
	}
}

// A resumed process that starts and produces no reply, with no session to resume, is run once more
// with the original task and the notes. Its own failure is the turn's failure.
func TestLiveTurnsRetriesAResumeThatStartedAndSaidNothing(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "keep going"}}}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		switch n {
		case 0:
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		case 1:
			// The resumed process started, then failed before the agent did anything.
			started(task)
			return harness.Reply{}, errors.New("Claude Code did not complete successfully")
		}
		started(task)
		return harness.Reply{Text: "fresh"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "fresh" {
		t.Fatalf("reply=%+v err=%v, want the fallback run to finish the job", reply, err)
	}
	turns := runner.turns()
	if len(turns) != 3 || turns[2].Resume || !strings.HasPrefix(turns[2].Prompt, "original task\n\n") || !strings.Contains(turns[2].Prompt, "keep going") {
		t.Fatalf("turns=%+v, want a third run with the original task and the note", turns)
	}
}

func TestLiveTurnsFailsWhenTheFallbackAlsoFails(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "keep going"}}}
	failure := errors.New("agent failed")
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		started(task)
		return harness.Reply{}, failure
	}}
	if _, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live); !errors.Is(err, failure) {
		t.Fatalf("err=%v, want the fallback's failure", err)
	}
	if n := len(runner.turns()); n != 3 {
		t.Fatalf("turns=%d, want the first turn, the resume and one fallback only", n)
	}
}

// A slow Controller must not hold the agent's start: the acknowledgement finishes before the channel closes.
func TestLiveAckDoesNotBlockTheAgentStart(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	f.ackDelay = 300 * time.Millisecond
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "slow"}}}
	var startCost time.Duration
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		began := time.Now()
		started(task)
		startCost = time.Since(began)
		return harness.Reply{Text: "done"}, nil
	}}
	if _, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live); err != nil {
		t.Fatal(err)
	}
	if startCost > 100*time.Millisecond {
		t.Fatalf("the agent's start waited %v for the Controller", startCost)
	}
	if acks, _ := f.recorded(); strings.Join(acks, ",") != "1:true" {
		t.Fatalf("acks=%v, want the acknowledgement complete before the channel closed", acks)
	}
}

func TestLiveCloseIsRetriedAndGivesUpHonestly(t *testing.T) {
	withFastLiveNotes(t)
	retry := liveRetryDelay
	liveRetryDelay = time.Millisecond
	t.Cleanup(func() { liveRetryDelay = retry })

	f := newLiveFake()
	f.closeFailures = 2
	liveTestLive(t, f).closeAttempt()
	if _, closes := f.recorded(); closes != 1 {
		t.Fatalf("closes=%d, want the third try to succeed", closes)
	}

	g := newLiveFake()
	g.closeFailures = 10
	liveTestLive(t, g).closeAttempt()
	if _, closes := g.recorded(); closes != 0 {
		t.Fatalf("closes=%d, want no success after every try failed", closes)
	}
}

// The Controller stops handing out batches after the limit, so the Worker interrupts exactly that many times.
func TestLiveTurnsInterruptionLimitEndsInOneFinalTurn(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	for batch := int64(1); batch <= restjobs.MaxLiveSteerBatches; batch++ {
		f.queue <- restjobs.LiveNoteBatch{Batch: batch, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: fmt.Sprintf("note %d", batch)}}}
	}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n < restjobs.MaxLiveSteerBatches {
			// Each interrupted turn started its process with the batch, as an adapter reports.
			started(task)
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		started(task)
		return harness.Reply{Text: "last"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "last" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	if n := len(runner.turns()); n != restjobs.MaxLiveSteerBatches+1 {
		t.Fatalf("turns=%d, want one turn per batch and one final turn", n)
	}
	if acks, _ := f.recorded(); len(acks) != restjobs.MaxLiveSteerBatches {
		t.Fatalf("acks=%v, want one acknowledgement per interruption", acks)
	}
}

// A lost acknowledgement must not deliver the batch twice. The Controller still holds the batch as
// sending, so a later take returns it again: the Worker acknowledges it again and does not interrupt.
func TestLiveTurnsLostAckDoesNotInterruptTheAgentWithTheSameBatchTwice(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	f.ackFailures = liveAckAttempts
	live := liveTestLive(t, f)
	batch := restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "once only"}}}
	f.queue <- batch
	f.queue <- batch
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		started(task)
		// Wait until the Controller has served the duplicate take, while this turn runs.
		for served := 0; served < 3; served++ {
			<-f.taken
		}
		return harness.Reply{Text: "second"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "second" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	if n := len(runner.turns()); n != 2 {
		t.Fatalf("agent turns=%d, want the duplicate batch to leave the agent alone", n)
	}
	acks, _ := f.recorded()
	for _, ack := range acks {
		if ack != "1:true" {
			t.Fatalf("acks=%v, want only acknowledgements of the delivered batch", acks)
		}
	}
	if len(acks) < 2 {
		t.Fatalf("acks=%v, want the lost acknowledgement sent again after the duplicate take", acks)
	}
}

// The final take at the end of a turn returns a batch the agent already has: it is only acknowledged.
func TestLiveFinishAcknowledgesADeliveredBatchWithoutAnotherTurn(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	f.ackFailures = liveAckAttempts
	live := liveTestLive(t, f)
	batch := restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "already here"}}}
	f.queue <- batch
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		if n == 0 {
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		}
		started(task)
		// Queue the same batch again: the Controller still holds it as sending.
		f.queue <- batch
		return harness.Reply{Text: "second"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task"}, live)
	if err != nil || reply.Text != "second" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	if n := len(runner.turns()); n != 2 {
		t.Fatalf("agent turns=%d, want no third turn for a batch the agent has", n)
	}
	if acks, _ := f.recorded(); acks[len(acks)-1] != "1:true" {
		t.Fatalf("acks=%v, want the batch acknowledged after the turn", acks)
	}
}

// A fallback run after the session is gone carries every note the attempt delivered, not only the newest batch.
func TestLiveTurnsFallbackCarriesEveryNoteOfTheAttempt(t *testing.T) {
	withFastLiveNotes(t)
	f := newLiveFake()
	live := liveTestLive(t, f)
	f.queue <- restjobs.LiveNoteBatch{Batch: 1, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: "first note"}}}
	f.queue <- restjobs.LiveNoteBatch{Batch: 2, Notes: []restjobs.PromptComment{{Author: "bob", Role: "teammate", At: noteTime, Body: "second note"}}}
	runner := &turnRunner{script: func(ctx context.Context, n int, task harness.Task) (harness.Reply, error) {
		switch n {
		case 0, 1:
			started(task)
			<-ctx.Done()
			return harness.Reply{}, context.Cause(ctx)
		case 2:
			return harness.Reply{}, harness.ErrSessionUnavailable
		}
		started(task)
		return harness.Reply{Text: "fresh"}, nil
	}}
	reply, err := runLiveTurns(context.Background(), runner, harness.Task{Prompt: "original task", FreshHistory: ticketHistory("original task", strings.Repeat("history\n", 140000))}, live)
	if err != nil || reply.Text != "fresh" {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	for _, turn := range runner.turns()[1:3] {
		if strings.Contains(turn.Prompt, "history\n") {
			t.Error("a resumed turn got the ticket history again")
		}
	}
	last := runner.turns()[3]
	if !strings.Contains(last.Prompt, "history\n") || len(last.Prompt) > sandbox.MaxPromptBytes {
		t.Errorf("a fresh session needs the ticket history within the prompt limit, got %d bytes", len(last.Prompt))
	}
	for _, want := range []string{"original task\n\n", "first note", "second note"} {
		if !strings.Contains(last.Prompt, want) {
			t.Fatalf("fallback prompt = %q, want %q", last.Prompt, want)
		}
	}
	if strings.Index(last.Prompt, "first note") > strings.Index(last.Prompt, "second note") {
		t.Fatalf("fallback prompt = %q, want the notes in order", last.Prompt)
	}
}
