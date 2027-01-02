package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// readHiddenLine reads one line. On a terminal it asks first, and what the person types does not show.
func readHiddenLine(in io.Reader, out io.Writer, prompt string) (string, error) {
	if file, ok := in.(*os.File); ok && isTerminal(file) {
		show, err := hideTyping(file)
		if err != nil {
			return "", err
		}
		defer func() {
			show()
			fmt.Fprintln(out)
		}()
		fmt.Fprint(out, prompt)
	}
	// Byte by byte, so that nothing after the line is taken from a script's input.
	var line strings.Builder
	for next := make([]byte, 1); line.Len() < 1024; {
		n, err := in.Read(next)
		if n == 1 && next[0] == '\n' || errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		line.Write(next[:n])
	}
	return strings.TrimSpace(line.String()), nil
}

// hideTyping stops a terminal from showing what is typed, until show is called or a signal ends the program.
func hideTyping(file *os.File) (show func(), err error) {
	fd := int(file.Fd())
	before, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return nil, err
	}
	hidden := *before
	hidden.Lflag &^= unix.ECHO
	stopped := make(chan os.Signal, 1)
	signal.Notify(stopped, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	if err := unix.IoctlSetTermios(fd, setTermios, &hidden); err != nil {
		signal.Stop(stopped)
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-stopped:
			_ = unix.IoctlSetTermios(fd, setTermios, before)
			os.Exit(130)
		case <-done:
		}
	}()
	return func() {
		signal.Stop(stopped)
		close(done)
		_ = unix.IoctlSetTermios(fd, setTermios, before)
	}, nil
}
