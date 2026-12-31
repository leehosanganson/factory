//go:build linux

package hostsandbox

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"
)

// launchPath is where the sandbox shows the Factory program itself. bubblewrap starts it there, and it closes what
// bubblewrap cannot close, the kernel's keys and abstract Unix sockets, and then becomes the agent or check.
const launchPath = "/.factory-launch"

const (
	launchClosed = "abstract-sockets-closed"
	launchOpen   = "abstract-sockets-open"
)

// Any program with this package can be the launch step, a test too, so it does not depend on the command line of Factory.
// It runs here because nothing else of the program may run first.
func init() {
	if len(os.Args) < 3 || os.Args[0] != launchPath {
		return
	}
	mode, lookup := strings.CutSuffix(os.Args[1], lookupSuffix)
	if mode != launchClosed && mode != launchOpen {
		return
	}
	fmt.Fprintln(os.Stderr, "host sandbox cannot start the program:", launch(mode == launchClosed, lookup, os.Args[2:]))
	os.Exit(126)
}

// launch replaces this process with command. What it closes holds for one thread, the one that becomes the program, and
// for every process that the program starts.
func launch(closeSockets, lookup bool, command []string) error {
	runtime.LockOSThread()
	const joinSessionKeyring = 1
	if _, _, errno := syscall.Syscall(syscall.SYS_KEYCTL, joinSessionKeyring, 0, 0); errno != 0 && errno != syscall.ENOSYS {
		return fmt.Errorf("new session keyring: %w", errno)
	}
	const setNoNewPrivileges = 38
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, setNoNewPrivileges, 1, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("no new privileges: %w", errno)
	}
	if closeSockets {
		if err := closeAbstractSockets(); err != nil {
			return fmt.Errorf("Landlock: %w", err)
		}
	}
	if err := denyKeyCalls(); err != nil {
		return fmt.Errorf("system call filter: %w", err)
	}
	if lookup {
		fmt.Print(programStatus(command[0], os.Getenv("PATH"), os.Getenv("PWD")))
		os.Exit(0)
	}
	path, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	return fmt.Errorf("%s: %w", path, syscall.Exec(path, command, os.Environ()))
}

// The Landlock calls have the same numbers on every processor. See the kernel's userspace-api/landlock documentation.
const (
	landlockCreateRuleset = 444
	landlockRestrictSelf  = 446
)

// closesAbstractSockets reports whether this kernel can keep a program from abstract Unix sockets made outside its
// sandbox: Landlock can since version 6 of its interface, in Linux 6.12.
func closesAbstractSockets() bool {
	const askVersion = 1
	version, _, errno := syscall.Syscall(landlockCreateRuleset, 0, 0, askVersion)
	return errno == 0 && version >= 6
}

func closeAbstractSockets() error {
	const scopeAbstractUnixSocket = 1
	rules := struct{ files, network, scoped uint64 }{scoped: scopeAbstractUnixSocket}
	fd, _, errno := syscall.Syscall(landlockCreateRuleset, uintptr(unsafe.Pointer(&rules)), unsafe.Sizeof(rules), 0)
	if errno != 0 {
		return errno
	}
	defer syscall.Close(int(fd))
	if _, _, errno := syscall.Syscall(landlockRestrictSelf, fd, 0, 0); errno != 0 {
		return errno
	}
	return nil
}

// keyCalls are the numbers of add_key, request_key and keyctl for each kind of program a Linux machine may run, by the
// number the kernel's audit.h gives that kind.
var keyCalls = []struct {
	kind  uint32
	calls []uint32
}{
	{0xC000003E, []uint32{248, 249, 250, 1<<30 + 248, 1<<30 + 249, 1<<30 + 250}}, // x86-64, and x32 with its own bit
	{0x40000003, []uint32{286, 287, 288}},                                        // 32-bit x86
	{0xC00000B7, []uint32{217, 218, 219}},                                        // 64-bit ARM
	{0x40000028, []uint32{309, 310, 311}},                                        // 32-bit ARM
}

// denyKeyCalls makes the kernel's key calls fail as if the kernel had none. A new session keyring is not enough: the
// keyring of the user can still be found by its number and opened.
func denyKeyCalls() error {
	const (
		load       = syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS
		equal      = syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K
		give       = syscall.BPF_RET | syscall.BPF_K
		callNumber = 0
		callKind   = 4
		allow      = 0x7fff0000
		fail       = 0x00050000 | uint32(syscall.ENOSYS)
	)
	filter := []syscall.SockFilter{{Code: load, K: callKind}}
	for _, k := range keyCalls {
		// Each part ends in an answer, so a program of another kind skips it as a whole.
		filter = append(filter, syscall.SockFilter{Code: equal, K: k.kind, Jf: uint8(len(k.calls) + 3)}, syscall.SockFilter{Code: load, K: callNumber})
		for i, call := range k.calls {
			filter = append(filter, syscall.SockFilter{Code: equal, K: call, Jt: uint8(len(k.calls) - i)})
		}
		filter = append(filter, syscall.SockFilter{Code: give, K: allow}, syscall.SockFilter{Code: give, K: fail})
	}
	filter = append(filter, syscall.SockFilter{Code: give, K: allow})
	program := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	const setSeccomp, filterMode = 22, 2
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, setSeccomp, filterMode, uintptr(unsafe.Pointer(&program))); errno != 0 {
		return errno
	}
	return nil
}

// refuseOpenDesktop refuses to run a program while an X server listens on an abstract socket that this kernel cannot
// close: such a server often takes any program of the same user, which could then type into that user's windows.
func refuseOpenDesktop(socketList string) error {
	file, err := os.Open(socketList)
	if err != nil {
		return fmt.Errorf("the sandbox cannot tell whether a desktop is open to agents: %w", err)
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		if fields := strings.Fields(lines.Text()); slices.ContainsFunc(fields, func(f string) bool { return strings.HasPrefix(f, "@/tmp/.X11-unix/") }) {
			return errors.New("a desktop (an X server on an abstract Unix socket) runs on this machine, and this kernel cannot close it to agents, so an agent could type into its windows: use Linux 6.12 or later with Landlock on, or run the Worker where no desktop runs")
		}
	}
	return lines.Err()
}
