package stackbackup

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/localstack"
)

// BackupOptions selects the stack and where its backup goes.
type BackupOptions struct {
	// Dir is the checkout that holds docker-compose.yaml and .env.
	Dir string
	// Destination is a folder. It is created, private, when missing.
	Destination string
	// Wait bounds how long a backup waits for running jobs to finish.
	Wait time.Duration
	// Version is the Factory version, recorded for a person to read.
	Version string
	Out     io.Writer

	Installed  LoadInstallation
	docker     dockerRunner
	poll       time.Duration
	beforeStop func([]string) error
}

// runtimeFolders are saved whole. pi and claude hold agent logins, and state is
// also the Worker's home folder, so those are handled one by one.
var runtimeFolders = []string{"controller", "worker", "shared", "gateway", "setup", "checkout"}

// agentKeys are .env names that hold a coding agent's login.
var agentKeys = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY"}

// Backup saves the stack in one private file and returns its path. The file
// appears under its final name only once it is complete and has been checked.
func Backup(ctx context.Context, options BackupOptions) (file string, err error) {
	unlock, err := lockStack(options.Dir, options.Installed)
	if err != nil {
		return "", err
	}
	defer unlock()
	return backup(ctx, options)
}

// BackupForUpgrade runs under the caller's server lock. Record which services
// to restart before touching any of them, even if the process is killed.
func BackupForUpgrade(ctx context.Context, options BackupOptions, beforeStop func([]string) error) (string, error) {
	options.beforeStop = beforeStop
	return backup(ctx, options)
}

func backup(ctx context.Context, options BackupOptions) (file string, err error) {
	if options.docker == nil {
		options.docker = runDocker
	}
	if options.poll == 0 {
		options.poll = 5 * time.Second
	}
	s, err := openStack(options.Dir, options.docker, options.Installed, Manifest{})
	if err != nil {
		return "", err
	}
	if err := localstack.CheckNoRestore(s.envFile); err != nil {
		return "", err
	}
	if s.env["POSTGRES_PASSWORD"] == "" {
		return "", fmt.Errorf("there is no Factory to back up in %s: %s is missing or has no POSTGRES_PASSWORD", s.dir, envFile)
	}
	runtimeDir, projectsDir := s.runtimeDir(), s.projectsDir()
	for _, dir := range []string{runtimeDir, projectsDir} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return "", fmt.Errorf("the folder %s is missing", dir)
		}
	}
	destination, err := prepareDestination(options.Destination, runtimeDir, projectsDir)
	if err != nil {
		return "", err
	}
	if err := s.resolve(ctx); err != nil {
		return "", err
	}
	if exists, err := s.volumeExists(ctx, s.databaseVolume); err != nil {
		return "", err
	} else if !exists {
		return "", fmt.Errorf("the database volume %s does not exist; start Factory once before you back it up", s.databaseVolume)
	}
	removeAbandoned(destination)
	staging, err := os.MkdirTemp(destination, ".factory-backup-*.partial")
	if err != nil {
		return "", fmt.Errorf("create a temporary folder: %w", err)
	}
	defer os.RemoveAll(staging)

	partial := filepath.Join(staging, "bundle")
	manifest, err := capture(ctx, s, options, staging, partial, runtimeDir, projectsDir)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(options.Out, "Checking the backup.")
	if _, err := readBundle(ctx, partial, manifest.SchemaVersion, func(_ *tar.Header, _ io.Reader) error { return nil }); err != nil {
		return "", fmt.Errorf("the new backup did not pass its check: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file = filepath.Join(destination, fmt.Sprintf("factory-backup-%s-%s.tar.gz", s.project, manifest.CreatedAt.Format("20060102T150405Z")))
	if err := publish(partial, file, os.Link); err != nil {
		return "", fmt.Errorf("save the finished backup: %w", err)
	}
	if err := syncFolder(destination); err != nil {
		_ = os.Remove(file)
		return "", err
	}
	return file, nil
}

// publish gives a finished backup its name and never replaces an earlier one.
// A link cannot replace a file. Some disks, such as exFAT and many network
// shares, have no links; there a claim, which only one backup can make, stands
// between the look and the rename.
func publish(partial, file string, link func(old, new string) error) error {
	err := link(partial, file)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	// The name lets removeAbandoned clear a claim that was left behind.
	claim := filepath.Join(filepath.Dir(file), ".factory-backup-"+filepath.Base(file)+".partial")
	if err := os.Mkdir(claim, 0o700); err != nil {
		return err
	}
	defer os.Remove(claim)
	if exists, err := present(file); err != nil {
		return err
	} else if exists {
		return &fs.PathError{Op: "create", Path: file, Err: fs.ErrExist}
	}
	return os.Rename(partial, file)
}

// capture stops the Controller and Worker, saves everything, and starts them
// again unless the caller is managing an upgrade.
func capture(ctx context.Context, s *stack, options BackupOptions, staging, partial, runtimeDir, projectsDir string) (manifest Manifest, err error) {
	running, err := s.running(ctx)
	if err != nil {
		return Manifest{}, err
	}
	if options.beforeStop != nil {
		if err := options.beforeStop(running); err != nil {
			return Manifest{}, err
		}
	}
	defer func() {
		if options.beforeStop != nil {
			return
		}
		settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
		defer cancel()
		if restartErr := resume(settle, s, running); restartErr != nil {
			err = errors.Join(err, fmt.Errorf("Factory did not start again; run %s: %w", s.startCommand(), restartErr))
		}
	}()
	if !slices.Contains(running, "postgres") {
		if err := s.startPostgres(ctx); err != nil {
			return Manifest{}, err
		}
	}
	version, err := s.schemaVersion(ctx, "")
	if err != nil {
		return Manifest{}, err
	}
	if err := quiesce(ctx, s, options, running); err != nil {
		return Manifest{}, err
	}

	fmt.Fprintln(options.Out, "Saving the database.")
	dump := filepath.Join(staging, entryDatabase)
	if err := writePrivate(dump, func(out io.Writer) error {
		// The bundle is compressed as a whole.
		return s.inPostgres(ctx, nil, out, `exec pg_dump --format=custom --compress=none --no-owner --no-privileges -U "$POSTGRES_USER" -d "$POSTGRES_DB"`)
	}); err != nil {
		return Manifest{}, fmt.Errorf("save the database: %w", err)
	}
	certificates := filepath.Join(staging, entryTLS)
	hasTLS, err := s.volumeExists(ctx, s.tlsVolume)
	if err != nil {
		return Manifest{}, err
	}
	if hasTLS {
		if err := saveTLS(ctx, s, certificates); err != nil {
			return Manifest{}, fmt.Errorf("save the web certificates: %w", err)
		}
	}

	fmt.Fprintln(options.Out, "Saving pages, results, accounts, keys and settings.")
	manifest = Manifest{Installed: s.installed != nil, Format: bundleFormat, Version: bundleVersion, CreatedAt: time.Now().UTC().Truncate(time.Second), FactoryVersion: options.Version, SchemaVersion: version}
	if s.installed != nil {
		manifest.Harness = s.installed.Harness
	}
	fill := func(w *bundleWriter, out io.Writer) error {
		env, err := os.ReadFile(s.envFile)
		if err != nil {
			return err
		}
		if err := w.addBytes(entryEnv, withoutAgentKeys(env)); err != nil {
			return err
		}
		if err := w.addFile(entryDatabase, dump); err != nil {
			return err
		}
		if hasTLS {
			if err := w.addFile(entryTLS, certificates); err != nil {
				return err
			}
		}
		if err := addRuntime(w, runtimeDir, out); err != nil {
			return err
		}
		root, err := filepath.EvalSymlinks(projectsDir)
		if err != nil {
			return err
		}
		return w.addTree(entryProjects, root, nil)
	}
	if err := writeStable(ctx, &manifest, partial, options.Out, options.poll/5, fill); err != nil {
		return Manifest{}, fmt.Errorf("write the backup: %w", err)
	}
	return manifest, nil
}

// writeStable tries again when a file changes under it. Factory is stopped by
// then, but a person or program may still save something in the projects folder.
func writeStable(ctx context.Context, manifest *Manifest, partial string, notes io.Writer, pause time.Duration, fill func(*bundleWriter, io.Writer) error) error {
	for attempt := 1; ; attempt++ {
		err := writeBundle(ctx, manifest, partial, notes, fill)
		if err == nil || attempt == 3 || !errors.Is(err, errChanged) && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		notes = io.Discard
		if err := errors.Join(os.Remove(partial), sleep(ctx, pause)); err != nil {
			return err
		}
	}
}

// writeBundle measures everything first, because the manifest states the size
// and comes before the rest.
func writeBundle(ctx context.Context, manifest *Manifest, partial string, notes io.Writer, fill func(*bundleWriter, io.Writer) error) error {
	return writePrivate(partial, func(out io.Writer) error {
		size := newBundleWriter(ctx, io.Discard)
		size.measure = true
		if err := fill(size, notes); err != nil {
			return err
		}
		manifest.Entries, manifest.Bytes = size.entries, size.bytes
		encoded, err := json.Marshal(manifest)
		if err != nil {
			return err
		}
		w := newBundleWriter(ctx, out)
		if err := w.addBytes(entryManifest, encoded); err != nil {
			return err
		}
		if err := fill(w, io.Discard); err != nil {
			return err
		}
		if w.entries != size.entries || w.bytes != size.bytes {
			return errChanged
		}
		if w.skipped > 0 {
			fmt.Fprintf(notes, "Skipped %d socket or other special file(s), which hold no data.\n", w.skipped)
		}
		return w.close()
	})
}

// addRuntime saves the known folders and names anything it leaves out, so a new
// kind of state is noticed rather than lost.
func addRuntime(w *bundleWriter, root string, out io.Writer) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if err := w.add(&tar.Header{Name: entryRuntime + "/", Typeflag: tar.TypeDir, Mode: 0o700}, nil); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		prefix, source := path.Join(entryRuntime, name), filepath.Join(root, name)
		switch {
		case slices.Contains(runtimeFolders, name):
			err = w.addTree(prefix, source, nil)
		case name == "state":
			err = addPart(w, prefix, source, "factory", skipWorkerState)
		case name == "claude":
			// Conversations, which follow-up messages continue; not the login beside them.
			err = addPart(w, prefix, source, "projects", nil)
		case name == "pi" || name == "projects":
		default:
			fmt.Fprintf(out, "Not saved: %s is not part of Factory.\n", source)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// addPart saves one folder of a runtime folder and nothing beside it.
func addPart(w *bundleWriter, prefix, root, part string, skip func(string) bool) error {
	if err := w.add(&tar.Header{Name: prefix + "/", Typeflag: tar.TypeDir, Mode: 0o700}, nil); err != nil {
		return err
	}
	source := filepath.Join(root, part)
	if info, err := os.Lstat(source); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", source)
	}
	return w.addTree(path.Join(prefix, part), source, skip)
}

// skipWorkerState leaves out caches and any login an agent wrote in one of the
// private home folders (codex-home, gemini-home, opencode-home) Factory gives it.
func skipWorkerState(rel string) bool {
	parts := strings.Split(rel, "/")
	if len(parts) == 2 && parts[0] == "rest-server" && (parts[1] == "check-cache" || parts[1] == "native-worker.lock" || strings.HasPrefix(parts[1], "reply-")) {
		return true
	}
	switch parts[len(parts)-1] {
	case "auth.json", ".credentials.json", "credentials.json", "oauth_creds.json", "google_accounts.json", "mcp-oauth-tokens.json":
		return slices.ContainsFunc(parts[:len(parts)-1], func(part string) bool { return strings.HasSuffix(part, "-home") })
	}
	return false
}

func withoutAgentKeys(env []byte) []byte { return filterAgentKeys(env, false) }
func onlyAgentKeys(env []byte) []byte    { return filterAgentKeys(env, true) }

func filterAgentKeys(env []byte, want bool) []byte {
	var kept []string
	for _, line := range strings.SplitAfter(string(env), "\n") {
		name, _, _ := strings.Cut(line, "=")
		if want == slices.Contains(agentKeys, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "export "))) {
			kept = append(kept, line)
		}
	}
	return []byte(strings.Join(kept, ""))
}

// runningJobs ignores interrupted jobs, which keep the running status without a
// live lease until an operator resolves them.
const runningJobs = `SELECT count(*) FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.status='running' AND o.lease_until>clock_timestamp();`

// quiesce stops the Controller and Worker without interrupting a job. The Worker
// is paused before the last look, so it cannot take a job after it. A pause is
// harmless to a job it did take: the job's lease lasts a minute.
func quiesce(ctx context.Context, s *stack, options BackupOptions, running []string) error {
	controller, worker := slices.Contains(running, "controller"), slices.Contains(running, "worker")
	step := func(action, service string) error {
		if err := s.compose(ctx, nil, io.Discard, action, service); err != nil {
			return fmt.Errorf("%s the %s: %w", action, service, err)
		}
		return nil
	}
	idle := func() (bool, error) {
		count, err := s.query(ctx, "", runningJobs)
		if err != nil {
			return false, fmt.Errorf("look for running jobs: %w", err)
		}
		return count == "0", nil
	}
	deadline := time.Now().Add(options.Wait)
	for told := false; worker; {
		quiet, err := idle()
		if err != nil {
			return err
		}
		if quiet {
			if err := step("pause", "worker"); err != nil {
				return err
			}
			// A request the Worker had already sent may still be served.
			if err := sleep(ctx, options.poll/5); err != nil {
				return err
			}
			if quiet, err = idle(); err != nil {
				return err
			}
			if quiet {
				break
			}
			if err := step("unpause", "worker"); err != nil {
				return err
			}
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("jobs were still running after %s, so nothing was backed up; try again later or allow more time with --wait", options.Wait)
		}
		if !told {
			fmt.Fprintf(options.Out, "Waiting up to %s for running jobs to finish.\n", options.Wait)
			told = true
		}
		if err := sleep(ctx, options.poll); err != nil {
			return err
		}
	}
	if (controller || worker) && options.beforeStop == nil {
		fmt.Fprintln(options.Out, "Stopping Factory while its data is copied. It starts again by itself.")
	}
	if controller {
		if err := step("stop", "controller"); err != nil {
			return err
		}
	}
	if worker {
		if err := step("unpause", "worker"); err != nil {
			return err
		}
		return step("stop", "worker")
	}
	return nil
}

func sleep(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// ResumeBackup returns an interrupted upgrade backup to its original state
// while the caller still holds the server lock.
func ResumeBackup(ctx context.Context, dir string, load LoadInstallation, running []string) error {
	s, err := openStack(dir, runDocker, load, Manifest{})
	if err != nil {
		return err
	}
	return resume(ctx, s, running)
}

// resume returns the stack to the services that ran before the backup.
func resume(ctx context.Context, s *stack, before []string) error {
	if !slices.Contains(before, "postgres") {
		return s.compose(ctx, nil, io.Discard, "stop", "postgres")
	}
	var paused strings.Builder
	if err := s.compose(ctx, nil, &paused, "ps", "--services", "--status", "paused"); err != nil {
		return err
	}
	if slices.Contains(strings.Fields(paused.String()), "worker") {
		if err := s.compose(ctx, nil, io.Discard, "unpause", "worker"); err != nil {
			return err
		}
	}
	for _, service := range []string{"controller", "worker"} {
		if slices.Contains(before, service) {
			if err := s.compose(ctx, nil, io.Discard, "start", service); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveTLS(ctx context.Context, s *stack, target string) error {
	return writePrivate(target, func(out io.Writer) error {
		return s.run(ctx, nil, out, "run", "--rm", "--network", "none", "--mount", "type=volume,source="+s.tlsVolume+",target=/data,readonly", "--entrypoint", "tar", s.postgresImage, "--numeric-owner", "-C", "/data", "-cf", "-", ".")
	})
}

// prepareDestination returns the resolved backup folder. It may be readable by
// others, such as a mounted disk, because each backup is private itself.
func prepareDestination(destination string, sources ...string) (string, error) {
	destination, err := filepath.Abs(destination)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return "", fmt.Errorf("create the backup folder: %w", err)
	}
	if destination, err = filepath.EvalSymlinks(destination); err != nil {
		return "", fmt.Errorf("open the backup folder: %w", err)
	}
	if info, err := os.Stat(destination); err != nil {
		return "", fmt.Errorf("open the backup folder: %w", err)
	} else if info.Mode().Perm()&0o022 != 0 {
		return "", fmt.Errorf("other people can change files in %s; choose a folder only you can write to", destination)
	}
	for _, source := range sources {
		resolved, err := filepath.EvalSymlinks(source)
		if err != nil {
			return "", err
		}
		if rel, err := filepath.Rel(resolved, destination); err == nil && filepath.IsLocal(rel) {
			return "", fmt.Errorf("the backup folder cannot be inside %s, which is being backed up", source)
		}
	}
	return destination, nil
}

// removeAbandoned deletes what a backup killed over a day ago left behind,
// since it holds secrets and nothing else would.
func removeAbandoned(destination string) {
	left, _ := filepath.Glob(filepath.Join(destination, ".factory-backup-*.partial"))
	for _, dir := range left {
		if info, err := os.Lstat(dir); err == nil && info.IsDir() && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(dir)
		}
	}
}

// writePrivate creates a file only its owner can read and flushes it to disk.
func writePrivate(name string, write func(io.Writer) error) error {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	// Some disks, such as FAT, ignore permissions.
	if info, err := file.Stat(); err != nil || info.Mode().Perm()&0o077 != 0 {
		return errors.New("this folder's disk cannot keep files private; choose another folder")
	}
	if err := write(file); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	return file.Close()
}

func syncFolder(dir string) error {
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}
