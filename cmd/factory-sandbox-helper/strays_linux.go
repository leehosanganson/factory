package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

const prSetChildSubreaper = 36

// becomeSubreaper makes the helper the parent of every process its children
// leave behind, however they detach, so stopStrays can find them all.
func becomeSubreaper() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		return errno
	}
	return nil
}

// stopStrays kills every child of the helper and waits for each, until none
// is left: processes that the agent or a check left running, which become the
// helper's children when their parent ends. The helper calls it only between
// its own commands, when no child of its own is running.
func stopStrays() error {
	for range 100 {
		children, err := childProcesses(os.Getpid())
		if err != nil || len(children) == 0 {
			return err
		}
		for _, pid := range children {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		for _, pid := range children {
			var status syscall.WaitStatus
			_, _ = syscall.Wait4(pid, &status, 0, nil)
		}
	}
	return errors.New("processes the agent left behind kept starting new ones")
}

// childProcesses lists the processes whose parent is parent.
func childProcesses(parent int) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var children []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue // it has already gone
		}
		// The command name, in parentheses, may hold any character; the
		// fields after it are the state and then the parent's ID.
		end := strings.LastIndexByte(string(stat), ')')
		fields := strings.Fields(string(stat[end+1:]))
		if end < 0 || len(fields) < 2 {
			continue
		}
		if ppid, err := strconv.Atoi(fields[1]); err == nil && ppid == parent {
			children = append(children, pid)
		}
	}
	return children, nil
}
