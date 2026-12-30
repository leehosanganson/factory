//go:build linux

package hostsandbox

import (
	"bufio"
	"context"
	"fmt"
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

func TestTicketStepReadOnlyWorktree(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, Config{Home: fx.home})
	out, err := runSh(t, sb.ReadOnlyWorktree(), fx.job(), fx.sh, fmt.Sprintf("echo state > %s/session && ! touch changed", fx.state))
	if err != nil {
		t.Fatalf("check: %v %s", err, out)
	}
	if _, err := runSh(t, sb, fx.job(), fx.sh, "touch changed"); err != nil {
		t.Fatal(err)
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

// TestSandboxStopKillsTheWholeTree stops a run the way the Worker does, by its process group, and checks that no program
// it started is left on the host, not even one that left the group.
func TestSandboxStopKillsTheWholeTree(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The duration names this test process, so another run on the same machine is not mistaken for this one.
	duration := fmt.Sprintf("8642.%d", os.Getpid())
	cmd := sb.Command(ctx, fx.job(), fx.sh, "-c", strings.ReplaceAll("setsid sleep N1 & sleep N2 & sleep N3; echo done", "N", duration))
	cmd.Dir = fx.wt
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for _, last := range []string{"1", "2", "3"} {
		waitFor(t, "a program did not start", func() bool { return hostProcess(t, "sleep "+duration+last) != 0 })
	}

	// The program is in the group the Worker kills, so a stop reaches it at any moment of its start. The group has its
	// own session, so the program cannot type into the Worker's terminal.
	group, session := groupAndSession(t, hostProcess(t, "sleep "+duration+"3"))
	if group != cmd.Process.Pid || session != cmd.Process.Pid {
		t.Errorf("program has group %d and session %d, want %d for both", group, session, cmd.Process.Pid)
	}

	cancel()
	_ = cmd.Wait()
	waitFor(t, "a program of the stopped run is still running on the host", func() bool { return hostProcess(t, "sleep "+duration) == 0 })
}

// An agent must not run on unwatched when the Worker is killed. A second process of this test stands in for the Worker.
func TestSandboxEndsWhenTheWorkerIsKilled(t *testing.T) {
	if work, state := os.Getenv("FACTORY_WORKER_WORK"), os.Getenv("FACTORY_WORKER_STATE"); work != "" {
		_, _ = runSh(t, openSandbox(t, Config{Home: t.TempDir()}), Job{WorkDir: work, StateDir: state}, "sh", os.Getenv("FACTORY_WORKER_SCRIPT"))
		return
	}
	fx := newFixture(t)
	openSandbox(t, fx.cfg)
	duration := fmt.Sprintf("8643.%d", os.Getpid())
	worker := exec.Command(os.Args[0], "-test.run", "^TestSandboxEndsWhenTheWorkerIsKilled$")
	worker.Env = append(os.Environ(), "FACTORY_WORKER_WORK="+fx.wt, "FACTORY_WORKER_STATE="+fx.state, "FACTORY_WORKER_SCRIPT=sleep "+duration+"; true")
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the program did not start", func() bool { return hostProcess(t, "sleep "+duration) != 0 })
	_ = worker.Process.Kill()
	_ = worker.Wait()
	waitFor(t, "the program is still running after its Worker was killed", func() bool { return hostProcess(t, "sleep "+duration) == 0 })
}

func waitFor(t *testing.T, failure string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(failure)
		}
	}
}

// hostProcess is the ID of a process on the host whose command line starts with text, or 0.
func hostProcess(t *testing.T, text string) int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && strings.HasPrefix(strings.ReplaceAll(string(raw), "\x00", " "), text) {
			return pid
		}
	}
	return 0
}

// groupAndSession reads the fifth and sixth fields of a process's stat file.
func groupAndSession(t *testing.T, pid int) (group, session int) {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	group, _ = strconv.Atoi(fields[2])
	session, _ = strconv.Atoi(fields[3])
	return group, session
}

// A protected path can sit inside a folder that is mounted, such as a config file beside the agent program. It must be
// hidden there too: a file, a folder, the target of a link, and a path created after the Worker started.
func TestProtectedPathsInsideAMountedFolderAreHidden(t *testing.T) {
	fx := newFixture(t)
	bin := filepath.Join(fx.home, ".local", "bin")
	secret := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("SECRET-IN-MOUNTED-FOLDER\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file := secret(filepath.Join(bin, "worker", "worker.json"))
	inFolder := secret(filepath.Join(bin, "worker", "threads", "state.jsonl"))
	target := secret(filepath.Join(bin, "linked", "target"))
	link := filepath.Join(fx.worker, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(bin, "worker", "later")
	paths := []string{file, inFolder, target, later}
	script := "cat " + strings.Join(paths, " ") + "; true"

	hidden := openSandbox(t, Config{Home: fx.home, Protected: []string{file, filepath.Dir(inFolder), link, later}})
	exposed := openSandbox(t, Config{Home: fx.home})
	secret(later)
	if out, _ := runSh(t, hidden, fx.job(), fx.sh, script); strings.Contains(out, "SECRET") {
		t.Fatalf("a protected path was readable: %q", out)
	}
	if out, _ := runSh(t, exposed, fx.job(), fx.sh, script); strings.Count(out, "SECRET") != len(paths) {
		t.Fatalf("the probe does not see the paths when they are not protected: %q", out)
	}
}

// Only the programs of a tool folder are mounted, not the settings beside them.
func TestSettingsBesideToolsAreHidden(t *testing.T) {
	fx := newFixture(t)
	tool, npmrc := filepath.Join(fx.home, ".npm-global", "bin", "tool"), filepath.Join(fx.home, ".npm-global", "etc", "npmrc")
	for path, content := range map[string]string{tool: "#!/bin/sh\necho tool-ok\n", npmrc: "SECRET-NPM-TOKEN\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := runSh(t, openSandbox(t, fx.cfg), fx.job(), fx.sh, tool+"; cat "+npmrc)
	if !strings.Contains(out, "tool-ok") || strings.Contains(out, "SECRET") {
		t.Fatalf("output = %q, want the tool's output and no npm token", out)
	}
}

// The folder of the agent program is mounted, so a program must not be able to name a folder that shows more than tools.
func TestProgramFolderNeverShowsTheHomeFolderOrAnotherProject(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	inHome, linked := filepath.Join(fx.home, "agent"), filepath.Join(fx.main, "agent")
	inOther, inWorktree := filepath.Join(fx.other, "agent"), filepath.Join(fx.wt, "agent")
	for program, reads := range map[string]string{inHome: filepath.Join(fx.home, ".ssh", "id_test"), inOther: filepath.Join(fx.other, "secret.txt")} {
		if err := os.WriteFile(program, []byte("#!/bin/sh\ncat "+reads+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{linked: inHome, inWorktree: inOther} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for name, exe := range map[string]string{"in the home folder": inHome, "a link into the home folder": linked, "a link the agent made to another project": inWorktree} {
		t.Run(name, func(t *testing.T) {
			out, err := sb.Command(context.Background(), Job{WorkDir: fx.wt, StateDir: fx.state, Executable: exe}, exe).CombinedOutput()
			if err == nil || strings.Contains(string(out), "SECRET") {
				t.Fatalf("program ran: %q %v", out, err)
			}
		})
	}
}

func TestSandboxRunsAProgramOfTheWorktree(t *testing.T) {
	fx := newFixture(t)
	if err := os.WriteFile(filepath.Join(fx.wt, "check.sh"), []byte("#!/bin/sh\necho check-ok\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := openSandbox(t, fx.cfg).Command(context.Background(), Job{WorkDir: fx.wt, StateDir: fx.state}, "./check.sh")
	cmd.Dir = fx.wt
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "check-ok\n" {
		t.Fatalf("check = %q, %v", out, err)
	}
}

// Checks name the worktree as a writable folder a second time. Its .git entry must stay hidden.
func TestGitEntryStaysHiddenWhenTheWorktreeIsMountedAgain(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	for name, job := range map[string]Job{
		"state folder": {WorkDir: fx.wt, StateDir: fx.wt},
		"writable":     {WorkDir: fx.wt, StateDir: fx.state, ReadWrite: []string{fx.wt}},
		"readable":     {WorkDir: fx.wt, StateDir: fx.state, ReadOnly: []string{fx.wt}},
	} {
		if out, _ := runSh(t, sb, job, fx.sh, "cat .git; echo ran"); strings.Contains(out, "gitdir") || !strings.Contains(out, "ran") {
			t.Fatalf("%s: .git shows %q", name, out)
		}
	}
}

func TestRootWorkerIsRefused(t *testing.T) {
	if err := refuseRoot(0); err == nil || !strings.Contains(err.Error(), "ordinary user") {
		t.Fatalf("root was not refused with what to do: %v", err)
	}
	if err := refuseRoot(1000); err != nil {
		t.Fatal(err)
	}
}

func TestHideGitEntryKeepsMainCheckoutOut(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /main/.git/worktrees/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	argv := hideGitEntry(nil, dir)
	want := []string{"--ro-bind", "/dev/null", filepath.Join(dir, ".git")}
	if strings.Join(argv, " ") != strings.Join(want, " ") {
		t.Fatalf("file .git argv = %v, want %v", argv, want)
	}
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	argv = hideGitEntry(nil, dir)
	if strings.Join(argv, " ") != "--tmpfs "+filepath.Join(dir, ".git") {
		t.Fatalf("folder .git argv = %v, want an empty tmpfs", argv)
	}
}

func TestSandboxTurnsOffBuildVCSStamping(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, Config{Home: fx.home})
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"no GOFLAGS":        {[]string{"PATH=" + os.Getenv("PATH")}, "-buildvcs=false"},
		"keeps other flags": {[]string{"PATH=" + os.Getenv("PATH"), "GOFLAGS=-mod=mod"}, "-mod=mod -buildvcs=false"},
	} {
		var out strings.Builder
		cmd := sb.Command(context.Background(), fx.job(), fx.sh, "-c", `printf %s "$GOFLAGS"`)
		cmd.Dir, cmd.Env, cmd.Stdout = fx.wt, tc.env, &out
		if err := cmd.Run(); err != nil || out.String() != tc.want {
			t.Fatalf("%s: GOFLAGS = %q, %v; want %q", name, out.String(), err, tc.want)
		}
	}
}

func TestGitHistoryMounts(t *testing.T) {
	work := t.TempDir()
	git := filepath.Join(work, ".git")
	for _, name := range []string{"HEAD", "index", "packed-refs", "shallow", "refs/heads/main", "objects/ab/blob", "objects/pack/data", "objects/info/alternates", "config", "hooks/check", "commondir", "gitdir"} {
		path := filepath.Join(git, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(git, "factory-history")
	if err := os.Symlink("HEAD", marker); err != nil {
		t.Fatal(err)
	}
	if got := hideGitEntry(nil, work); strings.Join(got, " ") != "--tmpfs "+git {
		t.Fatalf("symlink enabled history: %v", got)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(git, "objects", "cd")); err != nil {
		t.Fatal(err)
	}
	want := []string{"--tmpfs", git}
	for _, name := range []string{"HEAD", "index", "packed-refs", "shallow", "refs", "objects/ab", "objects/pack"} {
		path := filepath.Join(git, name)
		want = append(want, "--ro-bind", path, path)
	}
	want = append(want, "--remount-ro", git)
	if got := hideGitEntry(nil, work); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("history mounts = %v, want %v", got, want)
	}
}

func TestSandboxGitHistory(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	if err := os.Remove(filepath.Join(fx.wt, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init"}, {"add", "f.txt"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "initial"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = fx.wt
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + fx.home}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(fx.wt, ".git", "factory-history"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, job := range []Job{fx.job(), {WorkDir: fx.wt, StateDir: fx.state}} {
		out, err := runSh(t, sb, job, fx.sh, `set -e
			echo changed > f.txt
			test "$(git log -1 --format=%s)" = initial
			base=$(git merge-base refs/remotes/origin/main HEAD)
			test "$(git diff --no-renames --name-only "$base" --)" = f.txt
			test ! -e .git/config
			test ! -e .git/hooks
			for path in .git/config .git/HEAD .git/index .git/refs/new .git/objects/new; do
				if echo bad > "$path"; then exit 1; fi
			done`)
		if err != nil {
			t.Fatalf("history for %q: %v: %s", job.Executable, err, out)
		}
	}
}
