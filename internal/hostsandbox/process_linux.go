//go:build linux

package hostsandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// startSandbox starts bubblewrap with three pipes: its options, the ID of the sandbox's first process, and a byte that
// lets the program begin.
func (c *Cmd) startSandbox() (err error) {
	if err := closeInheritedFiles(); err != nil {
		return err
	}
	var pipes [6]*os.File
	defer func() {
		for _, file := range pipes {
			if file != nil {
				_ = file.Close()
			}
		}
	}()
	for i := 0; i < len(pipes); i += 2 {
		if pipes[i], pipes[i+1], err = os.Pipe(); err != nil {
			return err
		}
	}
	optionsIn, options, info, infoOut, beginIn, begin := pipes[0], pipes[1], pipes[2], pipes[3], pipes[4], pipes[5]
	c.ExtraFiles = []*os.File{optionsIn, infoOut, beginIn} // 3, 4 and 5 in bubblewrap
	if err := c.Cmd.Start(); err != nil {
		return err
	}
	for _, file := range c.ExtraFiles {
		_ = file.Close()
	}
	// A failed write shows as a missing process ID below.
	_, _ = options.WriteString(strings.Join(c.options, "\x00") + "\x00")
	_ = options.Close()
	var sandbox struct {
		ChildPID int `json:"child-pid"`
	}
	err = json.NewDecoder(info).Decode(&sandbox)
	if err == nil {
		err = c.holdFirst(sandbox.ChildPID)
	}
	if err == nil {
		_, err = begin.Write([]byte{1})
	}
	if err != nil {
		// Before the pipes close: bubblewrap would take that as the sign to begin.
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		return fmt.Errorf("host sandbox did not start: %w", errors.Join(c.Wait(), err))
	}
	return nil
}

// closeInheritedFiles keeps open files that the Worker got from the program that started it out of the sandbox. Go opens
// its own files that way already, but bubblewrap passes on every other file it gets.
func closeInheritedFiles() error {
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return fmt.Errorf("list the open files of the Worker: %w", err)
	}
	for _, file := range files {
		if fd, err := strconv.Atoi(file.Name()); err == nil && fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
	return nil
}

// holdFirst takes a handle of the sandbox's first process. Unlike its ID, a handle never names another process later.
func (c *Cmd) holdFirst(pid int) error {
	first, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := first.WithHandle(func(uintptr) {}); err != nil {
		return fmt.Errorf("the sandbox needs process handles (Linux 5.4 or later): %w", err)
	}
	c.first.Store(first)
	return nil
}

// endFirst kills the sandbox's first process and waits until it is gone. The kernel ends every other process of the
// sandbox before that.
func (c *Cmd) endFirst() {
	first := c.first.Swap(nil)
	if first == nil {
		return
	}
	defer first.Release()
	_ = first.Kill()
	_ = first.WithHandle(func(handle uintptr) {
		const pollIn = 1
		poll := struct {
			fd              int32
			events, revents int16
		}{fd: int32(handle), events: pollIn}
		for {
			if _, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&poll)), 1, 0, 0, 0, 0); errno != syscall.EINTR {
				return
			}
		}
	})
}
