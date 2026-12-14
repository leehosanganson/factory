// Command factory-sandbox-helper runs inside a sandbox container. It reads the
// snapshot frame on standard input, runs the harness on the extracted
// snapshot, and writes the result frame on standard output. It writes nothing
// else to standard output; errors go to standard error with a non-zero exit.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/sandbox"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "factory-sandbox-helper:", err)
		os.Exit(1)
	}
}

// harness is the seam for the job's agent. This step ships only probeHarness,
// which calls no model; a model-backed harness replaces it in a later step.
var harness sandbox.HarnessFunc = probeHarness

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("factory-sandbox-helper", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var job sandbox.Job
	flags.StringVar(&job.ID, "job-id", "", "job ID the snapshot frame must carry")
	flags.Int64Var(&job.Generation, "generation", -1, "attempt generation the snapshot frame must carry")
	workDir := flags.String("work-dir", sandbox.ScratchDir, "writable directory for the snapshot and result")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if job.ID == "" || job.Generation < 0 || flags.NArg() != 0 {
		return errors.New("usage: factory-sandbox-helper --job-id ID --generation N [--work-dir DIR]")
	}
	input, err := sandbox.ReadBundle(stdin, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: job.ID, Generation: job.Generation}, sandbox.SnapshotLimits(), *workDir)
	if err != nil {
		return fmt.Errorf("read snapshot: %w", err)
	}
	resultDir, err := os.MkdirTemp(*workDir, "result-")
	if err != nil {
		return err
	}
	if err := harness(context.Background(), job, input.Dir, resultDir); err != nil {
		return fmt.Errorf("harness: %w", err)
	}
	out := bufio.NewWriter(stdout)
	if err := sandbox.WriteBundle(out, sandbox.Header{Kind: sandbox.FrameResult, JobID: job.ID, Generation: job.Generation}, resultDir, sandbox.ResultLimits()); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return out.Flush()
}

// probeHarness stands in for an agent. It returns patch/snapshot.sha256, a
// checksum line per snapshot file, and logs/run.txt, which reports what the
// sandbox looks like from inside so tests can check the lockdown.
func probeHarness(_ context.Context, job sandbox.Job, workDir, resultDir string) error {
	var sums strings.Builder
	files := 0
	err := filepath.WalkDir(workDir, func(current string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(workDir, current)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), filepath.ToSlash(rel))
		files++
		return nil
	})
	if err != nil {
		return err
	}
	var names []string
	if interfaces, err := net.Interfaces(); err == nil {
		for _, iface := range interfaces {
			names = append(names, iface.Name)
		}
	}
	report := fmt.Sprintf("job=%s generation=%d\nfiles=%d\nuid=%d\nrootfs=%s\nnetwork=%s\ninterfaces=%s\n",
		job.ID, job.Generation, files, os.Getuid(), probeRootFS(), probeNetwork(), strings.Join(names, ","))
	for name, content := range map[string]string{"patch/snapshot.sha256": sums.String(), "logs/run.txt": report} {
		target := filepath.Join(resultDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func probeRootFS() string {
	const probe = "/.factory-sandbox-probe"
	err := os.WriteFile(probe, nil, 0o600)
	switch {
	case err == nil:
		_ = os.Remove(probe)
		return "writable"
	case errors.Is(err, syscall.EROFS):
		return "read-only"
	default:
		return "unwritable"
	}
}

// probeNetwork dials a documentation-only address (RFC 5737), so a run that
// does have a network sends nothing to a real host.
func probeNetwork() string {
	conn, err := net.DialTimeout("tcp", "192.0.2.1:9", time.Second)
	switch {
	case err == nil:
		conn.Close()
		return "reachable"
	case errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	default:
		return "no-answer"
	}
}
