package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/leehosanganson/factory/internal/launcher"
)

const installUsage = "usage: factory install [--share NAME] [--public] [--sandbox on|off] [--harness NAME]"

func installedAction(action string) bool {
	switch action {
	case "status", "stop", "logs", "uninstall", "upgrade", "rollback":
		return true
	}
	return false
}

func runInstalledServer(action string, args []string, out io.Writer) error {
	var options launcher.InstallFlags
	if action == "install" {
		flags := flag.NewFlagSet("install", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.StringVar(&options.Share, "share", "", "DNS name or off")
		flags.BoolVar(&options.Public, "public", false, "use public HTTPS")
		flags.StringVar(&options.Sandbox, "sandbox", "", "on or off")
		flags.StringVar(&options.Harness, "harness", "", "coding agent")
		if flags.Parse(args) != nil || flags.NArg() != 0 {
			return fmt.Errorf("%s", installUsage)
		}
		empty := false
		flags.Visit(func(f *flag.Flag) {
			if f.Value.String() == "" {
				empty = true
			}
		})
		if empty {
			return fmt.Errorf("%s", installUsage)
		}
	} else if action == "rollback" && len(args) == 1 && args[0] == "--yes" {
		options.Yes = true
	} else if len(args) != 0 {
		return fmt.Errorf("usage: factory server %s", action)
	}
	ctx, stop := foregroundContext()
	defer stop()
	return launcher.Server(ctx, action, version, options, out)
}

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
