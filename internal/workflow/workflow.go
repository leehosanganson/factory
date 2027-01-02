package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/hostsandbox"
)

var workflowStages = []string{"requirements", "implement", "review", "document"}

const evaluatorOutputLimit = 8 * 1024

var pipelineCheckOpenFile = func(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
}
var pipelineCheckCloseFile = (*os.File).Close

// WorkflowEvent describes one observable workflow lifecycle transition.
type WorkflowEvent struct {
	RunID      string
	Type       string
	Stage      string
	Message    string
	Command    []string
	Transcript string
	Outcome    string
	Truncated  bool
	ExitCode   *int
	StartedAt  time.Time
	EndedAt    time.Time
}

type WorkflowEventRecord struct {
	Version    int        `json:"version"`
	Timestamp  time.Time  `json:"timestamp"`
	RunID      string     `json:"runID"`
	Type       string     `json:"type"`
	Stage      string     `json:"stage,omitempty"`
	Message    string     `json:"message,omitempty"`
	Command    []string   `json:"command,omitempty"`
	Transcript string     `json:"transcript,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	Truncated  bool       `json:"truncated,omitempty"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
}

// WorkflowObserver receives durable-session lifecycle events. Implementations
// should return an error when an event could not be recorded.
type WorkflowObserver interface {
	ObserveWorkflowEvent(WorkflowEvent) error
}

// WorkflowObserverFunc adapts a function to WorkflowObserver.
type WorkflowObserverFunc func(WorkflowEvent) error

func (f WorkflowObserverFunc) ObserveWorkflowEvent(event WorkflowEvent) error { return f(event) }

// PipelineCheckRunner runs one configured check without invoking a shell.
type PipelineCheckRunner interface {
	Run(ctx context.Context, workdir string, args []string, output io.Writer, env []string) (int, error)
}

// Workflow coordinates fresh agent processes.
type Workflow struct {
	Agent               Agent
	Config              Config
	Workdir             string
	Stages              []string
	Observer            WorkflowObserver
	OutputWriter        io.Writer
	DisableTranscripts  bool
	DisableStateTask    bool
	PipelineCheckRunner PipelineCheckRunner
	PipelineCheckEnv    []string
	stageBudgetLimit    time.Duration
	StatusInterval      time.Duration
	StatusCall          func(context.Context, string, string, string, string) (string, error)
}

// RunContext starts a persisted run and executes the workflow until completion or cancellation.
func (w Workflow) RunContext(ctx context.Context, task string) error {
	if err := ValidatePipelineChecks(w.Config.PipelineChecks); err != nil {
		return err
	}
	target, err := ResolvedPath(w.Workdir)
	if err != nil {
		return fmt.Errorf("resolve target directory: %w", err)
	}
	w.Workdir = target
	if !filepath.IsAbs(w.Config.StateDir) {
		return fmt.Errorf("state directory must be absolute")
	}
	root, err := ResolvedPath(filepath.Join(w.Config.StateDir, "runs"))
	if err != nil {
		return fmt.Errorf("resolve state directory: %w", err)
	}
	if IsWithin(target, root) {
		return fmt.Errorf("state directory %s must be outside target directory %s", root, target)
	}
	stateTask := task
	if w.DisableStateTask {
		stateTask = ""
	}
	runDir, state, err := CreateRun(root, w.Workdir, stateTask)
	if err != nil {
		return err
	}
	if w.DisableStateTask {
		state.Task = ""
	}
	if err := WriteState(runDir, state); err != nil {
		return err
	}
	observe := func(event WorkflowEvent) error {
		if err := persistWorkflowEvent(runDir, event); err != nil {
			return err
		}
		if w.Observer != nil {
			return w.Observer.ObserveWorkflowEvent(event)
		}
		return nil
	}
	transition := func(status string) error {
		state.Status = status
		writeErr := WriteState(runDir, state)
		eventErr := observe(WorkflowEvent{RunID: state.ID, Type: "workflow.transition", Stage: state.Stage, Message: status})
		if writeErr != nil {
			return writeErr
		}
		return eventErr
	}
	initialEvent := WorkflowEvent{RunID: state.ID, Type: "workflow.transition", Message: state.Status}
	if err := observe(initialEvent); err != nil {
		state.Status = "failed"
		writeErr := WriteState(runDir, state)
		failedEvent := initialEvent
		failedEvent.Message = state.Status
		eventErr := persistWorkflowEvent(runDir, failedEvent)
		return errors.Join(err, writeErr, eventErr)
	}
	fail := func(err error) error {
		status := "failed"
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			status = "interrupted"
		}
		if transitionErr := transition(status); transitionErr != nil {
			return errors.Join(err, transitionErr)
		}
		return err
	}
	stages := w.Stages
	if stages == nil {
		stages = workflowStages
	}
	for _, stage := range stages {
		if ctx.Err() != nil {
			return fail(fmt.Errorf("workflow interrupted: %w", ctx.Err()))
		}
		state.Stage = stage
		state.Stages = append(state.Stages, StageRecord{
			Name: stage, Status: "running", StartedAt: time.Now().UTC(),
		})
		stageRecord := &state.Stages[len(state.Stages)-1]
		if err := WriteState(runDir, state); err != nil {
			return fail(err)
		}
		if err := w.runStage(ctx, runDir, task, stage, state, observe); err != nil {
			stageRecord.Status = "failed"
			if (ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, errStageExecutionBudgetExhausted) {
				stageRecord.Status = "interrupted"
			}
			stageRecord.EndedAt = time.Now().UTC()
			if writeErr := WriteState(runDir, state); writeErr != nil {
				err = errors.Join(err, writeErr)
			}
			if (ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, errStageExecutionBudgetExhausted) {
				return fail(fmt.Errorf("workflow interrupted: %w", err))
			}
			return fail(err)
		}
		if err := ctx.Err(); err != nil {
			if stageRecord.Status != "failed" {
				stageRecord.Status = "interrupted"
				stageRecord.EndedAt = time.Now().UTC()
			}
			if writeErr := WriteState(runDir, state); writeErr != nil {
				err = errors.Join(err, writeErr)
			}
			return fail(fmt.Errorf("workflow interrupted: %w", err))
		}
		stageRecord.Status = "passed"
		stageRecord.EndedAt = time.Now().UTC()
		if err := WriteState(runDir, state); err != nil {
			return fail(err)
		}
	}
	if ctx.Err() != nil {
		return fail(fmt.Errorf("workflow interrupted: %w", ctx.Err()))
	}
	runner := w.PipelineCheckRunner
	if runner == nil {
		runner = ProcessPipelineCheckRunner{}
	}
	checksErr := runPipelineChecks(ctx, w.Config.PipelineChecks, w.Workdir, runDir, state, observe, runner, w.OutputWriter, w.PipelineCheckEnv, !w.DisableTranscripts)
	if outputState, ok := w.OutputWriter.(interface{ Truncated() bool }); ok && outputState.Truncated() {
		if !state.OutputTruncated {
			state.OutputTruncated = true
			if stateErr := WriteState(runDir, state); stateErr != nil {
				checksErr = errors.Join(checksErr, fmt.Errorf("persist output truncation state: %w", stateErr))
			}
			truncatedEvent := WorkflowEvent{RunID: state.ID, Type: "output.truncated", Stage: state.Stage, Message: "combined workflow output cap reached", Truncated: true}
			if eventErr := observe(truncatedEvent); eventErr != nil {
				checksErr = errors.Join(checksErr, eventErr)
			}
		}
	}
	if flusher, ok := w.OutputWriter.(interface{ Flush() error }); ok {
		if flushErr := flusher.Flush(); flushErr != nil {
			checksErr = errors.Join(checksErr, fmt.Errorf("flush workflow output capture: %w", flushErr))
		}
	}
	if checksErr != nil {
		return fail(checksErr)
	}
	if err := transition("complete"); err != nil {
		return fail(err)
	}
	return nil
}

// ProcessPipelineCheckRunner runs a check directly. A set Sandbox confines it to the workdir, StateDir and ReadWrite.
type ProcessPipelineCheckRunner struct {
	Sandbox   *hostsandbox.Sandbox
	StateDir  string
	ReadWrite []string
}

func (r ProcessPipelineCheckRunner) Run(ctx context.Context, workdir string, args []string, output io.Writer, env []string) (int, error) {
	cmd := r.Sandbox.Command(ctx, hostsandbox.Job{WorkDir: workdir, StateDir: r.StateDir, ReadWrite: r.ReadWrite}, args[0], args[1:]...)
	attributes := cmd.SysProcAttr
	configureProcessCancellation(cmd.Cmd)
	cmd.SysProcAttr = attributes
	cmd.Dir = workdir
	if env != nil {
		cmd.Env = cloneEnvironment(env)
	}
	cmd.Stdout = output
	cmd.Stderr = output
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), err
	}
	return -1, err
}

func runPipelineChecks(ctx context.Context, checks [][]string, workdir, runDir string, state *State, observe func(WorkflowEvent) error, runner PipelineCheckRunner, sharedOutput io.Writer, env []string, retainTranscript bool) error {
	for i, args := range checks {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("pipeline check interrupted: %w", err)
		}
		started := time.Now().UTC()
		logName := fmt.Sprintf("pipeline-check-%02d.log", i+1)
		logPath := filepath.Join(runDir, logName)
		transcript := logName
		if !retainTranscript && sharedOutput != nil {
			transcript = ""
		}
		startedEvent := WorkflowEvent{
			RunID: state.ID, Type: "check.started", Stage: args[0],
			Command: append([]string(nil), args...), Transcript: transcript, StartedAt: started,
		}
		if err := observe(startedEvent); err != nil {
			return fmt.Errorf("persist pipeline check start: %w", err)
		}
		var log *os.File
		var err error
		if retainTranscript || sharedOutput == nil {
			log, err = pipelineCheckOpenFile(logPath)
		}
		if err != nil {
			ended := time.Now().UTC()
			exitCode := -1
			state.Checks = append(state.Checks, CheckResult{
				Command: append([]string(nil), args...), Log: logName, ExitCode: exitCode,
				StartedAt: started, EndedAt: ended,
			})
			stateErr := WriteState(runDir, state)
			completedEvent := WorkflowEvent{
				RunID: state.ID, Type: "check.completed", Stage: args[0],
				Command: append([]string(nil), args...), Transcript: transcript, Outcome: "failure",
				ExitCode: &exitCode, StartedAt: started, EndedAt: ended,
			}
			eventErr := observe(completedEvent)
			return errors.Join(fmt.Errorf("create pipeline check log %s: %w", logName, err), stateErr, eventErr)
		}
		var output io.Writer = log
		if sharedOutput != nil {
			output = sharedOutput
			if retainTranscript {
				output = io.MultiWriter(log, sharedOutput)
			}
		}
		exitCode, runErr := runner.Run(ctx, workdir, args, output, cloneEnvironment(env))
		var closeErr error
		if log != nil {
			closeErr = pipelineCheckCloseFile(log)
		}
		ended := time.Now().UTC()
		if closeErr != nil && runErr == nil {
			exitCode = -1
		}
		state.Checks = append(state.Checks, CheckResult{
			Command: append([]string(nil), args...), Log: logName, ExitCode: exitCode,
			StartedAt: started, EndedAt: ended,
		})
		if writeErr := WriteState(runDir, state); writeErr != nil {
			return errors.Join(runErr, closeErr, fmt.Errorf("persist pipeline check result: %w", writeErr))
		}
		outcome := "success"
		if runErr != nil || closeErr != nil {
			outcome = "failure"
			if closeErr == nil && (ctx.Err() != nil || errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded)) {
				outcome = "canceled"
			}
		}
		outputTruncated := false
		if outputState, ok := sharedOutput.(interface{ Truncated() bool }); ok {
			outputTruncated = outputState.Truncated()
			if outputTruncated && !state.OutputTruncated {
				state.OutputTruncated = true
				if stateErr := WriteState(runDir, state); stateErr != nil {
					return errors.Join(runErr, closeErr, fmt.Errorf("persist output truncation state: %w", stateErr))
				}
				if eventErr := observe(WorkflowEvent{RunID: state.ID, Type: "output.truncated", Stage: args[0], Message: "combined workflow output cap reached", Truncated: true}); eventErr != nil {
					return errors.Join(runErr, closeErr, eventErr)
				}
			}
		}
		completedEvent := WorkflowEvent{
			RunID: state.ID, Type: "check.completed", Stage: args[0],
			Command: append([]string(nil), args...), Transcript: transcript, Outcome: outcome, Truncated: outputTruncated,
			ExitCode: &exitCode, StartedAt: started, EndedAt: ended,
		}
		if err := observe(completedEvent); err != nil {
			return errors.Join(runErr, closeErr, fmt.Errorf("persist pipeline check completion: %w", err))
		}
		if closeErr != nil {
			return fmt.Errorf("close pipeline check transcript %s: %w", logName, closeErr)
		}
		if runErr != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("pipeline check %q interrupted (transcript: %s): %w", args[0], logPath, ctx.Err())
			}
			return fmt.Errorf("pipeline check %q failed (exit code %d; transcript: %s): %w", args[0], exitCode, logPath, runErr)
		}
	}
	return nil
}

func optionalTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}

func persistWorkflowEvent(runDir string, event WorkflowEvent) error {
	record := WorkflowEventRecord{
		Version: 1, Timestamp: time.Now().UTC(), RunID: event.RunID,
		Type: event.Type, Stage: event.Stage, Message: event.Message,
		Command: event.Command, Transcript: event.Transcript, Outcome: event.Outcome, Truncated: event.Truncated,
		ExitCode: event.ExitCode, StartedAt: optionalTime(event.StartedAt), EndedAt: optionalTime(event.EndedAt),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal workflow event: %w", err)
	}
	file, err := os.OpenFile(filepath.Join(runDir, "workflow-events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open workflow event log: %w", err)
	}
	_, writeErr := file.Write(append(data, '\n'))
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write workflow event: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close workflow event log: %w", closeErr)
	}
	return nil
}

func (w Workflow) runStage(ctx context.Context, runDir, task, stage string, state *State, observe func(WorkflowEvent) error) error {
	budget := newStageExecutionBudget(w.stageBudgetLimit)
	agentTimeout, err := w.Config.AgentTimeoutDuration()
	if err != nil {
		return err
	}
	stageRunner := w.Agent
	if w.OutputWriter != nil {
		if configurable, ok := stageRunner.(interface{ WithOutputWriter(io.Writer) Agent }); ok {
			stageRunner = configurable.WithOutputWriter(w.OutputWriter)
		}
	}
	stageAgent := budgetedAgent{agent: stageRunner, budget: budget, timeout: agentTimeout}
	prompt, err := LoadPrompt(stage)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if budget.isExhausted() {
		return fmt.Errorf("%s exceeded its cumulative agent execution budget: %w", stage, errStageExecutionBudgetExhausted)
	}
	stageLog := filepath.Join(runDir, fmt.Sprintf("%02d-%s.log", len(state.Stages), stage))
	stageTask := task
	stageWorkdir := w.Workdir
	if stage == "requirements" {
		stageTask = fmt.Sprintf("Target repository: %s\n\nOriginal task:\n%s", w.Workdir, task)
		stageWorkdir = runDir
	}
	if err := observe(WorkflowEvent{RunID: filepath.Base(runDir), Type: "stage.started", Stage: stage, Message: stageLog}); err != nil {
		return err
	}
	runErr := runWithSecondaryStatus(ctx, w, stage, stageTask, stageWorkdir, stageLog, observe, func(primaryCtx context.Context) error {
		if stage == "implement" {
			parallelWorkflow := w
			parallelWorkflow.Agent = stageAgent
			used, err := parallelWorkflow.runParallelImplementation(primaryCtx, stageTask, stageLog, runDir, state, observe)
			if used || err != nil {
				return err
			}
		}
		return RunAgentWithContext(primaryCtx, stageAgent, stage, prompt, stageTask, stageWorkdir, stageLog)
	})
	outputTruncated := false
	if outputState, ok := w.OutputWriter.(interface{ Truncated() bool }); ok {
		outputTruncated = outputState.Truncated()
		if outputTruncated && !state.OutputTruncated {
			state.OutputTruncated = true
			if err := WriteState(runDir, state); err != nil {
				return fmt.Errorf("persist output truncation state: %w", err)
			}
			if err := observe(WorkflowEvent{RunID: state.ID, Type: "output.truncated", Stage: stage, Message: "combined workflow output cap reached", Truncated: true}); err != nil {
				return err
			}
		}
	}
	if runErr != nil {
		if err := observe(WorkflowEvent{RunID: filepath.Base(runDir), Type: "stage.failed", Stage: stage, Message: BoundedOutput(runErr.Error()+"\n"+stageLog, evaluatorOutputLimit), Truncated: outputTruncated}); err != nil {
			return err
		}
	} else if err := observe(WorkflowEvent{RunID: filepath.Base(runDir), Type: "stage.completed", Stage: stage, Message: stageLog, Truncated: outputTruncated}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil {
		if errors.Is(runErr, errStageExecutionBudgetExhausted) {
			return fmt.Errorf("%s exceeded its cumulative agent execution budget: %w", stage, runErr)
		}
		return fmt.Errorf("%s agent failed: %s", stage, BoundedOutput(runErr.Error(), evaluatorOutputLimit))
	}
	return nil
}

type contextAgent interface {
	RunWithContext(context.Context, string, string, string, string, string) error
}

type outputContextAgent interface {
	RunWithOutputContext(context.Context, string, string, string, string, string) (string, error)
}

func RunAgentWithOutputContext(ctx context.Context, agent Agent, stage, prompt, task, workdir, logPath string) (string, error) {
	if contextual, ok := agent.(outputContextAgent); ok {
		return contextual.RunWithOutputContext(ctx, stage, prompt, task, workdir, logPath)
	}
	return "", fmt.Errorf("agent does not provide stdout protocol output")
}

func RunAgentWithContext(ctx context.Context, agent Agent, stage, prompt, task, workdir, logPath string) error {
	if contextual, ok := agent.(contextAgent); ok {
		return contextual.RunWithContext(ctx, stage, prompt, task, workdir, logPath)
	}
	return fmt.Errorf("agent does not support context-aware execution")
}

func BoundedOutput(output string, limit int) string {
	clean := TerminalSafeText(output)
	if limit <= 0 {
		return ""
	}
	if len(clean) <= limit {
		return clean
	}
	const marker = "\n… output truncated …"
	if limit <= len(marker) {
		markerRunes := []rune(marker)
		for len(string(markerRunes)) > limit {
			markerRunes = markerRunes[:len(markerRunes)-1]
		}
		return string(markerRunes)
	}
	prefix := clean[:limit-len(marker)]
	for !utf8.ValidString(prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	return prefix + marker
}
