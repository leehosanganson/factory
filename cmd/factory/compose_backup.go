package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/leehosanganson/factory/internal/stackbackup"
)

const (
	composeBackupUsage  = "usage: factory compose backup [--destination DIR] [--wait DURATION]"
	composeRestoreUsage = "usage: factory compose restore [--replace] BACKUP-FILE | --recover"
)

func runComposeBackup(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("compose backup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	destination := flags.String("destination", "", "folder for the backup file; ~/factory-backups when not given")
	wait := flags.Duration("wait", 10*time.Minute, "how long to wait for running jobs to finish")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *wait < 0 {
		return errors.New(composeBackupUsage)
	}
	if *destination == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("find your home folder, or pass --destination: %w", err)
		}
		*destination = filepath.Join(home, "factory-backups")
	}
	ctx, stop := foregroundContext()
	defer stop()
	file, err := stackbackup.Backup(ctx, stackbackup.BackupOptions{Dir: ".", Destination: *destination, Wait: *wait, Version: version, Out: out})
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("the backup was stopped before it finished, so nothing was saved: %w", err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, `Backup saved: %s
It holds passwords, saved AI keys and everything your team wrote. The file is NOT encrypted; only its permissions keep other people out. Keep every copy private.
Not saved: the coding agent's own login (Claude, Pi, Codex, OpenCode or Gemini). Sign in to it again after a restore.
`, file)
	return nil
}

func runComposeRestore(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("compose restore", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	replace := flags.Bool("replace", false, "restore over an existing Factory, whose data is set aside")
	recoverOnly := flags.Bool("recover", false, "undo or finish a restore that was interrupted")
	if err := flags.Parse(args); err != nil || *recoverOnly && (*replace || flags.NArg() != 0) || !*recoverOnly && flags.NArg() != 1 {
		return errors.New(composeRestoreUsage)
	}
	ctx, stop := foregroundContext()
	defer stop()
	if err := stackbackup.Restore(ctx, stackbackup.RestoreOptions{Dir: ".", Bundle: flags.Arg(0), Replace: *replace, RecoverOnly: *recoverOnly, Out: out}); err != nil || *recoverOnly {
		return err
	}
	fmt.Fprintln(out, `Restored. Start Factory with make up, and the options you usually give it. Plain docker compose up does not work until make up has run once.
Then sign in to your coding agent again (Claude, Pi, Codex, OpenCode or Gemini); its login is never in a backup.`)
	return nil
}
