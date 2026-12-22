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

	"golang.org/x/sys/unix"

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
	// RecoverOnly undoes or finishes an interrupted restore and does no other.
	RecoverOnly bool
	Out         io.Writer

	Installed LoadInstallation
	docker    dockerRunner
	now       func() time.Time
	free      func(dir string) (uint64, error)
	// step is called after each change, for tests that stop there.
	step     func(string)
	rollback bool
}

// Restore checks a backup and puts it in place. It leaves the stack stopped,
// because starting it may first need images built. A failure at any point
// leaves the data that was there as it was. If the process is killed, the next
// Restore of the same stack undoes or finishes what it left.
func Restore(ctx context.Context, options RestoreOptions) (err error) {
	return restore(ctx, options)
}

// Rollback restores a server on the same machine under its existing lock.
// Keep the original worker identity, sandbox, access settings and account.
func Rollback(ctx context.Context, options RestoreOptions) error {
	options.Replace, options.rollback = true, true
	return restore(ctx, options)
}

func restore(ctx context.Context, options RestoreOptions) (err error) {
	if options.docker == nil {
		options.docker = runDocker
	}
	if options.now == nil {
		options.now = time.Now
	}
	if options.free == nil {
		options.free = freeSpace
	}
	if options.step == nil {
		options.step = func(string) {}
	}
	maxSchema, err := restjobs.PostgresSchemaVersion()
	if err != nil {
		return err
	}
	// Check the origin before touching a new installation or recovering a different stack.
	var manifest Manifest
	var manifestErr error
	if !options.RecoverOnly {
		manifest, manifestErr = readManifest(ctx, options.Bundle, maxSchema)
		if manifestErr != nil && options.Installed != nil {
			return manifestErr
		}
		if err := manifest.checkTarget(options.Installed != nil); manifestErr == nil && err != nil {
			return err
		}
	}
	if options.Installed != nil && !options.RecoverOnly {
		if err := os.MkdirAll(options.Dir, 0700); err != nil {
			return err
		}
	}
	if !options.rollback {
		unlock, err := lockStack(options.Dir, options.Installed)
		if err != nil {
			return err
		}
		defer unlock()
	}
	s, err := openStack(options.Dir, options.docker, options.Installed, manifest)
	if err != nil {
		return err
	}
	recovered, err := recoverRestore(ctx, s, options.Out, options.step)
	if err != nil {
		return err
	}
	if recovered {
		if s, err = openStack(options.Dir, options.docker, options.Installed, manifest); err != nil {
			return err
		}
	}
	runtimeDir, earlierProjects := s.runtimeDir(), s.projectsDir()
	parent := filepath.Dir(runtimeDir)
	removeAbandonedRestores(s.dir, parent)
	if options.RecoverOnly {
		if !recovered {
			fmt.Fprintln(options.Out, "There is no interrupted restore here.")
		}
		return nil
	}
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
	usedRuntime := hasRuntime
	if entries, err := os.ReadDir(runtimeDir); err == nil && len(entries) == 0 {
		usedRuntime = false
	}
	var found []string
	for _, item := range []struct {
		exists bool
		name   string
	}{{hasEnv, s.envFile}, {usedRuntime, runtimeDir}, {hasDatabase, "the database volume " + s.databaseVolume}, {hasTLS, "the certificate volume " + s.tlsVolume}} {
		if item.exists {
			found = append(found, item.name)
		}
	}
	if len(found) > 0 && !options.Replace {
		if s.installed != nil {
			return errors.New("this server already has data; use factory server restore --replace FILE to set it aside first")
		}
		return fmt.Errorf("there is already a Factory here, so nothing was changed. Found: %s. To set it aside and restore over it, use --replace. If it belongs to another Factory in a folder with the same name, set COMPOSE_PROJECT_NAME to a new name and try again", strings.Join(found, "; "))
	}

	fmt.Fprintln(options.Out, "Checking the backup.")
	hasParent, err := present(parent)
	if err != nil {
		return err
	}
	// Checkouts report folder and replacement errors before bad files.
	if manifestErr != nil {
		return manifestErr
	}
	if err := checkSpace(options.free, parent, manifest); err != nil {
		return err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("create the data folder: %w", err)
	}
	if !hasParent {
		// Only removed when still empty, that is, after a failure.
		defer os.Remove(parent)
	}
	staging, err := os.MkdirTemp(parent, stagingPattern)
	if err != nil {
		return fmt.Errorf("create a temporary folder: %w", err)
	}
	unlockStaging, err := lockFolder(staging)
	if err != nil {
		return err
	}
	defer unlockStaging()
	r := &restoring{s: s, out: options.Out, step: options.step}
	defer func() {
		// Recovery still needs the folder when a change could not be settled.
		if left, _ := present(localstack.RestoreJournal(r.env())); !left {
			err = errors.Join(err, removeTree(staging))
		}
	}()
	if manifest, err = extractBundle(ctx, options.Bundle, staging, maxSchema); err != nil {
		return err
	}
	if err := manifest.checkTarget(s.installed != nil); err != nil {
		return err
	}
	r.step("unpacked")

	stagedEnv, stagedRuntime := filepath.Join(staging, entryEnv), filepath.Join(staging, entryRuntime)
	restored, err := localstack.ReadEnv(stagedEnv)
	if err != nil {
		return errDamaged
	}
	for _, name := range []string{"POSTGRES_USER", "POSTGRES_DB"} {
		// Without .env or a database, only an exported value can disagree.
		if (hasDatabase || hasEnv || os.Getenv(name) != "") && orDefault(restored[name]) != orDefault(s.setting(name)) {
			return fmt.Errorf("the backup and this Factory use a different %s; restore into an empty Factory folder instead, with %s not exported in your shell", name, name)
		}
	}
	if err := os.Rename(filepath.Join(staging, entryProjects), filepath.Join(stagedRuntime, entryProjects)); err != nil {
		return fmt.Errorf("prepare the pages: %w", err)
	}
	if options.rollback {
		if err := keepLogins(runtimeDir, stagedRuntime, s.envFile, stagedEnv); err != nil {
			return fmt.Errorf("keep the coding agent logins: %w", err)
		}
	} else if err := localstack.AdoptRestored(localstack.Restored{
		EnvFile: stagedEnv, RuntimeDir: stagedRuntime, FinalRuntimeDir: runtimeDir,
		ServerEnv: s.serverSettings(), Project: s.setting("COMPOSE_PROJECT_NAME"), UID: os.Getuid(), GID: os.Getgid(),
	}); err != nil {
		return fmt.Errorf("fit the settings to this computer: %w", err)
	}

	// From here on the stack changes.
	stamp, err := restoreStamp(options.now(), runtimeDir)
	if err != nil {
		return err
	}
	r.j = restoreJournal{
		Project: s.project, DatabaseVolume: s.databaseVolume, Staging: staging, RuntimeDir: runtimeDir, Aside: asideName(runtimeDir, stamp),
		RestoredDB: restoredName(stamp), PreviousDB: previousName(stamp),
		HadEnv: hasEnv, HadRuntime: hasRuntime, HadDatabase: hasDatabase, HadTLS: hasTLS, HadData: len(found) > 0, CreatedParent: !hasParent,
	}
	if err := r.save(); err != nil {
		return err
	}
	r.step("journal")
	err = r.load(ctx, manifest)
	// From the change over on, an interruption waits for a whole Factory.
	settled, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*settleTimeout)
	defer cancel()
	if err == nil {
		fmt.Fprintln(options.Out, "Putting pages, results, accounts, keys and settings in place.")
		err = r.swap(settled, restored["POSTGRES_PASSWORD"])
	}
	if err != nil {
		finished, settleErr := r.settle(settled, true)
		if settleErr != nil {
			return fmt.Errorf("%w; %w; %s", err, settleErr, s.recoverHint())
		}
		if !finished && r.j.HadData {
			return fmt.Errorf("nothing was restored, and your earlier Factory is as it was; start it with %s: %w", s.startCommand(), err)
		}
		if !finished {
			return fmt.Errorf("nothing was restored: %w", err)
		}
	} else if err := r.finish(settled); err != nil {
		return fmt.Errorf("%w; %s", err, s.recoverHint())
	}
	if rel, err := filepath.Rel(runtimeDir, earlierProjects); err != nil || !filepath.IsLocal(rel) {
		fmt.Fprintf(options.Out, "Pages and projects are now in %s. Your earlier folder %s was not touched.\n", filepath.Join(runtimeDir, entryProjects), earlierProjects)
	}
	return nil
}

// load stops the stack and loads the database next to the old one.
func (r *restoring) load(ctx context.Context, manifest Manifest) error {
	s := r.s
	if err := r.useEnv(); err != nil {
		return err
	}
	if r.j.HadData {
		fmt.Fprintln(r.out, "Stopping the Factory that is here.")
		if err := s.down(ctx); err != nil {
			return fmt.Errorf("stop Factory: %w", err)
		}
	}
	fmt.Fprintln(r.out, "Restoring the database.")
	if err := s.startPostgres(ctx); err != nil {
		return err
	}
	r.step("database started")
	r.created = true
	if _, err := s.query(ctx, "postgres", `CREATE DATABASE "`+r.j.RestoredDB+`";`); err != nil {
		return fmt.Errorf("create the database: %w", err)
	}
	dump, err := os.Open(filepath.Join(r.j.Staging, entryDatabase))
	if err != nil {
		return err
	}
	defer dump.Close()
	if err := s.inPostgres(ctx, dump, io.Discard, `exec pg_restore --exit-on-error --single-transaction --no-owner --no-privileges -U "$POSTGRES_USER" -d "$1"`, r.j.RestoredDB); err != nil {
		return fmt.Errorf("restore the database: %w", err)
	}
	if version, err := s.schemaVersion(ctx, r.j.RestoredDB); err != nil {
		return err
	} else if version != manifest.SchemaVersion {
		return errDamaged
	}
	r.step("database loaded")
	return ctx.Err()
}

// checkSpace refuses a backup that would not fit where it is unpacked.
func checkSpace(free func(string) (uint64, error), dir string, manifest Manifest) error {
	for {
		if ok, err := present(dir); err != nil {
			return err
		} else if ok {
			break
		}
		dir = filepath.Dir(dir)
	}
	have, err := free(dir)
	if err != nil {
		return fmt.Errorf("look for free disk space: %w", err)
	}
	// Each entry takes at least a block of its own.
	if need := uint64(manifest.Bytes) + uint64(manifest.Entries)*4096; have < need {
		return fmt.Errorf("the backup needs %d MB of free disk space in %s, and there are %d MB; nothing was changed", need>>20+1, dir, have>>20)
	}
	return nil
}

func freeSpace(dir string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}

func (m Manifest) checkTarget(installed bool) error {
	if m.Installed == installed {
		return nil
	}
	if installed {
		return errors.New("this backup is from a checkout, not an installed server; use factory compose restore FILE in the checkout")
	}
	return errors.New("this backup is from an installed server; use factory server restore FILE")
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
	return s.inPostgres(ctx, strings.NewReader(sql), io.Discard, psql, "postgres", restored, previous)
}

// restoreTLS replaces the certificates. It can be repeated: if there were old
// ones, they are set aside, by way of staging, only the first time.
func restoreTLS(ctx context.Context, s *stack, source, staging, aside string, had bool) error {
	exists, err := s.volumeExists(ctx, s.tlsVolume)
	if err != nil {
		return err
	}
	saved, err := present(aside)
	if err != nil {
		return err
	}
	if !exists {
		if err := s.run(ctx, nil, io.Discard, "volume", "create", "--label", "com.docker.compose.project="+s.project, "--label", "com.docker.compose.volume=task-board-tls", s.tlsVolume); err != nil {
			return err
		}
	} else if had && !saved {
		partial := filepath.Join(staging, "ui-tls.before.tar")
		_ = os.Remove(partial)
		if err := saveTLS(ctx, s, partial); err != nil {
			return err
		}
		if err := os.Rename(partial, aside); err != nil {
			return err
		}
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

// keepLogins carries over what a backup leaves out. The server stays on this
// computer, so going back must not sign its coding agents out.
func keepLogins(runtimeDir, stagedRuntime, env, stagedEnv string) error {
	for _, name := range []string{"pi", "claude"} {
		if err := os.MkdirAll(filepath.Join(stagedRuntime, name), 0700); err != nil {
			return err
		}
		from := filepath.Join(runtimeDir, name)
		if found, err := present(from); err != nil || !found {
			if err != nil {
				return err
			}
			continue
		}
		err := filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(from, path)
			if err != nil {
				return err
			}
			target := filepath.Join(stagedRuntime, name, rel)
			if entry.IsDir() {
				// The backup has the conversations that match its database.
				if name == "claude" && rel == "projects" {
					return filepath.SkipDir
				}
				return os.MkdirAll(target, 0700)
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, data, 0600)
		})
		if err != nil {
			return err
		}
	}
	// Compose mounts this file, even without a login.
	placeholder := filepath.Join(stagedRuntime, "claude", "no-credentials.json")
	if found, err := present(placeholder); err != nil {
		return err
	} else if !found {
		if err := os.WriteFile(placeholder, []byte("{}\n"), 0600); err != nil {
			return err
		}
	}
	current, err := os.ReadFile(env)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	keys := onlyAgentKeys(current)
	if len(keys) == 0 {
		return nil
	}
	saved, err := os.ReadFile(stagedEnv)
	if err != nil {
		return err
	}
	if len(saved) > 0 && saved[len(saved)-1] != '\n' {
		saved = append(saved, '\n')
	}
	return os.WriteFile(stagedEnv, append(saved, keys...), 0600)
}
