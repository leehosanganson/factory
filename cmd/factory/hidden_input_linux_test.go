package main

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// What a person types or pastes on a real terminal does not show, and afterwards the terminal is as it was.
func TestTheCodeDoesNotShowOnATerminal(t *testing.T) {
	screen, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip("no terminal:", err)
	}
	defer screen.Close()
	number, err := unix.IoctlGetInt(int(screen.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(int(screen.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	terminal, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	shown := make(chan byte, 4096)
	go func() {
		for next := make([]byte, 1); ; {
			if n, err := screen.Read(next); n == 0 || err != nil {
				return
			}
			shown <- next[0]
		}
	}()
	until := func(end string) string {
		t.Helper()
		var seen bytes.Buffer
		for late := time.After(20 * time.Second); !strings.HasSuffix(seen.String(), end); {
			select {
			case next := <-shown:
				seen.WriteByte(next)
			case <-late:
				t.Fatalf("waited for %q, seen %q", end, seen.String())
			}
		}
		return seen.String()
	}
	read := make(chan string, 1)
	go func() {
		line, err := readHiddenLine(terminal, terminal, "Code: ")
		if err != nil {
			line = err.Error()
		}
		read <- line
	}()
	until("Code: ")
	if _, err := screen.WriteString(testJoinCode + "\n"); err != nil {
		t.Fatal(err)
	}
	if got := <-read; got != testJoinCode {
		t.Errorf("read %q", got)
	}
	if seen := until("\n"); strings.Contains(seen, "K7QM") {
		t.Errorf("the screen shows %q", seen)
	}
	if state, err := unix.IoctlGetTermios(int(terminal.Fd()), getTermios); err != nil || state.Lflag&unix.ECHO == 0 {
		t.Errorf("typing stays hidden: %v", err)
	}
}
