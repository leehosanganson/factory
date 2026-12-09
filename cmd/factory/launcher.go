package main

import (
	"fmt"
	"io"
	"os"

	"github.com/leehosanganson/factory/internal/launcher"
)

// runLauncher handles factory start, stop and status. They never read a
// terminal, so they work the same from a double-click.
func runLauncher(command string, args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: factory %s", command)
	}
	options, err := launcher.OptionsFromEnv(os.Getenv, version)
	if err != nil {
		return err
	}
	options.Out = out
	ctx, stop := foregroundContext()
	defer stop()
	switch command {
	case "start":
		return launcher.Start(ctx, options)
	case "stop":
		return launcher.Stop(ctx, options)
	default:
		return launcher.Status(ctx, options)
	}
}

// runDoubleClick is the no-argument route without a terminal. It serves the
// status page in the browser, so the person sees progress and problems there
// rather than in output nobody reads.
func runDoubleClick(out io.Writer) error {
	options, err := launcher.OptionsFromEnv(os.Getenv, version)
	if err != nil {
		return err
	}
	options.Out = out
	ctx, stop := foregroundContext()
	defer stop()
	return runStatusPage(ctx, options)
}

// runStatusPage is a variable so tests can check the routing without serving a page.
var runStatusPage = launcher.RunStatusPage

// launcherByDefault reports whether a run with no arguments is a double-click:
// both standard streams are files that are not terminals, and no container
// image role is set. A terminal keeps the interactive default.
func launcherByDefault(in io.Reader, out io.Writer) bool {
	if os.Getenv("FACTORY_IMAGE_ROLE") != "" {
		return false
	}
	inFile, inOK := in.(*os.File)
	outFile, outOK := out.(*os.File)
	if !inOK || !outOK {
		return false
	}
	return !isTerminal(inFile) && !isTerminal(outFile)
}
