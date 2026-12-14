package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

const jobID = "job-1"

func snapshot(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var frame bytes.Buffer
	if err := sandbox.WriteBundle(&frame, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: jobID, Generation: 2}, root, sandbox.SnapshotLimits()); err != nil {
		t.Fatal(err)
	}
	return &frame
}

func useHarness(t *testing.T, h sandbox.HarnessFunc) {
	t.Helper()
	previous := harness
	harness = h
	t.Cleanup(func() { harness = previous })
}

func TestHelperRunsHarnessOnSnapshotAndWritesResultFrame(t *testing.T) {
	useHarness(t, func(_ context.Context, job sandbox.Job, workDir, resultDir string) error {
		if job.ID != jobID || job.Generation != 2 {
			t.Errorf("harness got job %+v", job)
		}
		question, err := os.ReadFile(filepath.Join(workDir, "docs", "q.txt"))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(resultDir, "patch"), 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(resultDir, "patch", "answer.txt"), []byte(strings.ToUpper(string(question))), 0o600)
	})
	var stdout bytes.Buffer
	err := run([]string{"--job-id=" + jobID, "--generation=2", "--work-dir=" + t.TempDir()}, snapshot(t, map[string]string{"docs/q.txt": "why?"}), &stdout)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	result, err := sandbox.ReadBundle(&stdout, sandbox.Header{Kind: sandbox.FrameResult, JobID: jobID, Generation: 2}, sandbox.ResultLimits(), t.TempDir())
	if err != nil {
		t.Fatalf("result frame: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(result.Dir, "patch", "answer.txt")); err != nil || string(got) != "WHY?" {
		t.Fatalf("answer = %q, %v", got, err)
	}
}

func TestHelperWritesNothingWhenSnapshotIsForAnotherAttempt(t *testing.T) {
	useHarness(t, func(context.Context, sandbox.Job, string, string) error {
		t.Error("harness ran on a snapshot for another attempt")
		return nil
	})
	var stdout bytes.Buffer
	err := run([]string{"--job-id=" + jobID, "--generation=3", "--work-dir=" + t.TempDir()}, snapshot(t, nil), &stdout)
	if !errors.Is(err, sandbox.ErrMalformed) || stdout.Len() != 0 {
		t.Fatalf("run = %v with %d bytes of output; want %v and no output", err, stdout.Len(), sandbox.ErrMalformed)
	}
}

func TestHelperWritesNothingWhenHarnessFails(t *testing.T) {
	failure := errors.New("agent failed")
	useHarness(t, func(context.Context, sandbox.Job, string, string) error { return failure })
	var stdout bytes.Buffer
	err := run([]string{"--job-id=" + jobID, "--generation=2", "--work-dir=" + t.TempDir()}, snapshot(t, nil), &stdout)
	if !errors.Is(err, failure) || stdout.Len() != 0 {
		t.Fatalf("run = %v with %d bytes of output; want %v and no output", err, stdout.Len(), failure)
	}
}

func TestHelperRequiresJobAndGeneration(t *testing.T) {
	for _, args := range [][]string{nil, {"--job-id=" + jobID}, {"--generation=2"}, {"--job-id=" + jobID, "--generation=2", "extra"}} {
		if err := run(args, snapshot(t, nil), &bytes.Buffer{}); err == nil {
			t.Errorf("run accepted %q", args)
		}
	}
}
