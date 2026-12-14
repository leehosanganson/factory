package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestMain(m *testing.M) {
	probeNetwork = func() string { return "not-probed" }
	probeDNS = func() string { return "not-probed" }
	os.Exit(m.Run())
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

func TestProbeCallsGatewayRoutesWithTokenFromEnvironment(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s x-api-key=%q authorization=%q body=%s", r.Method, r.URL.Path, r.Header.Get("X-Api-Key"), r.Header.Get("Authorization"), body)
	}))
	defer gateway.Close()
	t.Setenv("ANTHROPIC_BASE_URL", gateway.URL+"/anthropic")
	t.Setenv("ANTHROPIC_API_KEY", "tok-a")
	t.Setenv("OPENAI_BASE_URL", gateway.URL+"/openai/v1")
	t.Setenv("OPENAI_API_KEY", "tok-o")
	work, result := t.TempDir(), t.TempDir()
	if err := probeHarness(context.Background(), sandbox.Job{ID: jobID, Generation: 2}, work, result); err != nil {
		t.Fatalf("probeHarness: %v", err)
	}
	for name, want := range map[string]string{
		"gateway-anthropic.txt": "status=200\nPOST /anthropic/v1/messages x-api-key=\"tok-a\" authorization=\"\" body=",
		"gateway-openai.txt":    "status=200\nPOST /openai/v1/chat/completions x-api-key=\"\" authorization=\"Bearer tok-o\" body=",
	} {
		got, err := os.ReadFile(filepath.Join(result, "logs", name))
		if err != nil || !strings.HasPrefix(string(got), want) {
			t.Errorf("logs/%s = %q, %v; want prefix %q", name, got, err, want)
		}
	}
	report, err := os.ReadFile(filepath.Join(result, "logs", "run.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(report), "network=not-probed\ndns=not-probed\n") {
		t.Errorf("run.txt must report the injected network and DNS probes:\n%s", report)
	}
	if strings.Contains(string(report), "tok-a") || !strings.Contains(string(report), "env.ANTHROPIC_API_KEY=") {
		t.Errorf("run.txt must list environment names with value hashes only:\n%s", report)
	}
}

func TestProbeSkipsGatewayWithoutEnvironment(t *testing.T) {
	for _, name := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "OPENAI_BASE_URL", "OPENAI_API_KEY"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	result := t.TempDir()
	if err := probeHarness(context.Background(), sandbox.Job{ID: jobID, Generation: 2}, t.TempDir(), result); err != nil {
		t.Fatalf("probeHarness: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result, "logs", "gateway-anthropic.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("probe called a gateway with no gateway environment: %v", err)
	}
}
