package stackbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/localstack"
)

func (s *stack) recoverHint() string {
	command := "make restore RECOVER=1"
	if s.installed != nil {
		command = "factory server restore --recover"
	}
	return "the restore stopped part way; to undo or finish it, run: " + command
}

// restoreJournal records what a restore is about to change, so that the next
// command can undo or finish one that was killed. It is written before the
// first change to the stack, removed after the last one, and holds no secret.
// While .env is away, between the first and the last step of the swap, Compose
// refuses to start the stack at all.
type restoreJournal struct {
	Project        string `json:"project"`
	DatabaseVolume string `json:"database_volume"`
	Staging        string `json:"staging"`
	RuntimeDir     string `json:"runtime_dir"`
	Aside          string `json:"aside"`
	RestoredDB     string `json:"restored_database"`
	PreviousDB     string `json:"previous_database"`
	HadEnv         bool   `json:"had_env"`
	HadRuntime     bool   `json:"had_runtime"`
	HadDatabase    bool   `json:"had_database"`
	HadTLS         bool   `json:"had_certificates"`
	// HadData tells whether there was anything worth setting aside.
	HadData       bool `json:"had_data"`
	CreatedParent bool `json:"created_parent"`
	// Swapping is set before the first file moves.
	Swapping bool `json:"swapping"`
}

// restoring is a restore that has begun to change the stack.
type restoring struct {
	s    *stack
	j    restoreJournal
	out  io.Writer
	step func(string)
	// created tells that this process may have made the restored database.
	created bool
}

func (r *restoring) env() string        { return filepath.Join(r.s.dir, envFile) }
func (r *restoring) asideEnv() string   { return r.j.Aside + ".env" }
func (r *restoring) stagedEnv() string  { return filepath.Join(r.j.Staging, entryEnv) }
func (r *restoring) stagedData() string { return filepath.Join(r.j.Staging, entryRuntime) }

func (r *restoring) save() error {
	data, err := json.Marshal(r.j)
	if err != nil {
		return err
	}
	if err := replacePrivate(localstack.RestoreJournal(r.env()), data); err != nil {
		return fmt.Errorf("record the restore: %w", err)
	}
	return syncFolder(r.s.dir)
}

// close ends the restore. The staging folder goes last: without it, a later
// command could not tell which data is which.
func (r *restoring) close() error {
	if err := os.Remove(localstack.RestoreJournal(r.env())); err != nil {
		return err
	}
	return syncFolder(r.s.dir)
}

// useEnv points Compose at the settings that are readable at this moment.
func (r *restoring) useEnv() error {
	for _, name := range []string{r.env(), r.asideEnv(), r.stagedEnv()} {
		if ok, err := present(name); err != nil {
			return err
		} else if ok {
			env, err := localstack.ReadEnv(name)
			if err != nil {
				return err
			}
			r.s.envFile, r.s.env = name, env
			return nil
		}
	}
	return fmt.Errorf("the settings are missing from both %s and %s", r.env(), r.asideEnv())
}

// swap puts the restored files and database in place of the old ones.
func (r *restoring) swap(ctx context.Context, password string) error {
	r.j.Swapping = true
	if err := r.save(); err != nil {
		return err
	}
	r.step("recorded")
	if r.j.HadEnv {
		old, err := os.ReadFile(r.env())
		if err != nil {
			return err
		}
		// Finished before it gets its name, as recovery relies on it.
		partial := filepath.Join(r.j.Staging, "env.before")
		if err := writePrivate(partial, func(out io.Writer) error { _, err := out.Write(old); return err }); err != nil {
			return fmt.Errorf("set the old settings aside: %w", err)
		}
		if err := errors.Join(os.Rename(partial, r.asideEnv()), syncFolder(filepath.Dir(r.j.Aside))); err != nil {
			return fmt.Errorf("set the old settings aside: %w", err)
		}
		if err := errors.Join(os.Remove(r.env()), syncFolder(r.s.dir)); err != nil {
			return fmt.Errorf("set the old settings aside: %w", err)
		}
		if err := r.useEnv(); err != nil {
			return err
		}
	}
	r.step("settings aside")
	if r.j.HadRuntime {
		if err := errors.Join(os.Rename(r.j.RuntimeDir, r.j.Aside), syncFolder(filepath.Dir(r.j.RuntimeDir))); err != nil {
			return fmt.Errorf("set the old data aside: %w", err)
		}
	}
	r.step("data aside")
	if err := errors.Join(os.Rename(r.stagedData(), r.j.RuntimeDir), syncFolder(filepath.Dir(r.j.RuntimeDir))); err != nil {
		return fmt.Errorf("move the restored data in: %w", err)
	}
	r.step("data in")
	if err := swapDatabase(ctx, r.s, r.j.RestoredDB, r.j.PreviousDB, password); err != nil {
		return fmt.Errorf("switch to the restored database: %w", err)
	}
	r.step("database in")
	return nil
}

// settle undoes a restore, or finishes it when the restored database is already
// the live one. Every step can be repeated, so it may itself be interrupted.
// ours tells that this process started the database and made its volume, if the
// journal says there was none.
func (r *restoring) settle(ctx context.Context, ours bool) (finished bool, err error) {
	volume, err := r.s.volumeExists(ctx, r.j.DatabaseVolume)
	if err != nil {
		return false, err
	}
	if err := r.useEnv(); err != nil {
		return false, err
	}
	running := ours
	start := func() error {
		if running {
			return nil
		}
		if err := r.s.startPostgres(ctx); err != nil {
			if !r.j.HadDatabase && !r.j.Swapping {
				err = fmt.Errorf("%w. This restore was creating the database volume %s and may have been stopped before it was usable; if you never used it, remove it with docker volume rm %s and run this again", err, r.j.DatabaseVolume, r.j.DatabaseVolume)
			}
			return err
		}
		running = true
		return nil
	}
	if r.j.Swapping && volume {
		if err := start(); err != nil {
			return false, err
		}
		// A client that was killed may have left its session working.
		if _, err := r.s.query(ctx, "postgres", `SELECT count(pg_terminate_backend(pid, 10000)) FROM pg_stat_activity WHERE datname='postgres' AND pid<>pg_backend_pid();`); err != nil {
			return false, fmt.Errorf("look at the database: %w", err)
		}
		// The swap renames it, in one transaction.
		left, err := r.s.query(ctx, "postgres", `SELECT count(*) FROM pg_database WHERE datname='`+r.j.RestoredDB+`';`)
		if err != nil {
			return false, fmt.Errorf("look at the database: %w", err)
		}
		if left == "0" {
			return true, r.finish(ctx)
		}
	}

	if r.j.Swapping {
		if err := r.filesBack(); err != nil {
			return false, err
		}
		// From here on a missing database no longer means that the swap was made.
		r.j.Swapping = false
		if err := r.save(); err != nil {
			return false, err
		}
		if err := r.useEnv(); err != nil {
			return false, err
		}
	}
	r.step("files back")
	if volume {
		empty := !r.j.HadDatabase && ours
		if !empty {
			if err := start(); err != nil {
				return false, err
			}
			if !r.j.HadDatabase {
				// Unless somebody started Factory on it since, it holds nothing.
				tables, err := r.s.query(ctx, "", factoryTables)
				if err != nil {
					return false, fmt.Errorf("look at the database: %w", err)
				}
				empty = tables != "t"
			}
		}
		if empty {
			if err := errors.Join(r.s.down(ctx), r.s.run(ctx, nil, io.Discard, "volume", "rm", "--force", r.j.DatabaseVolume)); err != nil {
				return false, fmt.Errorf("remove the new database: %w", err)
			}
		} else {
			// A database that did not even start holds no restored one.
			if !ours || r.created {
				if _, err := r.s.query(ctx, "postgres", `DROP DATABASE IF EXISTS "`+r.j.RestoredDB+`" WITH (FORCE);`); err != nil {
					return false, fmt.Errorf("remove the new database: %w", err)
				}
			}
			if err := r.s.down(ctx); err != nil {
				return false, fmt.Errorf("stop the database: %w", err)
			}
		}
	}
	r.step("database back")
	return false, r.close()
}

// filesBack returns the old settings and data to their places.
func (r *restoring) filesBack() error {
	if err := os.MkdirAll(r.j.Staging, 0o700); err != nil {
		return err
	}
	aside, err := present(r.j.Aside)
	if err != nil {
		return err
	}
	data, err := present(r.j.RuntimeDir)
	if err != nil {
		return err
	}
	// Old data that was never moved has nothing beside it.
	if data && (aside || !r.j.HadRuntime) {
		if err := os.Rename(r.j.RuntimeDir, r.stagedData()); err != nil {
			return fmt.Errorf("move the restored data out: %w", err)
		}
	}
	if aside {
		if err := os.Rename(r.j.Aside, r.j.RuntimeDir); err != nil {
			return fmt.Errorf("put the old data back: %w", err)
		}
	}
	if err := syncFolder(filepath.Dir(r.j.RuntimeDir)); err != nil {
		return err
	}
	r.step("data back")
	old, err := os.ReadFile(r.asideEnv())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if ok, err := present(r.env()); err != nil {
		return err
	} else if !ok {
		if err := errors.Join(replacePrivate(r.env(), old), syncFolder(r.s.dir)); err != nil {
			return fmt.Errorf("put the old settings back: %w", err)
		}
	}
	r.step("settings back")
	return os.Remove(r.asideEnv())
}

// finish does what is left once the restored files and database are in place.
// The settings come last, so the stack cannot start before it is whole.
func (r *restoring) finish(ctx context.Context) error {
	var warnings []string
	if !r.j.HadDatabase {
		// It is the empty database the new container came with.
		if _, err := r.s.query(ctx, "postgres", `DROP DATABASE IF EXISTS "`+r.j.PreviousDB+`";`); err != nil {
			warnings = append(warnings, "An empty database named "+r.j.PreviousDB+" was left behind.")
		}
	}
	certificates := filepath.Join(r.j.Staging, entryTLS)
	if ok, _ := present(certificates); ok {
		if err := restoreTLS(ctx, r.s, certificates, r.j.Staging, r.j.Aside+".tls.tar", r.j.HadTLS); err != nil {
			warnings = append(warnings, fmt.Sprintf("The web certificates were not restored, so browsers may ask you to trust Factory again: %v", err))
		}
	}
	r.step("certificates in")
	if err := r.s.down(ctx); err != nil {
		warnings = append(warnings, fmt.Sprintf("The database container is still running: %v", err))
	}
	fresh, err := os.ReadFile(r.stagedEnv())
	if err != nil {
		return fmt.Errorf("read the restored settings: %w", err)
	}
	if err := errors.Join(replacePrivate(r.env(), fresh), syncFolder(r.s.dir)); err != nil {
		return fmt.Errorf("write %s: %w", r.env(), err)
	}
	r.step("settings in")
	// An earlier folder that was empty is not worth keeping; any other stays.
	_ = os.Remove(r.j.Aside)
	if err := r.close(); err != nil {
		return err
	}
	if r.j.HadData {
		message := "files beginning with " + r.j.Aside
		if r.j.HadDatabase {
			message += ", and the database " + r.j.PreviousDB
		}
		fmt.Fprintf(r.out, "Your earlier data was set aside: %s. It holds secrets; delete it once you are happy with the restore.\n", message)
	}
	for _, warning := range warnings {
		fmt.Fprintln(r.out, "Warning:", warning)
	}
	return nil
}

// valid tells whether the names are ones that a restore makes, as recovery
// moves and deletes what they name.
func (j restoreJournal) valid() bool {
	stamp, ok := strings.CutPrefix(j.Aside, asideName(j.RuntimeDir, ""))
	if _, err := time.Parse(stampLayout, stamp); !ok || err != nil {
		return false
	}
	staging, err := filepath.Match(stagingPattern, filepath.Base(j.Staging))
	return err == nil && staging && filepath.IsAbs(j.RuntimeDir) && filepath.Dir(j.Staging) == filepath.Dir(j.RuntimeDir) &&
		j.Project != "" && j.DatabaseVolume != "" && j.RestoredDB == restoredName(stamp) && j.PreviousDB == previousName(stamp)
}

// damagedJournal says how to go on without the record. The swap removes .env
// first and writes it last, so while it is there nothing is half changed.
func damagedJournal(env string) error {
	journal := localstack.RestoreJournal(env)
	if ok, err := present(env); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("the record of an interrupted restore, %s, is damaged. Unless you made %s again yourself, your settings, files and database belong together: delete the record and run make up", journal, env)
	}
	return fmt.Errorf("the record of an interrupted restore, %s, is damaged, and %s is missing. Do not delete anything or start Factory yet; follow \"If the record of a restore is damaged\" in docs/features/compose-backup-restore.md", journal, env)
}

// recoverRestore undoes or finishes an earlier restore of this stack that was
// killed. The caller holds the stack's lock.
func recoverRestore(ctx context.Context, s *stack, out io.Writer, step func(string)) (found bool, err error) {
	data, err := os.ReadFile(localstack.RestoreJournal(filepath.Join(s.dir, envFile)))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	r := &restoring{s: s, out: out, step: step}
	if json.Unmarshal(data, &r.j) != nil || !r.j.valid() || s.installed != nil && (r.j.Project != s.project || r.j.RuntimeDir != s.runtimeDir() || r.j.DatabaseVolume != s.project+"_postgres-data") {
		if s.installed != nil {
			return true, errors.New("the interrupted restore record is damaged or belongs to a different server; keep the server stopped and check the installation folder")
		}
		return true, damagedJournal(r.env())
	}
	if ok, err := present(r.j.Staging); err != nil {
		return true, err
	} else if ok {
		unlock, err := lockFolder(r.j.Staging)
		if err != nil {
			return true, err
		}
		defer unlock()
	}
	fmt.Fprintln(out, "An earlier restore was interrupted. Undoing it, or finishing it if it was nearly done.")
	s.project = r.j.Project
	if err := r.useEnv(); err != nil {
		return true, err
	}
	if err := s.resolve(ctx); err != nil {
		return true, err
	}
	// Going on is safer than stopping again half way.
	settled, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	finished, err := r.settle(settled, false)
	if err != nil {
		return true, fmt.Errorf("%w; %s", err, s.recoverHint())
	}
	if err := removeTree(r.j.Staging); err != nil {
		return true, err
	}
	switch {
	case finished:
		fmt.Fprintln(out, "The interrupted restore is now finished.")
	case r.j.HadData:
		fmt.Fprintln(out, "The interrupted restore was undone. Your earlier Factory is as it was.")
	default:
		if r.j.CreatedParent {
			_ = os.Remove(filepath.Dir(r.j.RuntimeDir))
		}
		fmt.Fprintln(out, "The interrupted restore was undone.")
	}
	return true, nil
}

// removeAbandonedRestores deletes unpacked backups that a killed restore left:
// they hold secrets. A restore that is still running holds a lock on its own.
func removeAbandonedRestores(dir, parent string) {
	left, _ := filepath.Glob(filepath.Join(parent, stagingPattern))
	for _, name := range left {
		if info, err := os.Lstat(name); err != nil || !info.IsDir() {
			continue
		}
		if unlock, err := lockFolder(name); err == nil {
			_ = removeTree(name)
			unlock()
		}
	}
	// Half-written settings. Only the holder of this stack's lock makes them.
	left, _ = filepath.Glob(filepath.Join(dir, envFile+"-*.partial"))
	for _, name := range left {
		_ = os.Remove(name)
	}
}

const (
	stagingPattern = ".factory-restore-*.partial"
	stampLayout    = "20060102T150405Z"
)

func restoredName(stamp string) string { return "factory_restore_" + strings.ToLower(stamp) }
func previousName(stamp string) string { return "factory_before_restore_" + strings.ToLower(stamp) }

func asideName(runtimeDir, stamp string) string { return runtimeDir + ".before-restore-" + stamp }

// restoreStamp names what this restore sets aside. An interrupted one that was
// finished a moment ago may have used the current second already.
func restoreStamp(now time.Time, runtimeDir string) (string, error) {
	for {
		stamp := now.UTC().Format(stampLayout)
		used := false
		for _, suffix := range []string{"", ".env", ".tls.tar"} {
			exists, err := present(asideName(runtimeDir, stamp) + suffix)
			if err != nil {
				return "", err
			}
			used = used || exists
		}
		if !used {
			return stamp, nil
		}
		now = now.Add(time.Second)
	}
}
