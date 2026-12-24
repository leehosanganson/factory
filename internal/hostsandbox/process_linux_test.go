//go:build linux

package hostsandbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// The Worker reads the job's files after a command, so nothing in the sandbox may still write then.
func TestNothingRunsOnAfterACommand(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	file := filepath.Join(fx.wt, "log")
	size := func() int64 {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	// The gap is short, so one try proves little.
	for range 30 {
		out, err := runSh(t, sb, fx.job(), fx.sh, "for i in 1 2 3 4 5 6; do setsid sh -c 'while :; do echo more >> log; done' >/dev/null 2>&1 & done; until test -s log; do :; done")
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		before := size()
		for range 200 {
			runtime.Gosched()
			if now := size(); now != before {
				t.Fatalf("a background process still wrote after the command: %d bytes, then %d", before, now)
			}
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
}

// A program that may trace the sandbox's first process could take it out of the process group and make it ignore the
// death of its parent. Here both are off from the start, and a stop must still end everything before Wait returns.
func TestStopNeedsNeitherTheGroupNorTheParentDeathSignal(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	duration := fmt.Sprintf("8644.%d", os.Getpid())
	cmd := sb.Command(ctx, fx.job(), fx.sh, "-c", "setsid sleep "+duration+" & sleep "+duration+"; true")
	cmd.options = slices.DeleteFunc(cmd.options, func(option string) bool { return option == "--die-with-parent" })
	cmd.Cancel = func() error { return cmd.Process.Kill() } // bubblewrap alone, not its group
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the program did not start", func() bool { return hostProcess(t, "sleep "+duration) != 0 })
	cancel()
	_ = cmd.Wait()
	if pid := hostProcess(t, "sleep "+duration); pid != 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("a program of the stopped run is still running on the host")
	}
}

// The program gets no pipe of the Worker and no file that the Worker got from its own parent, and it cannot read the names
// of protected paths from a command line.
func TestSandboxLeavesNoTraceOfItsSetup(t *testing.T) {
	fx := newFixture(t)
	// A parent leaves files like this one: open in every program that the Worker starts. The pipes to bubblewrap take
	// the lowest numbers.
	const inherited = 100
	if err := syscall.Dup3(1, inherited, 0); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(inherited)
	fx.cfg.Protected = append(fx.cfg.Protected, "/srv/name-of-another-project")
	fx.cfg.ReadOnly = []string{fx.other}
	// No redirection here: some shells keep a file of their own open for it.
	out, err := runSh(t, openSandbox(t, fx.cfg), fx.job(), fx.sh, "ls -m /proc/$$/fd; cat /proc/[0-9]*/cmdline | tr '\\0' ' '")
	files, commands, _ := strings.Cut(out, "\n")
	if err != nil || files != "0, 1, 2" {
		t.Errorf("open files %q, %v", files, err)
	}
	if !strings.Contains(commands, "bwrap") || strings.Contains(commands, fx.other) || strings.Contains(commands, "name-of-another-project") {
		t.Errorf("command lines %q", commands)
	}
}

// TestSandboxProbe is no test: other tests run this binary inside the sandbox, through the launch step's own file.
func TestSandboxProbe(t *testing.T) {
	var number [2]int
	for i, text := range strings.Split(os.Getenv("FACTORY_PROBE_KEYRINGS"), ",") {
		if number[i%2], _ = strconv.Atoi(text); number[i%2] == 0 {
			continue
		}
		// Taking a keyring into one's own is how a process gets at the keys of a keyring that it can only name.
		_, link := keyctl(8, number[i%2], -3, 0)
		fmt.Printf("keyring %d: link %v\n", i, link)
	}
	for _, text := range strings.Split(os.Getenv("FACTORY_PROBE_KEYS"), ",") {
		if key, _ := strconv.Atoi(text); key != 0 {
			fmt.Println(readKey(key))
		}
	}
	if address := os.Getenv("FACTORY_PROBE_SOCKET"); address != "" {
		if conn, err := net.Dial("unix", address); err == nil {
			data, _ := io.ReadAll(conn)
			fmt.Printf("%s\n", data)
		} else {
			fmt.Println(err)
		}
		own, err := net.Listen("unix", address+"-own")
		if err != nil {
			t.Fatal(err)
		}
		conn, err := net.Dial("unix", address+"-own")
		if err != nil {
			t.Fatalf("the program cannot use an abstract socket of its own: %v", err)
		}
		conn.Close()
		own.Close()
	}
	fmt.Println("probe done")
}

func runProbe(t *testing.T, sb *Sandbox, job Job, env ...string) string {
	t.Helper()
	cmd := sb.Command(context.Background(), job, launchPath, "-test.v", "-test.run", "^TestSandboxProbe$")
	cmd.Dir, cmd.Env = job.WorkDir, env
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "probe done") {
		t.Fatalf("probe: %v: %s", err, out)
	}
	return string(out)
}

func keyctl(call, a, b, c int) (int, error) {
	result, _, errno := syscall.Syscall6(syscall.SYS_KEYCTL, uintptr(call), uintptr(a), uintptr(b), uintptr(c), 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(result), nil
}

func addKey(t *testing.T, name string, keyring int) int {
	t.Helper()
	kind, description, secret := []byte("user\x00"), []byte(name+"\x00"), []byte("SECRET-"+name)
	key, _, errno := syscall.Syscall6(syscall.SYS_ADD_KEY, uintptr(unsafe.Pointer(&kind[0])), uintptr(unsafe.Pointer(&description[0])), uintptr(unsafe.Pointer(&secret[0])), uintptr(len(secret)), uintptr(keyring), 0)
	if errno != 0 {
		t.Skipf("this machine cannot store a key: %v", errno)
	}
	return int(key)
}

func readKey(key int) string {
	data := make([]byte, 64)
	size, _, errno := syscall.Syscall6(syscall.SYS_KEYCTL, 11, uintptr(key), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, 0)
	if errno != 0 {
		return errno.Error()
	}
	return string(data[:size])
}

// The kernel keeps keys for a session and for a user. The program must reach neither the Worker's session nor its user.
func TestSandboxCannotReadTheKernelsKeys(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	// The new session keyring is this thread's alone. The thread ends with the test, as it stays locked.
	runtime.LockOSThread()
	const newSession, idOf, unlink, session, user = 1, 0, 9, -3, -4
	if _, err := keyctl(newSession, 0, 0, 0); err != nil {
		t.Skipf("this machine has no kernel keyrings: %v", err)
	}
	inSession := addKey(t, "session", session)
	inUser := addKey(t, fmt.Sprintf("factory-test-%d", os.Getpid()), user)
	defer keyctl(unlink, inUser, user, 0)
	if got := readKey(inSession); got != "SECRET-session" {
		t.Fatalf("the Worker cannot read its own key: %s", got)
	}
	sessionRing, _ := keyctl(idOf, session, 0, 0)
	userRing, _ := keyctl(idOf, user, 0, 0)
	out := runProbe(t, sb, fx.job(), fmt.Sprintf("FACTORY_PROBE_KEYRINGS=%d,%d", sessionRing, userRing), fmt.Sprintf("FACTORY_PROBE_KEYS=%d,%d", inSession, inUser))
	if strings.Contains(out, "SECRET") {
		t.Fatalf("a key was readable in the sandbox:\n%s", out)
	}
}

// An X server on an abstract socket often takes any program of the same user, which could then type into a terminal.
func TestSandboxCannotReachAnAbstractSocket(t *testing.T) {
	fx := newFixture(t)
	sb := openSandbox(t, fx.cfg)
	address := fmt.Sprintf("@factory-hostsandbox-%d", os.Getpid())
	listener, err := net.Listen("unix", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, "SECRET-SOCKET")
			conn.Close()
		}
	}()
	if sb.socketsClosed {
		if out := runProbe(t, sb, fx.job(), "FACTORY_PROBE_SOCKET="+address); strings.Contains(out, "SECRET") {
			t.Errorf("an abstract socket was reachable:\n%s", out)
		}
	} else {
		t.Log("this kernel cannot close abstract sockets")
	}

	// An older kernel cannot close them, so a desktop stops the Worker there, and only a desktop.
	old := *sb
	old.socketsClosed = false
	old.socketList = writeFile(t, filepath.Join(fx.home, "sockets"), "Num RefCount Protocol Flags Type St Inode Path\n0: 2 0 00010000 0001 01 9 @other\n")
	if out := runProbe(t, &old, fx.job(), "FACTORY_PROBE_SOCKET="+address); !strings.Contains(out, "SECRET") || !old.AbstractSocketsOpen() {
		t.Errorf("the probe does not see an open socket:\n%s", out)
	}
	writeFile(t, old.socketList, "0: 2 0 00010000 0001 01 9 @/tmp/.X11-unix/X0\n")
	if _, err := runSh(t, &old, fx.job(), fx.sh, "true"); err == nil || !strings.Contains(err.Error(), "desktop") || !strings.Contains(err.Error(), "Linux 6.12") {
		t.Errorf("a desktop did not stop the run: %v", err)
	}
	// The Worker must not start with advice about AppArmor, which has no part in this.
	if err := old.probe(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "desktop") || strings.Contains(err.Error(), "AppArmor") {
		t.Errorf("the check at the start does not give the reason: %v", err)
	}
	old.socketList = filepath.Join(fx.home, "missing")
	if _, err := runSh(t, &old, fx.job(), fx.sh, "true"); err == nil {
		t.Error("a missing socket list did not stop the run")
	}
}

// A stand-in for bubblewrap that fails as on Ubuntu, where AppArmor stops it.
func TestTheCheckAtTheStartSaysHowToAllowBubblewrap(t *testing.T) {
	fx := newFixture(t)
	sb := *openSandbox(t, fx.cfg)
	sb.bwrap = writeFile(t, filepath.Join(fx.home, "bwrap"), "#!/bin/sh\necho 'bwrap: setting up uid map: Permission denied' >&2\nexit 1\n")
	if err := os.Chmod(sb.bwrap, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := sb.probe(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "uid map") || !strings.Contains(err.Error(), "AppArmor") {
		t.Errorf("the check does not say what to do: %v", err)
	}
}
