package sandbox_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// These tests run real containers. make test-sandbox-docker builds the helper
// image and sets FACTORY_TEST_SANDBOX_IMAGE to it, pinned by digest.
func dockerIntegration(t *testing.T, network string) (*sandbox.Docker, sandbox.Job) {
	t.Helper()
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: integrationImage(t), MemoryBytes: 256 << 20, ScratchBytes: 64 << 20, PIDs: 64, RunTimeout: 2 * time.Minute, Network: network})
	if err != nil {
		t.Fatal(err)
	}
	job := sandbox.Job{ID: "integration-" + randomHex(t), Generation: 1}
	t.Cleanup(func() { assertNoJobContainers(t, job) })
	return d, job
}

func integrationImage(t *testing.T) string {
	t.Helper()
	image := os.Getenv("FACTORY_TEST_SANDBOX_IMAGE")
	if image == "" {
		t.Skip("FACTORY_TEST_SANDBOX_IMAGE is not set; run make test-sandbox-docker")
	}
	return image
}

func randomHex(t *testing.T) string {
	t.Helper()
	var id [6]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(id[:])
}

func assertNoJobContainers(t *testing.T, job sandbox.Job) {
	t.Helper()
	out, err := exec.Command("docker", "ps", "--all", "--quiet", "--filter=label=factory.sandbox.job="+job.ID).Output()
	if err != nil {
		t.Errorf("docker ps: %v", err)
		return
	}
	if ids := strings.Fields(string(out)); len(ids) != 0 {
		t.Errorf("containers for job %s remain: %v", job.ID, ids)
	}
}

func TestDockerIntegrationRoundTripInLockedDownContainer(t *testing.T) {
	d, job := dockerIntegration(t, "")
	project := t.TempDir()
	files := map[string]string{"README.md": "# demo\n", "bin/run.sh": "#!/bin/sh\necho hi\n", "src/main.go": "package main\n"}
	for name, content := range files {
		mustWrite(t, filepath.Join(project, filepath.FromSlash(name)), content, 0o644)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bundle, err := sandbox.Run(ctx, d, job, treeFiles(t, project), t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	report, err := os.ReadFile(filepath.Join(bundle.Dir, "logs", "run.txt"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("logs/run.txt from the container:\n%s", report)
	for _, want := range []string{
		fmt.Sprintf("job=%s generation=1\n", job.ID),
		"files=3\n",
		"uid=65532\n",
		"rootfs=read-only\n",
		"network=unreachable\n",
		"dns=unresolvable\n",
		"interfaces=lo\n",
	} {
		if !strings.Contains(string(report), want) {
			t.Errorf("container report lacks %q", want)
		}
	}
	var wantSums strings.Builder
	for _, name := range []string{"README.md", "bin/run.sh", "src/main.go"} {
		sum := sha256.Sum256([]byte(files[name]))
		fmt.Fprintf(&wantSums, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	if sums, err := os.ReadFile(filepath.Join(bundle.Dir, "patch", "snapshot.sha256")); err != nil || string(sums) != wantSums.String() {
		t.Fatalf("patch/snapshot.sha256 = %q, %v; want %q", sums, err, wantSums.String())
	}
}

func TestDockerIntegrationFailsOnHelperExit(t *testing.T) {
	d, job := dockerIntegration(t, "")
	// A frame for another attempt: the helper refuses it and exits non-zero.
	handle, err := d.Start(context.Background(), job, emptySnapshot(t, job.ID, job.Generation+1))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer handle.Cleanup()
	_, err = handle.Wait(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("Wait error = %v, want the helper's exit status", err)
	}
	t.Logf("Wait error: %v", err)
	if err := handle.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
}

func TestDockerIntegrationCancelRemovesContainer(t *testing.T) {
	d, job := dockerIntegration(t, "")
	handle, err := d.Start(context.Background(), job, emptySnapshot(t, job.ID, job.Generation))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	handle.Cancel()
	if _, err := handle.Wait(context.Background()); !errors.Is(err, sandbox.ErrCanceled) {
		t.Fatalf("Wait error = %v, want %v", err, sandbox.ErrCanceled)
	}
	for range 2 {
		if err := handle.Cleanup(); err != nil {
			t.Fatalf("Cleanup: %v", err)
		}
	}
}

func emptySnapshot(t *testing.T, jobID string, generation int64) *bytes.Buffer {
	t.Helper()
	var frame bytes.Buffer
	if err := sandbox.WriteBundle(&frame, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: jobID, Generation: generation}, t.TempDir(), sandbox.SnapshotLimits()); err != nil {
		t.Fatal(err)
	}
	return &frame
}
