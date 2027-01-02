package runtime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

// containerView is what a fake container sees of its own start: its prompt, whether it resumes, its checks,
// the first container's note in the worktree, the agent state the container before it kept, and the project's notes.
type containerView struct {
	prompt string
	fresh  string
	resume bool
	checks []sandbox.CheckSpec
	note   string
	state  string
	notes  string
}

// liveSandbox is one sandboxed attempt whose containers the test scripts. It records the order in which
// containers, networks, and grants start and go, and fails the test when a container starts while anything of
// an earlier turn is still there.
type liveSandbox struct {
	t        *testing.T
	backend  *fakeSandboxBackend
	grants   *fakeGrants
	live     *liveNotes
	turns    *sandboxTurns
	task     harness.Task
	stop     context.CancelCauseFunc
	attempt  context.Context
	executor *sandboxExecutor
	mu       sync.Mutex
	views    []containerView
	events   []string
}

// newLiveSandbox prepares one attempt of the task whose containers run script. The test may change the
// sandbox before it calls run.
func newLiveSandbox(t *testing.T, f *liveFake, script func(s *liveSandbox, ctx context.Context, n int, resultDir string) error) *liveSandbox {
	t.Helper()
	withFastLiveNotes(t)
	s := &liveSandbox{t: t}
	s.executor, s.backend, s.grants = newTestSandboxExecutor(t, func(ctx context.Context, _ sandbox.Job, workDir, resultDir string) error {
		data, err := os.ReadFile(filepath.Join(workDir, sandbox.JobFile))
		if err != nil {
			return err
		}
		spec, err := sandbox.DecodeJobSpec(data)
		if err != nil {
			return err
		}
		state, _ := os.ReadFile(filepath.Join(workDir, sandbox.JobStateDir, "session.jsonl"))
		note, _ := os.ReadFile(filepath.Join(workDir, "note.txt"))
		notes, _ := os.ReadFile(filepath.Join(workDir, sandbox.JobNotesDir, "index.md"))
		s.mu.Lock()
		n := len(s.views)
		s.views = append(s.views, containerView{prompt: spec.Prompt, fresh: spec.FreshHistory, resume: spec.Resume, checks: spec.Checks, note: string(note), state: string(state), notes: string(notes)})
		s.mu.Unlock()
		return script(s, ctx, n, resultDir)
	})
	s.backend.record, s.grants.record = s.record, s.record
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	s.attempt, s.stop = context.WithCancelCause(context.Background())
	t.Cleanup(func() { s.stop(nil) })
	s.turns = &sandboxTurns{agent: testAgent(s.executor), jobID: sandboxTestJob, generation: 1, outputDir: outputDir}
	s.live = liveTestLive(t, f)
	s.task = harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "original task", ReplyLimit: 1024}
	return s
}

func (s *liveSandbox) run() (string, error) {
	s.turns.attempt = s.attempt
	s.turns.agent.keep = &keepOnStop{parent: context.Background(), attempt: s.attempt, confirmLease: func() error { return nil }}
	reply, err := runLiveTurns(s.attempt, s.turns, s.task, s.live)
	return reply.Text, err
}

// record notes an event. When a container starts, only its own network and grant may be there.
func (s *liveSandbox) record(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event == "container start" {
		count := map[string]int{}
		for _, earlier := range s.events {
			count[earlier]++
		}
		if count["container start"] != count["container gone"] || count["network created"] != count["network gone"]+1 || count["grant issued"] != count["grant revoked"]+1 {
			s.t.Errorf("a container starts beside an earlier turn's container, network, or grant: %v", s.events)
		}
	}
	s.events = append(s.events, event)
}

// containers returns what each container saw, in order.
func (s *liveSandbox) containers(want int) []containerView {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.views) != want {
		s.t.Fatalf("containers = %d, want %d", len(s.views), want)
	}
	return slices.Clone(s.views)
}

// kept returns the note and the agent state that the attempt keeps on the Worker.
func (s *liveSandbox) kept() (note, state string) {
	n, _ := os.ReadFile(filepath.Join(s.task.WorkDir, "note.txt"))
	st, _ := os.ReadFile(filepath.Join(s.task.StateDir, sandboxStateDir, "session.jsonl"))
	return string(n), string(st)
}

func (s *liveSandbox) wantAcks(f *liveFake, want ...string) {
	s.t.Helper()
	if acks, _ := f.recorded(); !slices.Equal(acks, want) {
		s.t.Errorf("acks = %v, want %v", acks, want)
	}
}

func wantPrompt(t *testing.T, prompt string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(prompt, part) {
			t.Errorf("prompt = %q, want %q in it", prompt, part)
		}
	}
}

// note is a steer batch with one note, for the fake Controller to hand out.
func note(batch int64, body string) restjobs.LiveNoteBatch {
	return restjobs.LiveNoteBatch{Batch: batch, Notes: []restjobs.PromptComment{{Author: "alice", Role: "owner", At: noteTime, Body: body}}}
}

// pausedResult is what a container returns when a stop or an interrupt ends it, with the worktree change
// and state it keeps.
func pausedResult(t *testing.T, resultDir, body, state string) error {
	return stopped(map[string]string{"note.txt": body}, map[string]string{"session.jsonl": state}).write(t, resultDir)
}

func TestSandboxSilentTurn(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "continue")
			<-ctx.Done()
			r := stopped(nil, nil)
			r.status.Usage = &harness.Usage{Input: new(int64(5))}
			return r.write(t, resultDir)
		}
		return succeeded("done").write(t, resultDir)
	})
	s.task.Usage = &harness.UsageLog{}
	if reply, err := s.run(); err != nil || reply != "done" || s.task.Usage.Report() != nil {
		t.Fatalf("reply=%q err=%v usage=%+v", reply, err, s.task.Usage.Report())
	}
}

// interruptedStart is a backend whose first container is interrupted before it starts: while its network is made, or
// while Docker starts it.
type interruptedStart struct {
	sandboxBackend
	interrupt         func(ctx context.Context) error
	network           bool
	networks, started int
}

func (b *interruptedStart) attemptNetwork(ctx context.Context, jobID string, generation int64) (string, func() error, error) {
	if b.networks++; b.network && b.networks == 1 {
		return "", nil, b.interrupt(ctx)
	}
	return b.sandboxBackend.attemptNetwork(ctx, jobID, generation)
}

func (b *interruptedStart) Start(ctx context.Context, job sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	if b.started++; !b.network && b.started == 1 {
		return nil, b.interrupt(ctx)
	}
	return b.sandboxBackend.Start(ctx, job, snapshot)
}

func TestSandboxRestartCountsOnlyWhatIsKnown(t *testing.T) {
	for name, want := range map[string]int64{"container lost": 0, "stopped while starting": 0, "never started": 5} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFake()
			interrupt := func(ctx context.Context) error {
				f.queue <- note(1, "continue")
				<-ctx.Done()
				return errors.New("interrupted")
			}
			s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
				if name == "container lost" && n == 0 {
					return interrupt(ctx)
				}
				r := succeeded("done")
				r.status.Usage = &harness.Usage{Input: new(int64(5))}
				return r.write(t, resultDir)
			})
			if name != "container lost" {
				s.backend.record, s.grants.record = nil, nil
				s.executor.backend = &interruptedStart{sandboxBackend: s.backend, interrupt: interrupt, network: name == "never started"}
			}
			s.task.Usage = &harness.UsageLog{}
			if reply, err := s.run(); err != nil || reply != "done" || !s.live.workLost() {
				t.Fatalf("reply=%q err=%v restarted=%v", reply, err, s.live.workLost())
			}
			wantUsage(t, s.task.Usage, want)
		})
	}
}

func TestSandboxInterruptKeepsWorkAndResumesWithTheNote(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "use the new schema")
			<-ctx.Done()
			return pausedResult(t, resultDir, "first draft", "turn one")
		}
		return succeeded("done").write(t, resultDir)
	})
	s.task.FreshHistory = ticketHistory(s.task.Prompt, strings.Repeat("history\n", 140000))
	s.task.NotesDir = t.TempDir()
	mustWrite(t, filepath.Join(s.task.NotesDir, "index.md"), "the notes", 0o400)
	if reply, err := s.run(); err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
	first, second := s.containers(2)[0], s.containers(2)[1]
	if !strings.Contains(first.prompt, "history\n") || strings.Contains(second.prompt, "history\n") {
		t.Error("only first turn should receive ticket history")
	}
	if !strings.Contains(second.fresh, "history\n") {
		t.Error("the resumed turn has no ticket history for a session that is gone")
	}
	if !second.resume || second.note != "first draft" || second.state != "turn one" || second.notes != "the notes" {
		t.Fatalf("second container = %+v; want the first container's worktree, state and notes kept", second)
	}
	wantPrompt(t, second.prompt, "original task", "use the new schema</comment>", sandboxPausedSentence)
	s.wantAcks(f, "1:true")
	s.grants.allRevoked(t)
	turn := []string{"network created", "grant issued", "container start", "container gone", "grant revoked", "network gone"}
	if want := slices.Concat(turn, turn); !slices.Equal(s.events, want) {
		t.Fatalf("events = %v, want everything of the first turn gone before the second: %v", s.events, want)
	}
}

// Notes that cannot be read do not cost the run.
func TestSandboxGoesOnWithoutNotesItCannotRead(t *testing.T) {
	s := newLiveSandbox(t, newLiveFake(), func(_ *liveSandbox, _ context.Context, _ int, resultDir string) error {
		return succeeded("done").write(t, resultDir)
	})
	s.task.NotesDir = filepath.Join(t.TempDir(), "gone")
	if reply, err := s.run(); err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
}

// refuseStart is a backend whose second container does not start, as when Docker refuses it.
type refuseStart struct {
	sandboxBackend
	starts int
}

func (r *refuseStart) Start(ctx context.Context, job sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	if r.starts++; r.starts == 2 {
		return nil, errors.New("container did not start")
	}
	return r.sandboxBackend.Start(ctx, job, snapshot)
}

func TestSandboxContainerThatDoesNotStartGivesTheBatchBack(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		f.queue <- note(1, "use the new schema")
		<-ctx.Done()
		return pausedResult(t, resultDir, "first draft", "turn one")
	})
	s.executor.backend = &refuseStart{sandboxBackend: s.backend}
	if _, err := s.run(); err == nil {
		t.Fatal("the attempt succeeded without its second container")
	}
	s.containers(1)
	s.wantAcks(f, "1:false")
	s.grants.allRevoked(t)
}

// A hand-back may take longer than an agent on the Worker's host gets to stop.
func TestSandboxInterruptWaitsForASlowHandBack(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "use the new schema")
			<-ctx.Done()
			time.Sleep(200 * time.Millisecond)
			return pausedResult(t, resultDir, "first draft", "turn one")
		}
		return succeeded("done").write(t, resultDir)
	})
	liveNoteStopGrace = time.Millisecond
	if reply, err := s.run(); err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
	s.containers(2)
}

func TestSandboxStopDuringTheHandBackOfAnInterruptWins(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(s *liveSandbox, ctx context.Context, _ int, resultDir string) error {
		f.queue <- note(1, "use the new schema")
		<-ctx.Done()
		s.stop(errStopRequested)
		return pausedResult(t, resultDir, "first draft", "turn one")
	})
	if _, err := s.run(); !errors.Is(err, context.Canceled) || errors.Is(err, sandbox.ErrWorkLost) {
		t.Fatalf("err = %v, want a stop that kept its work", err)
	}
	s.containers(1)
	if note, state := s.kept(); note != "first draft" || state != "turn one" {
		t.Fatalf("kept note=%q state=%q, want the stopped container's work", note, state)
	}
	s.wantAcks(f, "1:false")
	s.grants.allRevoked(t)
}

func TestSandboxTimeLimitDuringAnInterruptWins(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(s *liveSandbox, ctx context.Context, _ int, resultDir string) error {
		f.queue <- note(1, "use the new schema")
		<-ctx.Done()
		<-s.attempt.Done()
		return pausedResult(t, resultDir, "too late", "too late")
	})
	attempt, cancel := context.WithTimeout(s.attempt, time.Second)
	defer cancel()
	s.attempt = attempt
	if _, err := s.run(); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, sandbox.ErrWorkLost) {
		t.Fatalf("err = %v, want the time limit", err)
	}
	s.containers(1)
	if note, state := s.kept(); note != "too late" || state != "too late" {
		t.Fatalf("kept note=%q state=%q after the time limit", note, state)
	}
	// Given back, so it was taken: the limit did hit during the interrupt.
	s.wantAcks(f, "1:false")
	s.grants.allRevoked(t)
}

// The second interrupt loses its container's work, so the agent starts again from what the first one kept.
func TestSandboxLostWorkStartsAgainWithEveryNote(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		switch n {
		case 0:
			f.queue <- note(1, "use the new schema")
			<-ctx.Done()
			return pausedResult(t, resultDir, "first draft", "turn one")
		case 1:
			f.queue <- note(2, "keep the old names")
			<-ctx.Done()
			return errors.New("container exited with status 143")
		}
		f.queue <- note(3, "for the next run")
		time.Sleep(50 * time.Millisecond) // many poll intervals
		return succeeded("done").write(t, resultDir)
	})
	s.task.FreshHistory = ticketHistory(s.task.Prompt, strings.Repeat("history\n", 140000))
	if reply, err := s.run(); err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
	last := s.containers(3)[2]
	if last.resume || last.note != "first draft" {
		t.Fatalf("restarted container = %+v, want a new session on the kept worktree", last)
	}
	wantPrompt(t, last.prompt, "original task", "use the new schema", "keep the old names", "history\n")
	if strings.Contains(last.prompt, sandboxPausedSentence) {
		t.Errorf("prompt = %q says the work so far is there", last.prompt)
	}
	if !s.live.workLost() {
		t.Error("the lost work is not recorded")
	}
	if len(f.queue) != 1 {
		t.Error("a note was taken after the work was lost")
	}
	s.wantAcks(f, "1:true", "2:true")
	s.grants.allRevoked(t)
}

// A container that cannot be removed may still run, so no other one starts beside it.
func TestSandboxInterruptFailsWhenTheContainerCannotBeRemoved(t *testing.T) {
	for name, handsBack := range map[string]bool{"work handed back": true, "work lost": false} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFake()
			s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, _ int, resultDir string) error {
				f.queue <- note(1, "use the new schema")
				<-ctx.Done()
				if !handsBack {
					return errors.New("container exited with status 143")
				}
				return pausedResult(t, resultDir, "first draft", "turn one")
			})
			s.backend.cleanupErr = errors.New("docker rm failed")
			if _, err := s.run(); !errors.Is(err, sandbox.ErrNotRemoved) {
				t.Fatalf("err = %v, want the container that was not removed", err)
			}
			s.containers(1)
			s.wantAcks(f, "1:false")
			s.grants.allRevoked(t)
		})
	}
}

func TestSandboxStopEndsARestartAfterLostWork(t *testing.T) {
	f := newLiveFake()
	s := newLiveSandbox(t, f, func(s *liveSandbox, ctx context.Context, n int, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "use the new schema")
			<-ctx.Done()
			return errors.New("container exited with status 143")
		}
		s.stop(errStopRequested)
		<-ctx.Done()
		return pausedResult(t, resultDir, "second try", "restarted")
	})
	if _, err := s.run(); !errors.Is(err, context.Canceled) || errors.Is(err, sandbox.ErrWorkLost) {
		t.Fatalf("err = %v, want a stop that kept its work", err)
	}
	s.containers(2)
	if note, state := s.kept(); note != "second try" || state != "restarted" {
		t.Fatalf("kept note=%q state=%q, want the restarted container's work", note, state)
	}
	s.grants.allRevoked(t)
}

// The ticket says when work was lost, whether the attempt went on after the note or a person stopped it.
func TestTicketSaysWhenAnInterruptLostWork(t *testing.T) {
	for name, tc := range map[string]struct {
		stop       bool
		status     restjobs.Status
		want, miss string
	}{
		"the run goes on":        {status: restjobs.StatusSucceeded, want: restjobs.LimitationNotePausedWorkNotKept, miss: restjobs.LimitationStoppedWorkNotKept},
		"a person then stops it": {stop: true, status: restjobs.StatusCanceled, want: restjobs.LimitationStoppedWorkNotKept, miss: restjobs.LimitationNotePausedWorkNotKept},
	} {
		t.Run(name, func(t *testing.T) {
			withFastLiveNotes(t)
			ticket := newStopTicket(t)
			ticket.live = newLiveFake()
			var containers atomic.Int32
			finished, err := ticket.run(context.Background(), func(ctx context.Context, _ sandbox.Job, _, resultDir string) error {
				if containers.Add(1) > 1 {
					done := succeeded("done")
					done.files = map[string]string{"note.txt": "second try"}
					return done.write(t, resultDir)
				}
				ticket.live.queue <- note(1, "use the new schema")
				<-ctx.Done()
				if tc.stop {
					ticket.asked.Store(true)
					time.Sleep(300 * time.Millisecond) // many heartbeats
				}
				return errors.New("container exited with status 143")
			})
			if err != nil || finished == nil || finished.Status != tc.status {
				t.Fatalf("finished %+v, %v; want %s", finished, err, tc.status)
			}
			if got := finished.Evidence.Limitations; !containsLimitation(got, tc.want) || containsLimitation(got, tc.miss) {
				t.Errorf("limitations = %v, want %q only", got, tc.want)
			}
		})
	}
}

func TestSandboxInterruptDuringChecksRunsThemAgain(t *testing.T) {
	plan := []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"make", "test"}, TimeoutSeconds: 60}}
	files, state := map[string]string{"note.txt": "first draft"}, map[string]string{"session.jsonl": "turn one"}
	finished := succeeded("first reply")
	finished.files, finished.state = files, state
	finished.checks = []sandbox.CheckResult{{Name: "check-01", Outcome: sandbox.CheckPassed}}
	for name, first := range map[string]sandboxResult{
		"checks cut short":     stopped(files, state),
		"checks just finished": finished,
	} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFake()
			last := succeeded("done")
			last.checks = []sandbox.CheckResult{{Name: "check-01", Outcome: sandbox.CheckFailed}}
			s := newLiveSandbox(t, f, func(s *liveSandbox, ctx context.Context, n int, resultDir string) error {
				if n == 0 {
					f.queue <- note(1, "use the new schema")
					<-ctx.Done()
					return first.write(t, resultDir)
				}
				if s.turns.checkResults != nil {
					t.Errorf("the interrupted turn's checks are kept: %+v", s.turns.checkResults)
				}
				return last.write(t, resultDir)
			})
			s.turns.checks = plan
			if reply, err := s.run(); err != nil || reply != "done" {
				t.Fatalf("reply=%q err=%v, want done", reply, err)
			}
			for i, view := range s.containers(2) {
				if !reflect.DeepEqual(view.checks, plan) {
					t.Errorf("container %d checks = %+v, want the attempt's plan", i, view.checks)
				}
			}
			if note, _ := s.kept(); note != "first draft" {
				t.Errorf("kept note = %q", note)
			}
			if got := s.turns.checkResults; len(got) != 1 || got[0].Outcome != sandbox.CheckFailed {
				t.Errorf("check results = %+v, want the last turn's", got)
			}
		})
	}
}

// The Controller hands out at most MaxLiveSteerBatches batches in a job, as the fake does here.
func TestSandboxThreeBatchesThenNoMore(t *testing.T) {
	bodies := []string{"note one", "note two", "note three", "note four"}
	f := newLiveFake()
	f.batchLimit = restjobs.MaxLiveSteerBatches
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		f.queue <- note(int64(n+1), bodies[n])
		if n < restjobs.MaxLiveSteerBatches {
			<-ctx.Done()
			return pausedResult(t, resultDir, bodies[n], bodies[n])
		}
		time.Sleep(50 * time.Millisecond) // many poll intervals
		return succeeded("done").write(t, resultDir)
	})
	if reply, err := s.run(); err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
	for i, view := range s.containers(restjobs.MaxLiveSteerBatches + 1) {
		wantPrompt(t, view.prompt, append([]string{"original task"}, bodies[:i]...)...)
		if strings.Contains(view.prompt, bodies[i]) {
			t.Errorf("container %d has a note that came later: %q", i, view.prompt)
		}
	}
	s.wantAcks(f, "1:true", "2:true", "3:true")
	s.grants.allRevoked(t)
}

func TestSandboxLostAckNeitherDeliversNorInterruptsTwice(t *testing.T) {
	f := newLiveFake()
	f.ackFailures = liveAckAttempts
	s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "once only")
			<-ctx.Done()
			// The Controller lost the acknowledgement, so it hands the batch out again.
			f.queue <- note(1, "once only")
			return pausedResult(t, resultDir, "first draft", "turn one")
		}
		for len(f.queue) > 0 && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		select {
		case <-ctx.Done():
			return pausedResult(t, resultDir, "interrupted twice", "turn two")
		case <-time.After(100 * time.Millisecond):
		}
		return succeeded("done").write(t, resultDir)
	})
	if reply, err := s.run(); err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
	second := s.containers(2)[1]
	if n := strings.Count(second.prompt, "once only"); n != 1 {
		t.Errorf("the note is in the prompt %d times", n)
	}
	// Every try of the lost one, and one for the batch that came again.
	s.wantAcks(f, slices.Repeat([]string{"1:true"}, liveAckAttempts+1)...)
}

// All turns of an attempt share one budget.
func TestSandboxTurnsShareTheAttemptsBudget(t *testing.T) {
	const requests, bytes = 50, 1 << 20
	for name, tc := range map[string]struct {
		left       []gateway.Budget
		gatewayOwn bool // the configured budget is the gateway's default
		lost       bool // the first turn's work is lost
		want       gateway.Budget
	}{
		"the remainder":             {left: []gateway.Budget{{Requests: 7, Bytes: 900}}, want: gateway.Budget{Requests: 7, Bytes: 900}},
		"of the gateway's default":  {left: []gateway.Budget{{Requests: 1999, Bytes: 5000}}, gatewayOwn: true, want: gateway.Budget{Requests: 1999, Bytes: 5000}},
		"after lost work":           {left: []gateway.Budget{{Requests: 7, Bytes: 900}}, lost: true, want: gateway.Budget{Requests: 7, Bytes: 900}},
		"used up":                   {left: []gateway.Budget{{}}, want: gateway.Budget{Requests: 1, Bytes: 1}},
		"requests used up":          {left: []gateway.Budget{{Bytes: 900}}, want: gateway.Budget{Requests: 1, Bytes: 1}},
		"bytes used up":             {left: []gateway.Budget{{Requests: 7}}, want: gateway.Budget{Requests: 1, Bytes: 1}},
		"not told by the gateway":   {want: gateway.Budget{Requests: requests, Bytes: bytes}},
		"not told, gateway default": {gatewayOwn: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLiveFake()
			s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
				if n > 0 {
					return succeeded("done").write(t, resultDir)
				}
				f.queue <- note(1, "use the new schema")
				<-ctx.Done()
				if tc.lost {
					return errors.New("container exited with status 143")
				}
				return pausedResult(t, resultDir, "first draft", "turn one")
			})
			first := gateway.Budget{Requests: requests, Bytes: bytes}
			if tc.gatewayOwn {
				first = gateway.Budget{}
			}
			s.executor.maxRequests, s.executor.maxBytes = first.Requests, first.Bytes
			s.grants.left = tc.left
			if _, err := s.run(); err != nil {
				t.Fatal(err)
			}
			var asked []gateway.Budget
			for _, grant := range s.grants.issued {
				asked = append(asked, gateway.Budget{Requests: grant.MaxRequests, Bytes: grant.MaxRequestBytes})
			}
			if want := []gateway.Budget{first, tc.want}; !slices.Equal(asked, want) {
				t.Fatalf("grants asked for %+v, want %+v", asked, want)
			}
		})
	}
}

// An older gateway does not say what was left. The Worker logs that once, and only when it matters.
func TestSandboxLogsAGatewayThatDoesNotTellTheBudgetOnce(t *testing.T) {
	for name, tc := range map[string]struct{ batches, lines int }{"no notes": {0, 0}, "two notes": {2, 1}} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			log.SetOutput(&logs)
			defer log.SetOutput(os.Stderr)
			f := newLiveFake()
			s := newLiveSandbox(t, f, func(_ *liveSandbox, ctx context.Context, n int, resultDir string) error {
				if n < tc.batches {
					f.queue <- note(int64(n+1), "go on")
					<-ctx.Done()
					return pausedResult(t, resultDir, "draft", "turn")
				}
				return succeeded("done").write(t, resultDir)
			})
			if _, err := s.run(); err != nil {
				t.Fatal(err)
			}
			s.containers(tc.batches + 1)
			if n := strings.Count(logs.String(), "did not say what was left"); n != tc.lines {
				t.Fatalf("the budget line was logged %d times, want %d:\n%s", n, tc.lines, logs.String())
			}
		})
	}
}
