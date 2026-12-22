package stackbackup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/localstack"
)

// RestoreOptions selects the backup and the stack it goes into.
type RestoreOptions struct {
	Dir    string
	Bundle string
	// Replace allows a restore over a stack that already has data. The old data
	// is set aside, not deleted.
	Replace bool
	Out     io.Writer

	docker dockerRunner
	now    func() time.Time
}

// Restore checks a backup and puts it in place. It leaves the stack stopped,
// because starting it may first need images built. A failure at any point
// leaves the data that was there as it was.
func Restore(ctx context.Context, options RestoreOptions) (err error) {
	if options.docker == nil {
		options.docker = runDocker
	}
	if options.now == nil {
		options.now = time.Now
	}
	maxSchema, err := restjobs.PostgresSchemaVersion()
	if err != nil {
		return err
	}
	s, err := openStack(options.Dir, options.docker)
	if err != nil {
		return err
	}
	runtimeDir, earlierProjects := s.runtimeDir(), s.projectsDir()
	if err := s.resolve(ctx); err != nil {
		return err
	}
	hasDatabase, err := s.volumeExists(ctx, s.databaseVolume)
	if err != nil {
		return err
	}
	hasTLS, err := s.volumeExists(ctx, s.tlsVolume)
	if err != nil {
		return err
	}
	hasEnv, err := present(s.envFile)
	if err != nil {
		return err
	}
	hasRuntime, err := present(runtimeDir)
	if err != nil {
		return err
	}
	if hasRuntime && !options.Replace {
		if entries, err := os.ReadDir(runtimeDir); err == nil && len(entries) == 0 {
			hasRuntime = false
		}
	}
	var found []string
	for _, item := range []struct {
		exists bool
		name   string
	}{{hasEnv, s.envFile}, {hasRuntime, runtimeDir}, {hasDatabase, "the database volume " + s.databaseVolume}, {hasTLS, "the certificate volume " + s.tlsVolume}} {
		if item.exists {
			found = append(found, item.name)
		}
	}
	if len(found) > 0 && !options.Replace {
		return fmt.Errorf("there is already a Factory here, so nothing was changed. Found: %s. To set it aside and restore over it, use --replace. If it belongs to another Factory in a folder with the same name, set COMPOSE_PROJECT_NAME to a new name and try again", strings.Join(found, "; "))
	}
	if hasRuntime {
		unlock, err := lockFolder(runtimeDir)
		if err != nil {
			return err
		}
		defer unlock()
	}

	fmt.Fprintln(options.Out, "Checking the backup.")
	parent := filepath.Dir(runtimeDir)
	hasParent, err := present(parent)
	if err != nil {
		return err
	}
	// Refuse what the manifest already rules out before writing anything.
	if _, err := readManifest(ctx, options.Bundle, maxSchema); err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create the data folder: %w", err)
	}
	if !hasParent {
		// Only removed when still empty, that is, after a failure.
		defer os.Remove(parent)
	}
	staging, err := os.MkdirTemp(parent, ".factory-restore-*.partial")
	if err != nil {
		return fmt.Errorf("create a temporary folder: %w", err)
	}
	defer func() { err = errors.Join(err, removeTree(staging)) }()
	manifest, err := extractBundle(ctx, options.Bundle, staging, maxSchema)
	if err != nil {
		return err
	}

	stagedEnv, stagedRuntime := filepath.Join(staging, entryEnv), filepath.Join(staging, entryRuntime)
	restored, err := localstack.ReadEnv(stagedEnv)
	if err != nil {
		return errDamaged
	}
	password := restored["POSTGRES_PASSWORD"]
	if hasDatabase && hasEnv {
		for _, name := range []string{"POSTGRES_USER", "POSTGRES_DB"} {
			if orDefault(restored[name]) != orDefault(s.env[name]) {
				return fmt.Errorf("the backup and this Factory use a different %s; restore into an empty Factory folder instead", name)
			}
		}
	}
	if err := os.Rename(filepath.Join(staging, entryProjects), filepath.Join(stagedRuntime, entryProjects)); err != nil {
		return fmt.Errorf("prepare the pages: %w", err)
	}
	if err := localstack.AdoptRestored(localstack.Restored{
		EnvFile: stagedEnv, RuntimeDir: stagedRuntime, FinalRuntimeDir: runtimeDir,
		Project: s.setting("COMPOSE_PROJECT_NAME"), UID: os.Getuid(), GID: os.Getgid(),
	}); err != nil {
		return fmt.Errorf("fit the settings to this computer: %w", err)
	}

	// From here on the stack changes.
	stamp := options.now().UTC().Format("20060102T150405Z")
	aside := runtimeDir + ".before-restore-" + stamp
	restoredDB, previousDB := "factory_restore_"+strings.ToLower(stamp), "factory_before_restore_"+strings.ToLower(stamp)
	if !hasEnv {
		s.envFile, s.env = stagedEnv, restored
	}
	changed := false
	defer func() {
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
		defer cancel()
		if err != nil && !changed {
			if !hasDatabase {
				// This run created the database volume, so it is safe to remove.
				err = errors.Join(err, s.compose(settle, nil, io.Discard, "down"), s.run(settle, nil, io.Discard, "volume", "rm", "--force", s.databaseVolume))
			} else {
				_, dropErr := s.query(settle, "postgres", `DROP DATABASE IF EXISTS "`+restoredDB+`";`)
				err = errors.Join(err, dropErr, s.compose(settle, nil, io.Discard, "down"))
			}
			if len(found) > 0 {
				err = fmt.Errorf("nothing was restored, and your earlier Factory is as it was; start it with make up: %w", err)
			} else {
				err = fmt.Errorf("nothing was restored: %w", err)
			}
		}
	}()
	if len(found) > 0 {
		fmt.Fprintln(options.Out, "Stopping the Factory that is here.")
		if err := s.compose(ctx, nil, io.Discard, "down", "--remove-orphans"); err != nil {
			return fmt.Errorf("stop Factory: %w", err)
		}
	}
	fmt.Fprintln(options.Out, "Restoring the database.")
	if err := s.startPostgres(ctx); err != nil {
		return err
	}
	if _, err := s.query(ctx, "postgres", `CREATE DATABASE "`+restoredDB+`";`); err != nil {
		return fmt.Errorf("create the database: %w", err)
	}
	dump, err := os.Open(filepath.Join(staging, entryDatabase))
	if err != nil {
		return err
	}
	defer dump.Close()
	if err := s.inPostgres(ctx, dump, io.Discard, `exec pg_restore --exit-on-error --single-transaction --no-owner --no-privileges -U "$POSTGRES_USER" -d "$1"`, restoredDB); err != nil {
		return fmt.Errorf("restore the database: %w", err)
	}
	if version, err := s.schemaVersion(ctx, restoredDB); err != nil {
		return err
	} else if version != manifest.SchemaVersion {
		return errDamaged
	}

	fmt.Fprintln(options.Out, "Putting pages, results, accounts, keys and settings in place.")
	// The files and the database change over together; an interruption waits.
	settled, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	undo, err := swapFiles(s.dir, runtimeDir, aside, stagedEnv, stagedRuntime)
	if err != nil {
		return err
	}
	if err := swapDatabase(settled, s, restoredDB, previousDB, password); err != nil {
		return errors.Join(fmt.Errorf("switch to the restored database: %w", err), undo())
	}
	changed = true
	s.envFile, s.env = filepath.Join(s.dir, envFile), restored

	var warnings []string
	if !hasDatabase {
		// It is the empty database the new container came with.
		if _, err := s.query(settled, "postgres", `DROP DATABASE "`+previousDB+`";`); err != nil {
			warnings = append(warnings, "An empty database named "+previousDB+" was left behind.")
		}
	}
	certificates := filepath.Join(staging, entryTLS)
	if ok, _ := present(certificates); ok {
		if err := restoreTLS(settled, s, certificates, hasTLS, aside+".tls.tar"); err != nil {
			warnings = append(warnings, fmt.Sprintf("The web certificates were not restored, so browsers may ask you to trust Factory again: %v", err))
		}
	}
	if err := s.compose(settled, nil, io.Discard, "down"); err != nil {
		warnings = append(warnings, fmt.Sprintf("The database container is still running: %v", err))
	}
	if len(found) > 0 {
		fmt.Fprintf(options.Out, "Your earlier data was set aside: files beginning with %s, and the database %s. Both hold secrets; delete them once you are happy with the restore.\n", aside, previousDB)
	}
	if rel, err := filepath.Rel(runtimeDir, earlierProjects); err != nil || !filepath.IsLocal(rel) {
		fmt.Fprintf(options.Out, "Pages and projects are now in %s. Your earlier folder %s was not touched.\n", filepath.Join(runtimeDir, entryProjects), earlierProjects)
	}
	for _, warning := range warnings {
		fmt.Fprintln(options.Out, "Warning:", warning)
	}
	return nil
}

// readManifest checks only the start of a bundle.
func readManifest(ctx context.Context, file string, maxSchema int) (Manifest, error) {
	stop := errors.New("stop")
	manifest, err := readBundle(ctx, file, maxSchema, func(*tar.Header, io.Reader) error { return stop })
	if errors.Is(err, stop) {
		err = nil
	}
	return manifest, err
}

// swapFiles moves the old settings and data aside and the restored ones in.
// undo puts the old ones back.
func swapFiles(dir, runtimeDir, aside, stagedEnv, stagedRuntime string) (undo func() error, err error) {
	target := filepath.Join(dir, envFile)
	var steps []func() error
	undo = func() error {
		var errs []error
		for i := len(steps) - 1; i >= 0; i-- {
			errs = append(errs, steps[i]())
		}
		return errors.Join(errs...)
	}
	fail := func(err error) (func() error, error) { return nil, errors.Join(err, undo()) }

	if exists, err := present(runtimeDir); err != nil {
		return nil, err
	} else if exists {
		if err := os.Rename(runtimeDir, aside); err != nil {
			return nil, fmt.Errorf("set the old data aside: %w", err)
		}
		steps = append(steps, func() error { return os.Rename(aside, runtimeDir) })
	}
	if err := os.Rename(stagedRuntime, runtimeDir); err != nil {
		return fail(fmt.Errorf("move the restored data in: %w", err))
	}
	steps = append(steps, func() error { return os.Rename(runtimeDir, stagedRuntime) })

	old, err := os.ReadFile(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(err)
	}
	hadEnv := err == nil
	if hadEnv {
		if err := writePrivate(aside+".env", func(out io.Writer) error { _, err := out.Write(old); return err }); err != nil {
			return fail(fmt.Errorf("set the old settings aside: %w", err))
		}
		steps = append(steps, func() error { return os.Remove(aside + ".env") })
	}
	fresh, err := os.ReadFile(stagedEnv)
	if err != nil {
		return fail(err)
	}
	if err := replacePrivate(target, fresh); err != nil {
		return fail(fmt.Errorf("write %s: %w", target, err))
	}
	steps = append(steps, func() error {
		if hadEnv {
			return replacePrivate(target, old)
		}
		return os.Remove(target)
	})
	if err := errors.Join(syncFolder(dir), syncFolder(filepath.Dir(runtimeDir))); err != nil {
		return fail(err)
	}
	return undo, nil
}

// replacePrivate writes by rename, so a reader never sees half a file.
func replacePrivate(target string, data []byte) error {
	staged, err := os.CreateTemp(filepath.Dir(target), envFile+"-*.partial")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	_, err = staged.Write(data)
	if err := errors.Join(err, staged.Sync(), staged.Close()); err != nil {
		return err
	}
	return os.Rename(staged.Name(), target)
}

// swapDatabase makes the restored database the live one and gives the role the
// backup's password, in one transaction.
func swapDatabase(ctx context.Context, s *stack, restored, previous, password string) error {
	// Sent on standard input, and never logged by the server.
	sql := `SET log_statement = 'none'; SET log_min_duration_statement = -1; SET log_min_error_statement = 'panic'; SET standard_conforming_strings = on;
BEGIN;
ALTER DATABASE :"live" RENAME TO :"previous";
ALTER DATABASE :"restored" RENAME TO :"live";
ALTER ROLE :"owner" PASSWORD '` + strings.ReplaceAll(password, "'", "''") + `';
COMMIT;`
	err := s.inPostgres(ctx, strings.NewReader(sql), io.Discard, psql, "postgres", restored, previous)
	if err != nil {
		// The connection may have failed after the change was committed.
		if count, checkErr := s.query(ctx, "postgres", `SELECT count(*) FROM pg_database WHERE datname='`+previous+`';`); checkErr == nil && count == "1" {
			return nil
		}
	}
	return err
}

func restoreTLS(ctx context.Context, s *stack, source string, exists bool, aside string) error {
	if exists {
		if err := saveTLS(ctx, s, aside); err != nil {
			return err
		}
	} else if err := s.run(ctx, nil, io.Discard, "volume", "create", "--label", "com.docker.compose.project="+s.project, "--label", "com.docker.compose.volume=task-board-tls", s.tlsVolume); err != nil {
		return err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return s.run(ctx, bytes.NewReader(data), io.Discard, "run", "--rm", "--interactive", "--network", "none", "--mount", "type=volume,source="+s.tlsVolume+",target=/data", "--entrypoint", "sh", s.postgresImage, "-c", "find /data -mindepth 1 -delete && exec tar --numeric-owner -C /data -xpf -")
}

func orDefault(value string) string {
	if value == "" {
		return "factory"
	}
	return value
}

func present(name string) (bool, error) {
	_, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
