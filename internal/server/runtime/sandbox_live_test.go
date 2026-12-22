package runtime

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

// containerView is what a fake container sees of its own start: its prompt, whether it resumes, whether
// the worktree holds the first container's note, and the agent state the first container kept.
type containerView struct {
	prompt string
	resume bool
	note   bool
	state  string
}

// liveSandbox is one sandboxed attempt whose containers the test scripts. Each container starts with a
// view of its inputs and returns through script, which writes the container's result.
type liveSandbox struct {
	t        *testing.T
	backend  *fakeSandboxBackend
	grants   *fakeGrants
	live     *liveNotes
	turns    *sandboxTurns
	task     harness.Task
	cancel   context.CancelCauseFunc
	attempt  context.Context
	views    []containerView
	mu       sync.Mutex
	executor *sandboxExecutor
}

// runLiveSandbox runs one attempt of the task through a sandbox whose containers run script. wrap, when
// set, changes the backend's start, as a Docker host that fails to start a container would.
func runLiveSandbox(t *testing.T, f *liveFake, script func(ctx context.Context, n int, view containerView, resultDir string) error, wrap func(sandboxBackend) sandboxBackend) (*liveSandbox, string, error) {
	t.Helper()
	withFastLiveNotes(t)
	s := &liveSandbox{t: t}
	harnessFunc := func(ctx context.Context, job sandbox.Job, workDir, resultDir string) error {
		s.mu.Lock()
		n := len(s.views)
		s.mu.Unlock()
		data, err := os.ReadFile(filepath.Join(workDir, sandbox.JobFile))
		if err != nil {
			return err
		}
		spec, err := sandbox.DecodeJobSpec(data)
		if err != nil {
			return err
		}
		state, _ := os.ReadFile(filepath.Join(workDir, sandbox.JobStateDir, "session.jsonl"))
		_, noteErr := os.Stat(filepath.Join(workDir, "note.txt"))
		view := containerView{prompt: spec.Prompt, resume: spec.Resume, note: noteErr == nil, state: string(state)}
		s.mu.Lock()
		s.views = append(s.views, view)
		s.mu.Unlock()
		return script(ctx, n, view, resultDir)
	}
	executor, backend, grants := newTestSandboxExecutor(t, harnessFunc)
	s.executor, s.backend, s.grants = executor, backend, grants
	if wrap != nil {
		executor.backend = wrap(backend)
	}
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	attempt, cancel := context.WithCancelCause(context.Background())
	s.attempt, s.cancel = attempt, cancel
	agent := testAgent(executor)
	agent.keep = &keepOnStop{parent: context.Background(), attempt: attempt, confirmLease: func() error { return nil }}
	s.turns = &sandboxTurns{agent: agent, jobID: sandboxTestJob, generation: 1, outputDir: outputDir, attempt: attempt}
	s.live = liveTestLive(t, f)
	s.task = harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "original task", ReplyLimit: 1024}
	reply, err := runLiveTurns(attempt, s.turns, s.task, s.live)
	return s, reply.Text, err
}

// views returns what each container saw, in order.
func (s *liveSandbox) containers() []containerView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.views)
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

// stoppedContainer returns the result of the stopped container; its files are the first container's work.
func TestSandboxInterruptKeepsWorkAndResumesWithTheNote(t *testing.T) {
	f := newLiveFake()
	s, reply, err := runLiveSandbox(t, f, func(ctx context.Context, n int, view containerView, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "use the new schema")
			<-ctx.Done()
			return pausedResult(t, resultDir, "first draft", "turn one")
		}
		return succeeded("done").write(t, resultDir)
	}, nil)
	if err != nil || reply != "done" {
		t.Fatalf("reply=%q err=%v, want done", reply, err)
	}
	views := s.containers()
	if len(views) != 2 {
		t.Fatalf("containers = %d, want the first stopped by the note and a second after it", len(views))
	}
	second := views[1]
	if !second.resume || !second.note || second.state != "turn one" {
		t.Fatalf("second container resume=%v note=%v state=%q; want the first container's worktree and state kept", second.resume, second.note, second.state)
	}
	for _, want := range []string{"original task", "use the new schema</comment>", sandboxPausedSentence} {
		if !strings.Contains(second.prompt, want) {
			t.Fatalf("resumed prompt = %q, want %q", second.prompt, want)
		}
	}
	if acks, _ := f.recorded(); !slices.Equal(acks, []string{"1:true"}) {
		t.Fatalf("acks = %v, want the note delivered once the second container started", acks)
	}
	s.grants.allRevoked(t)
	if !slices.Equal(s.backend.gone, []string{"factory-sbx-0", "factory-sbx-1"}) {
		t.Fatalf("networks gone = %v, want both", s.backend.gone)
	}
}

// refuseStart is a backend whose second container does not start, as when Docker refuses it.
type refuseStart struct {
	sandboxBackend
	mu     sync.Mutex
	starts int
}

func (r *refuseStart) Start(ctx context.Context, job sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	r.mu.Lock()
	r.starts++
	n := r.starts
	r.mu.Unlock()
	if n == 2 {
		return nil, errors.New("container did not start")
	}
	return r.sandboxBackend.Start(ctx, job, snapshot)
}

func TestSandboxContainerThatDoesNotStartGivesTheBatchBack(t *testing.T) {
	f := newLiveFake()
	s, _, _ := runLiveSandbox(t, f, func(ctx context.Context, n int, view containerView, resultDir string) error {
		if n == 0 {
			f.queue <- note(1, "use the new schema")
			<-ctx.Done()
			return pausedResult(t, resultDir, "first draft", "turn one")
		}
		return succeeded("done").write(t, resultDir)
	}, func(b sandboxBackend) sandboxBackend { return &refuseStart{sandboxBackend: b} })
	if acks, _ := f.recorded(); !slices.Equal(acks, []string{"1:false"}) {
		t.Fatalf("acks = %v, want the batch given back as not delivered", acks)
	}
	if n := len(s.containers()); n != 1 {
		t.Fatalf("containers = %d, want only the first, which started", n)
	}
	s.grants.allRevoked(t)
}
