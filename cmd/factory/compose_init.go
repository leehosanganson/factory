package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/leehosanganson/factory/internal/localstack"
)

const composeInitUsage = "usage: factory compose init [--runtime-dir DIR] [--env-file FILE] [--pi-dir DIR]"

func runCompose(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "init" {
		return fmt.Errorf("%s", composeInitUsage)
	}
	flags := flag.NewFlagSet("compose init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	runtimeDir := flags.String("runtime-dir", ".local/factory-runtime", "private runtime directory")
	envFile := flags.String("env-file", ".env", "Compose environment file")
	piDir := flags.String("pi-dir", "", "Pi agent directory to copy auth.json and models.json from")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("%s", composeInitUsage)
	}
	absolute, err := filepath.Abs(*runtimeDir)
	if err != nil {
		return err
	}
	report, err := localstack.Init(localstack.Options{
		RuntimeDir: absolute,
		EnvFile:    *envFile,
		PiDir:      *piDir,
		UID:        os.Getuid(),
		GID:        os.Getgid(),
	})
	if err != nil {
		return err
	}
	for _, path := range report.Created {
		fmt.Fprintf(out, "created %s\n", path)
	}
	fmt.Fprintf(out, "kept %d existing file(s)\n", len(report.Kept))
	for _, warning := range report.Warnings {
		fmt.Fprintf(out, "warning: %s\n", warning)
	}
	if _, err := os.Stat(filepath.Join(absolute, "pi", "auth.json")); err != nil {
		fmt.Fprintln(out, "note: no Pi credentials yet; rerun with --pi-dir to let the Worker run tasks")
	}
	return nil
}
