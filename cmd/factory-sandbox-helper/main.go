// Command factory-sandbox-helper runs inside a sandbox container. It reads the
// snapshot frame on standard input, runs the harness on the extracted
// snapshot, and writes the result frame on standard output. It writes nothing
// else to standard output; errors go to standard error with a non-zero exit.
//
// With --harness=agent it runs the job's coding agent (see agentHarness); an
// agent that fails is reported in the result, not by the exit status. The
// default, --harness=probe, calls no model and reports what the sandbox looks
// like from inside, for tests of the lockdown.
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
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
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

// probe is the probe mode's harness; tests replace it.
var probe sandbox.HarnessFunc = probeHarness

// probeNetwork and probeDNS reach outside the process. Unit tests replace
// them so they make no network or DNS calls; the image runs the real ones.
var (
	probeNetwork = dialDocumentationAddress
	probeDNS     = lookupReservedName
)

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("factory-sandbox-helper", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var job sandbox.Job
	flags.StringVar(&job.ID, "job-id", "", "job ID the snapshot frame must carry")
	flags.Int64Var(&job.Generation, "generation", -1, "attempt generation the snapshot frame must carry")
	workDir := flags.String("work-dir", sandbox.ScratchDir, "writable directory for the snapshot and result")
	mode := flags.String("harness", "probe", "probe or agent")
	if err := flags.Parse(args); err != nil {
		return err
	}
	runHarness := map[string]sandbox.HarnessFunc{"probe": probe, "agent": agentHarness}[*mode]
	if job.ID == "" || job.Generation < 0 || flags.NArg() != 0 || runHarness == nil {
		return errors.New("usage: factory-sandbox-helper --job-id ID --generation N [--work-dir DIR] [--harness probe|agent]")
	}
	ctx := context.Background()
	if *mode == "agent" {
		// The worker sends SIGTERM when a person stops the job: the agent ends
		// early and what it did so far still goes back.
		var release context.CancelFunc
		ctx, release = signal.NotifyContext(ctx, syscall.SIGTERM)
		defer release()
	}
	input, err := sandbox.ReadBundle(stdin, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: job.ID, Generation: job.Generation}, sandbox.SnapshotLimits(), *workDir)
	if err != nil {
		return fmt.Errorf("read snapshot: %w", err)
	}
	resultDir, err := os.MkdirTemp(*workDir, "result-")
	if err != nil {
		return err
	}
	if err := runHarness(ctx, job, input.Dir, resultDir); err != nil {
		return fmt.Errorf("harness: %w", err)
	}
	// Only files go in the frame, so the agent harness's result budget,
	// which counts files, matches the frame's entry limit.
	files, err := sandbox.TreeFiles(resultDir)
	if err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	out := bufio.NewWriter(stdout)
	if err := sandbox.WriteFiles(out, sandbox.Header{Kind: sandbox.FrameResult, JobID: job.ID, Generation: job.Generation}, files, sandbox.ResultLimits()); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return out.Flush()
}

// probeHarness stands in for an agent. It returns patch/snapshot.sha256, a
// checksum line per snapshot file, and logs/run.txt, which reports what the
// sandbox looks like from inside so tests can check the lockdown. When the
// run has gateway access, it also calls each gateway route once with the
// token and records the reply in logs/gateway-<provider>.txt.
func probeHarness(ctx context.Context, job sandbox.Job, workDir, resultDir string) error {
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
	report := fmt.Sprintf("job=%s generation=%d\nfiles=%d\nuid=%d\nrootfs=%s\nnetwork=%s\ndns=%s\ninterfaces=%s\n%s",
		job.ID, job.Generation, files, os.Getuid(), probeRootFS(), probeNetwork(), probeDNS(), strings.Join(names, ","), environmentReport())
	results := map[string]string{"patch/snapshot.sha256": sums.String(), "logs/run.txt": report}
	if base, token := os.Getenv("ANTHROPIC_BASE_URL"), os.Getenv("ANTHROPIC_API_KEY"); base != "" && token != "" {
		results["logs/gateway-anthropic.txt"] = probeGateway(ctx, base+"/v1/messages", "X-Api-Key", token)
	}
	if base, token := os.Getenv("OPENAI_BASE_URL"), os.Getenv("OPENAI_API_KEY"); base != "" && token != "" {
		results["logs/gateway-openai.txt"] = probeGateway(ctx, base+"/chat/completions", "Authorization", "Bearer "+token)
	}
	for name, content := range results {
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

// dialDocumentationAddress dials a documentation-only address (RFC 5737), so
// a run that does have a network sends nothing to a real host.
func dialDocumentationAddress() string {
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

// environmentReport lists each environment variable with a SHA-256 of its
// value, so a test can check which names and values the container got
// without the result carrying the gateway token itself.
func environmentReport() string {
	env := os.Environ()
	slices.Sort(env)
	var report strings.Builder
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		sum := sha256.Sum256([]byte(value))
		fmt.Fprintf(&report, "env.%s=%s\n", name, hex.EncodeToString(sum[:]))
	}
	return report.String()
}

// lookupReservedName looks up a reserved name (RFC 2606). Resolving it means
// the container can send queries to a resolver outside its network.
func lookupReservedName() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(ctx, "example.com"); err != nil {
		return "unresolvable"
	}
	return "resolved"
}

// probeGateway sends one small model request and returns the status line and
// up to 4 KiB of the reply.
func probeGateway(ctx context.Context, url, header, value string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(`{"probe":true}`))
	if err != nil {
		return "error=" + err.Error() + "\n"
	}
	req.Header.Set(header, value)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "error=" + err.Error() + "\n"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return fmt.Sprintf("status=%d\n%s", resp.StatusCode, body)
}
