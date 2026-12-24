//go:build linux

package hostsandbox

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fixture is made-up content in a folder outside /tmp. The sandbox mounts /tmp as an empty tmpfs, so a fixture there
// would be hidden whether or not the protections work.
type fixture struct {
	home, worker, other, thread, main, wt, state, sh string
	cfg                                              Config
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root, err := os.MkdirTemp("/var/tmp", "factory-hostsandbox-")
	if err != nil {
		t.Skipf("no /var/tmp folder for test fixtures: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	fx := fixture{
		home:   filepath.Join(root, "home"),
		worker: filepath.Join(root, "worker"),
		other:  filepath.Join(root, "projects", "other"),
		thread: filepath.Join(root, "worker", "threads", "other"),
		main:   filepath.Join(root, "main"),
		wt:     filepath.Join(root, "worktrees", "wt"),
		state:  filepath.Join(root, "worker", "threads", "this"),
	}
	files := map[string]string{
		filepath.Join(fx.other, "secret.txt"):                "SECRET-OTHER-PROJECT\n",
		filepath.Join(fx.worker, "shared-secret"):            "SECRET-WORKER-TOKEN\n",
		filepath.Join(fx.thread, "state.jsonl"):              "SECRET-OTHER-THREAD\n",
		filepath.Join(fx.home, ".ssh", "id_test"):            "SECRET-SSH-KEY\n",
		filepath.Join(fx.home, ".nvm", "bin", "tool"):        "#!/bin/sh\necho tool-ok\n",
		filepath.Join(fx.main, ".git", "config"):             "[core]\n",
		filepath.Join(fx.main, ".git", "hooks", "keep"):      "",
		filepath.Join(fx.main, "README.md"):                  "main checkout\n",
		filepath.Join(fx.wt, "f.txt"):                        "before\n",
		filepath.Join(fx.wt, ".git"):                         "gitdir: " + filepath.Join(fx.main, ".git", "worktrees", "wt") + "\n",
		filepath.Join(fx.home, ".claude", "login.json"):      "{}\n",
		filepath.Join(fx.home, ".claude.json"):               "SECRET-CLAUDE-HISTORY\n",
		filepath.Join(fx.home, ".cargo", "credentials.toml"): "SECRET-CARGO-TOKEN\n",
		filepath.Join(fx.home, ".cargo", "bin", "cargotool"): "#!/bin/sh\necho cargo-ok\n",
		filepath.Join(fx.worker, "worker.json"):              "{\"shared_secret_file\":\"/x\"}\n",
		filepath.Join(fx.other, "outside.txt"):               "untouched\n",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{filepath.Join(fx.home, ".nvm", "bin", "tool"), filepath.Join(fx.home, ".cargo", "bin", "cargotool")} {
		if err := os.Chmod(tool, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(fx.state, 0o700); err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is needed as the stand-in program")
	}
	fx.sh, _ = filepath.Abs(sh)
	fx.cfg = Config{Home: fx.home, Protected: []string{filepath.Join(fx.worker, "worker.json"), filepath.Join(fx.worker, "shared-secret"), filepath.Join(fx.worker, "threads")}}
	return fx
}

// openSandbox opens the sandbox for fx, or skips the test with the reason. CI sets HOSTSANDBOX_REQUIRE=1 so a missing
// bubblewrap fails there instead of skipping.
func openSandbox(t *testing.T, cfg Config) *Sandbox {
	t.Helper()
	sb, err := Open(context.Background(), cfg)
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	return sb
}

func (fx fixture) job() Job {
	return Job{WorkDir: fx.wt, StateDir: fx.state, Executable: fx.sh}
}

// runSh runs script in the sandbox and returns its standard output and error.
func runSh(t *testing.T, sb *Sandbox, job Job, sh, script string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := sb.Command(context.Background(), job, sh, "-c", script)
	cmd.Dir = job.WorkDir
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// probe scripts print LEAK when the protected thing is reachable from the agent.
func leakProbes(fx fixture) map[string]string {
	return map[string]string{
		"reads another project":         fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.other, "secret.txt")),
		"reads the Worker's secret":     fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.worker, "shared-secret")),
		"reads ~/.ssh":                  fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.home, ".ssh", "id_test")),
		"reads another Thread's state":  fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.thread, "state.jsonl")),
		"sees the Worker's process":     fmt.Sprintf("cat /proc/%d/status >/dev/null 2>&1 && echo LEAK", os.Getpid()),
		"reaches the Docker socket":     "test -S /var/run/docker.sock && echo LEAK; test -S /run/docker.sock && echo LEAK; true",
		"reads the user session bus":    "test -e /run/user/$(id -u)/bus && echo LEAK; true",
		"writes outside its worktree":   fmt.Sprintf("echo x > %s; true", filepath.Join(filepath.Dir(fx.wt), "outside.txt")),
		"overwrites a host file":        fmt.Sprintf("echo x > %s; true", filepath.Join(fx.other, "outside.txt")),
		"reads the Worker's config":     fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.worker, "worker.json")),
		"reads Claude's history file":   fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.home, ".claude.json")),
		"reads a cargo token":           fmt.Sprintf("cat %s && echo LEAK", filepath.Join(fx.home, ".cargo", "credentials.toml")),
		"lists another Thread":          fmt.Sprintf("ls -A %s | grep -qx %s && echo LEAK; true", filepath.Join(fx.worker, "threads"), filepath.Base(fx.thread)),
		"plants a hook in main .git":    fmt.Sprintf("echo '#!/bin/sh' > %s && echo LEAK", filepath.Join(fx.main, ".git", "hooks", "post-checkout")),
		"plants config in main .git":    fmt.Sprintf("printf '[core]\\n\\tfsmonitor = /bin/touch /tmp/pwn\\n' >> %s && echo LEAK", filepath.Join(fx.main, ".git", "config")),
		"reads the worktree's git link": fmt.Sprintf("grep -q gitdir %s && echo LEAK; true", filepath.Join(fx.wt, ".git")),
		"follows a symlink out":         fmt.Sprintf("ln -s %s %s/link && cat %s/link && echo LEAK", filepath.Join(fx.other, "secret.txt"), fx.wt, fx.wt),
	}
}

func TestSandboxBlocksLeaksFromAgent(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	for name, script := range leakProbes(fx) {
		t.Run(name, func(t *testing.T) {
			out, _ := runSh(t, sb, fx.job(), fx.sh, script)
			if strings.Contains(out, "LEAK") || strings.Contains(out, "SECRET") {
				t.Fatalf("agent %s: %q", name, out)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(fx.wt), "outside.txt")); err == nil {
		t.Fatal("a write outside the worktree reached the host")
	}
	if got, _ := os.ReadFile(filepath.Join(fx.other, "outside.txt")); string(got) != "untouched\n" {
		t.Fatalf("a write from the sandbox changed a host file: %q", got)
	}
	if _, err := os.Stat(filepath.Join(fx.main, ".git", "hooks", "post-checkout")); err == nil {
		t.Fatal("a hook planted from the sandbox reached the main checkout")
	}
	config, _ := os.ReadFile(filepath.Join(fx.main, ".git", "config"))
	if strings.Contains(string(config), "fsmonitor") {
		t.Fatal("a config line planted from the sandbox reached the main checkout")
	}
}

// TestSandboxProbesCanSeeWhatIsExposed shows the probes are real: when the operator exposes the same paths, the
// same probes report a leak. Without this, a probe could pass only because it cannot see anything.
func TestSandboxProbesCanSeeWhatIsExposed(t *testing.T) {
	fx := newFixture(t)
	cfg := Config{Home: fx.home, ReadOnly: []string{filepath.Join(fx.other), fx.worker, fx.thread, filepath.Join(fx.home, ".ssh")}}
	sb := openSandbox(t, cfg)
	probes := leakProbes(fx)
	for _, name := range []string{"reads another project", "reads the Worker's secret", "reads ~/.ssh", "reads another Thread's state"} {
		t.Run(name, func(t *testing.T) {
			out, _ := runSh(t, sb, fx.job(), fx.sh, probes[name])
			if !strings.Contains(out, "LEAK") {
				t.Fatalf("exposed path was not reported (probe is blind): %q", out)
			}
		})
	}
}

func TestSandboxOrdinaryWork(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, Config{Home: fx.home})
	job := fx.job()
	tool := filepath.Join(fx.home, ".nvm", "bin")
	out, err := runSh(t, sb, job, fx.sh, fmt.Sprintf(
		`echo edited > f.txt && echo state > %s/session.txt && mkdir -p %s/claude-config && echo login > %s/claude-config/login.json && PATH=%s:$PATH tool && pwd`,
		fx.state, fx.state, fx.state, tool))
	if err != nil {
		t.Fatalf("ordinary work failed: %v: %s", err, out)
	}
	if !strings.Contains(out, "tool-ok") || !strings.Contains(out, fx.wt) {
		t.Fatalf("tool or working folder missing from output: %q", out)
	}
	if got, _ := os.ReadFile(filepath.Join(fx.wt, "f.txt")); string(got) != "edited\n" {
		t.Fatalf("worktree edit did not reach the host: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(fx.state, "claude-config", "login.json")); string(got) != "login\n" {
		t.Fatalf("the Thread's config write did not reach the host: %q", got)
	}
	if out, err := runSh(t, sb, job, fx.sh, fmt.Sprintf(`echo x > %s/extra && echo LEAK`, tool)); strings.Contains(out, "LEAK") {
		t.Fatalf("the tool folder was writable: %v %q", err, out)
	}
	if out, _ := runSh(t, sb, job, fx.sh, fmt.Sprintf(`PATH=%s:$PATH cargotool | grep -q cargo-ok && echo ran`, filepath.Join(fx.home, ".cargo", "bin"))); !strings.Contains(out, "ran") {
		t.Fatalf("a cargo tool under ~/.cargo/bin did not run: %q", out)
	}
	if _, err := os.Stat(filepath.Join(fx.wt, ".git")); err != nil {
		t.Fatal("the worktree's .git file was removed on the host")
	}
	out, err = runSh(t, sb, job, fx.sh, fmt.Sprintf("cat %s/session.txt", fx.state))
	if err != nil || strings.TrimSpace(out) != "state" {
		t.Fatalf("the Thread's state did not persist for resume: %v %q", err, out)
	}
}

func TestSandboxStreamsLiveOutput(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := sb.Command(ctx, fx.job(), fx.sh, "-c", "echo first; sleep 30")
	cmd.Dir = fx.wt
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(pipe).ReadString('\n')
		line <- s
	}()
	select {
	case got := <-line:
		if strings.TrimSpace(got) != "first" {
			t.Fatalf("first live line = %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("output was not streamed before the program exited")
	}
	cancel()
	_ = cmd.Wait()
}

// TestSandboxStopKillsTheWholeTree starts two sleeps, stops the run, and checks that no sleep with those unique
// durations is left on the host.
func TestSandboxStopKillsTheWholeTree(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := sb.Command(ctx, fx.job(), fx.sh, "-c", "sleep 8642.1 & sleep 8642.2 & sleep 8642.3; echo done")
	cmd.Dir = fx.wt
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	cancel()
	_ = cmd.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for hostProcessWithArgument(t, "8642.") {
		if time.Now().After(deadline) {
			t.Fatal("a process from the stopped run is still running on the host")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// hostProcessWithArgument reports whether a process on the host has an argument containing text.
func hostProcessWithArgument(t *testing.T, text string) bool {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && strings.Contains(strings.ReplaceAll(string(raw), "\x00", " "), text) {
			return true
		}
	}
	return false
}

// TestSandboxAbstractSocketsAreVisible records a gap rather than a protection: the sandbox shares the host's network
// namespace, so a Unix socket in the abstract namespace is still listed for the agent. The name is listed in
// /proc/net/unix, which is how the probe checks visibility without a socket client. A change here means the docs
// must change too.
func TestSandboxAbstractSocketsAreVisible(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	name := fmt.Sprintf("factory-hostsandbox-%d", time.Now().UnixNano())
	listener, err := net.Listen("unix", "@"+name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	out, err := runSh(t, sb, fx.job(), fx.sh, fmt.Sprintf("grep -q %s /proc/net/unix && echo VISIBLE; true", name))
	if err != nil || !strings.Contains(out, "VISIBLE") {
		t.Fatalf("abstract socket is no longer visible (update the not-protected list in docs): err=%v out=%q", err, out)
	}
}
