package workflow

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type seamCheckRunner struct {
	calls int
	env   []string
	write string
	run   func(context.Context) (int, error)
}

func (r *seamCheckRunner) Run(ctx context.Context, _ string, _ []string, output io.Writer, env []string) (int, error) {
	r.calls++
	r.env = append([]string(nil), env...)
	if _, err := io.WriteString(output, r.write); err != nil {
		return -1, err
	}
	if r.run != nil {
		return r.run(ctx)
	}
	return 0, nil
}

type writingAgent struct{ output io.Writer }

func (a writingAgent) WithOutputWriter(output io.Writer) Agent { return writingAgent{output} }

func (writingAgent) Run(string, string, string, string, string) error { return nil }

func (a writingAgent) RunWithContext(context.Context, string, string, string, string, string) error {
	_, err := io.WriteString(a.output, "stage output before checks")
	return err
}

func TestWorkflowSharesBoundedCaptureAcrossStagesAndChecksWithoutStoppingChecks(t *testing.T) {
	root := t.TempDir()
	var privateLog strings.Builder
	capture := NewBoundedOutputWriter(context.Background(), &privateLog, 32)
	check := &seamCheckRunner{write: "check output that exceeds whatever remains"}
	workflow := Workflow{
		Agent:   writingAgent{},
		Config:  Config{StateDir: filepath.Join(root, "state"), PipelineChecks: [][]string{{"check-a"}, {"check-b"}}},
		Workdir: filepath.Join(root, "work"), Stages: []string{"requirements"},
		OutputWriter:        capture,
		PipelineCheckRunner: check,
		PipelineCheckEnv:    []string{"PATH=/bin", "LANG=C"},
	}
	if err := os.Mkdir(workflow.Workdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := workflow.RunContext(context.Background(), "run shared output"); err != nil {
		t.Fatal(err)
	}
	if check.calls != 2 {
		t.Fatalf("checks invoked %d times, want both checks after output limit", check.calls)
	}
	if err := capture.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := capture.String(); len(capture.Bytes()) > 32 || !capture.Truncated() || !strings.HasPrefix(got, "stage output") || !strings.Contains(got, "[output truncated]") {
		t.Fatalf("shared capture = %q (%d bytes), truncated=%v", got, len(capture.Bytes()), capture.Truncated())
	}
	if strings.Join(check.env, "\x00") != "PATH=/bin\x00LANG=C" {
		t.Fatalf("check env = %q, want explicit override", check.env)
	}
}

func TestWorkflowCheckRunnerReceivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	check := &seamCheckRunner{run: func(ctx context.Context) (int, error) {
		cancel()
		<-ctx.Done()
		return -1, ctx.Err()
	}}
	root := t.TempDir()
	workflow := Workflow{
		Agent: &fakeAgent{outputs: map[string][]string{}}, Config: Config{StateDir: filepath.Join(root, "state"), PipelineChecks: [][]string{{"check"}}},
		Workdir: filepath.Join(root, "work"), Stages: []string{"requirements"}, PipelineCheckRunner: check,
	}
	if err := os.Mkdir(workflow.Workdir, 0o700); err != nil {
		t.Fatal(err)
	}
	err := workflow.RunContext(ctx, "cancel check")
	if err == nil || !errors.Is(err, context.Canceled) || check.calls != 1 {
		t.Fatalf("RunContext() = %v, calls=%d; want canceled check failure", err, check.calls)
	}
}

func TestWorkflowCanAvoidPerCheckTranscriptsWhileSharingBoundedOutput(t *testing.T) {
	root := t.TempDir()
	workdir := filepath.Join(root, "work")
	if err := os.Mkdir(workdir, 0o700); err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(root, "check.sh")
	if err := os.WriteFile(check, []byte("#!/bin/sh\nprintf 'sensitive check output'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	capture := NewBoundedOutputWriter(context.Background(), nil, 8)
	workflow := Workflow{
		Agent:   &fakeAgent{outputs: map[string][]string{}},
		Config:  Config{StateDir: filepath.Join(root, "state"), PipelineChecks: [][]string{{check}}},
		Workdir: workdir, Stages: []string{"requirements"},
		OutputWriter: capture, DisableTranscripts: true,
	}
	if err := workflow.RunContext(context.Background(), "verify bounded output"); err != nil {
		t.Fatalf("Workflow.Run() error = %v", err)
	}
	if len(capture.Bytes()) > 8 || !capture.Truncated() {
		t.Fatalf("shared output capture = %q, truncated=%v", capture.String(), capture.Truncated())
	}
	runDirs, err := filepath.Glob(filepath.Join(root, "state", "runs", "*"))
	if err != nil || len(runDirs) != 1 {
		t.Fatalf("workflow run dirs=%q, err=%v", runDirs, err)
	}
	if _, err := os.Stat(filepath.Join(runDirs[0], "pipeline-check-01.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("per-check transcript unexpectedly exists: %v", err)
	}
}

func TestProcessPipelineCheckRunnerUsesOnlyExplicitEnvironment(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "check.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s|%s|%s\\n' \"$PATH\" \"$LANG\" \"$REST_SERVER_API_KEY\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REST_SERVER_API_KEY", "must-not-leak")
	var output strings.Builder
	code, err := (ProcessPipelineCheckRunner{}).Run(context.Background(), dir, []string{script}, &output, []string{"PATH=/bin", "LANG=C"})
	if err != nil || code != 0 {
		t.Fatalf("check run = %d, %v", code, err)
	}
	if got := strings.TrimSpace(output.String()); got != "/bin|C|" {
		t.Fatalf("check environment output = %q, want allowlisted values and no inherited key", got)
	}
}

func TestRunnerEnvironmentOverrideDoesNotInheritSecrets(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "agent.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s|%s|%s' \"$PATH\" \"$LANG\" \"$REST_SERVER_API_KEY\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REST_SERVER_API_KEY", "must-not-leak")
	var output strings.Builder
	runner := Runner{Config: Config{Command: script, Args: []string{"{task}", "{system_prompt}"}}, Env: []string{"PATH=/bin", "LANG=C"}, OutputWriter: &output}
	if err := runner.RunWithContext(context.Background(), "implement", "prompt", "task", dir, filepath.Join(dir, "agent.log")); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(output.String()); got != "/bin|C|" {
		t.Fatalf("child environment output = %q, want allowlisted values and no inherited key", got)
	}
}
