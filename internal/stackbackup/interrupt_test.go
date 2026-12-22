package stackbackup

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/localstack"
)

// killedRestore describes one restore made by a child process, which kills
// itself with SIGKILL at the given point. Docker's state is kept in a file, as
// Docker itself outlives the command.
type killedRestore struct {
	Dir, File, State string
	Replace, Recover bool
	Installed        bool
	// KillAt counts steps and Docker commands; KillStep names one step.
	KillAt   int
	KillStep string
}

type dockerState struct {
	Services, Volumes, Databases map[string]string
	Ready                        bool
}

func (f *fakeDocker) save(name string) error {
	data, err := json.Marshal(dockerState{f.services, f.volumes, f.databases, f.ready})
	if err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o600)
}

func (f *fakeDocker) load(name string) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	var state dockerState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	f.services, f.volumes, f.databases, f.ready = state.Services, state.Volumes, state.Databases, state.Ready
	return nil
}

// TestKilledRestoreChild is the child process, not a test of its own.
func TestKilledRestoreChild(t *testing.T) {
	encoded := os.Getenv("FACTORY_TEST_KILLED_RESTORE")
	if encoded == "" {
		t.Skip("run by the tests below")
	}
	var plan killedRestore
	if err := json.Unmarshal([]byte(encoded), &plan); err != nil {
		t.Fatal(err)
	}
	schema, err := restjobs.PostgresSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	docker := &fakeDocker{t: t, schema: schema}
	if err := docker.load(plan.State); err != nil {
		t.Fatal(err)
	}
	points := 0
	point := func(name string) {
		if points++; points == plan.KillAt || name != "" && name == plan.KillStep {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	options := RestoreOptions{Dir: plan.Dir, Bundle: plan.File, Replace: plan.Replace, RecoverOnly: plan.Recover, Out: io.Discard, step: point,
		docker: func(ctx context.Context, call dockerCall) error {
			err := docker.run(ctx, call)
			if err := docker.save(plan.State); err != nil {
				t.Fatal(err)
			}
			point("")
			return err
		}}
	if plan.Installed {
		options.Installed = testInstallation(plan.Dir)
	}
	if err := Restore(context.Background(), options); err != nil {
		t.Fatal(err)
	}
}

// run reports whether the child was killed. Any other failure ends the test.
func (plan killedRestore) run(t *testing.T) (killed bool) {
	t.Helper()
	encoded, _ := json.Marshal(plan)
	command := exec.Command(os.Args[0], "-test.run=^TestKilledRestoreChild$")
	command.Env = append(os.Environ(), "FACTORY_TEST_KILLED_RESTORE="+string(encoded))
	out, err := command.CombinedOutput()
	if err == nil {
		return false
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL {
		return true
	}
	t.Fatalf("restore %+v: %v\n%s", plan, err, out)
	return false
}

// target is a folder to restore into, either empty or with a Factory in it.
type target struct {
	dir, before string
	docker      *fakeDocker
	state       string
	replace     bool
}

func newTarget(t *testing.T, replace bool) target {
	t.Helper()
	var x target
	x.replace = replace
	if replace {
		x.dir, x.docker = newStack(t)
		write(t, filepath.Join(x.dir, ".local/factory-runtime/projects/notes/page.md"), "newer page")
	} else {
		clearSettings(t)
		x.dir, x.docker = emptyTarget(t)
	}
	x.before = tree(t, x.dir)
	x.state = filepath.Join(t.TempDir(), "docker.json")
	if err := x.docker.save(x.state); err != nil {
		t.Fatal(err)
	}
	return x
}

func (x target) init(t *testing.T) error {
	_, err := localstack.Init(localstack.Options{RuntimeDir: filepath.Join(x.dir, ".local/factory-runtime"), EnvFile: filepath.Join(x.dir, envFile), UID: os.Getuid(), GID: os.Getgid()})
	return err
}

// whole reports whether settings, files and database all come from the backup
// or all from before it, and fails the test when they are mixed.
func (x target) whole(t *testing.T) (restored bool) {
	t.Helper()
	if err := x.docker.load(x.state); err != nil {
		t.Fatal(err)
	}
	page, _ := os.ReadFile(filepath.Join(x.dir, ".local/factory-runtime/projects/notes/page.md"))
	files, database := string(page) == "page", x.docker.databases["factory"] == fakeDump
	if files != database {
		t.Fatalf("half restored: files %v, database %v", files, database)
	}
	return files
}

// settled checks that nothing of the interrupted restore is left over.
func (x target) settled(t *testing.T) (restored bool) {
	t.Helper()
	restored = x.whole(t)
	for _, pattern := range []string{".local/.factory-restore-*", ".factory-restore.json", ".env-*"} {
		if left, _ := filepath.Glob(filepath.Join(x.dir, pattern)); len(left) != 0 {
			t.Fatalf("left behind: %v", left)
		}
	}
	for name := range x.docker.databases {
		if strings.HasPrefix(name, "factory_restore_") || !x.replace && name != "factory" {
			t.Fatalf("left behind: database %s", name)
		}
	}
	if restored {
		if x.replace {
			old, _ := filepath.Glob(filepath.Join(x.dir, ".local/factory-runtime.before-restore-*"))
			if len(old) != 3 {
				t.Fatalf("the old data was not all set aside: %v", old)
			}
		}
		if x.docker.volumes["mine_task-board-tls"] != "certificates" {
			t.Fatal("the certificates are missing")
		}
	} else {
		if !x.replace {
			_ = os.Remove(filepath.Join(x.dir, ".local"))
			if !maps(x.docker.volumes, map[string]string{"someone-elses": ""}) {
				t.Fatalf("volumes left: %v", x.docker.volumes)
			}
		} else if !maps(x.docker.databases, map[string]string{"factory": "live data"}) {
			t.Fatalf("databases = %v", x.docker.databases)
		}
		if after := tree(t, x.dir); after != x.before {
			t.Fatalf("the files are not as before:\n%s\nwere:\n%s", after, x.before)
		}
	}
	if restored || x.replace {
		if err := x.init(t); err != nil {
			t.Fatalf("make up fails afterwards: %v", err)
		}
	}
	return restored
}

func eachTarget(t *testing.T, test func(t *testing.T, replace bool)) {
	for name, replace := range map[string]bool{"empty": false, "replace": true} {
		t.Run(name, func(t *testing.T) { test(t, replace) })
	}
}

func TestRestoreKilledAtAnyPointIsUndoneOrFinished(t *testing.T) {
	file, _, _ := backUp(t)
	eachTarget(t, func(t *testing.T, replace bool) {
		undone, finished := 0, 0
		for at := 1; ; at++ {
			x := newTarget(t, replace)
			plan := killedRestore{Dir: x.dir, File: file, State: x.state, Replace: replace, KillAt: at}
			if !plan.run(t) {
				break
			}
			// Without .env Compose refuses to start. With it, all must be whole.
			env, _ := present(filepath.Join(x.dir, envFile))
			if env {
				x.whole(t)
			}
			if journal, _ := present(localstack.RestoreJournal(filepath.Join(x.dir, envFile))); journal {
				before := tree(t, x.dir)
				if err := x.init(t); err == nil || !strings.Contains(err.Error(), "make restore RECOVER=1") {
					t.Fatalf("point %d: make up went on: %v", at, err)
				}
				if _, err := Backup(context.Background(), x.docker.options(x.dir, t.TempDir())); err == nil || !strings.Contains(err.Error(), "make restore RECOVER=1") {
					t.Fatalf("point %d: a backup went on: %v", at, err)
				}
				if tree(t, x.dir) != before {
					t.Fatalf("point %d: a refused command changed something", at)
				}
			} else if !env && replace {
				t.Fatalf("point %d: the settings are gone and nothing says so", at)
			}
			killedRestore{Dir: x.dir, State: x.state, Recover: true}.run(t)
			if x.settled(t) {
				finished++
			} else {
				undone++
			}
		}
		if undone < 10 || finished < 4 {
			t.Fatalf("undone %d times and finished %d times", undone, finished)
		}
	})
}

func TestRecoveryCanItselfBeKilled(t *testing.T) {
	file, _, _ := backUp(t)
	for step, want := range map[string]bool{"database loaded": false, "settings aside": false, "data aside": false, "data in": false, "database in": true, "settings in": true} {
		t.Run(step, func(t *testing.T) {
			eachTarget(t, func(t *testing.T, replace bool) {
				x := newTarget(t, replace)
				if !(killedRestore{Dir: x.dir, File: file, State: x.state, Replace: replace, KillStep: step}).run(t) {
					t.Fatal("not killed")
				}
				// Each attempt gets one point further than the one before.
				for at := 1; (killedRestore{Dir: x.dir, State: x.state, Recover: true, KillAt: at}).run(t); at++ {
					if at > 100 {
						t.Fatal("recovery never ends")
					}
				}
				if got := x.settled(t); got != want {
					t.Fatalf("finished = %v, want %v", got, want)
				}
			})
		})
	}
}

func TestNextRestoreRecoversAndGoesOn(t *testing.T) {
	file, _, _ := backUp(t)
	for _, step := range []string{"unpacked", "database loaded", "data aside", "database in"} {
		t.Run(step, func(t *testing.T) {
			x := newTarget(t, true)
			plan := killedRestore{Dir: x.dir, File: file, State: x.state, Replace: true, KillStep: step}
			if !plan.run(t) {
				t.Fatal("not killed")
			}
			plan.KillStep = ""
			if plan.run(t) || !x.whole(t) {
				t.Fatal("not restored")
			}
			if left, _ := filepath.Glob(filepath.Join(x.dir, ".local/.factory-restore-*")); len(left) != 0 {
				t.Fatalf("left behind: %v", left)
			}
		})
	}
}

func TestARunningRestoreIsLeftAlone(t *testing.T) {
	file, _, _ := backUp(t)
	dir, docker := emptyTarget(t)
	parent := filepath.Join(dir, ".local")
	running, abandoned := filepath.Join(parent, ".factory-restore-1.partial"), filepath.Join(parent, ".factory-restore-2.partial")
	write(t, filepath.Join(running, "env"), "secret")
	write(t, filepath.Join(abandoned, "env"), "secret")
	unlock, err := lockFolder(running)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := docker.restore(dir, file, false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := present(filepath.Join(running, "env")); !ok {
		t.Error("the folder of a running restore was removed")
	}
	if ok, _ := present(abandoned); ok {
		t.Error("an abandoned folder was kept")
	}

	// A second restore of the same stack does not start either.
	dir, docker = newStack(t)
	unlockStack, err := lockFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlockStack()
	if err := docker.restore(dir, file, true); err == nil || !strings.Contains(err.Error(), "is running") || len(docker.log) != 0 {
		t.Fatalf("error = %v, commands = %v", err, docker.log)
	}
}

func TestUndecidedRestoreNamesTheRecoveryCommand(t *testing.T) {
	file, _, _ := backUp(t)
	x := newTarget(t, true)
	dead := false
	x.docker.hook = func(command string) error {
		if dead = dead || strings.Contains(command, "RENAME TO"); dead {
			return errors.New("Docker went away")
		}
		return nil
	}
	if err := x.docker.restore(x.dir, file, true); err == nil || !strings.Contains(err.Error(), "make restore RECOVER=1") {
		t.Fatalf("error = %v", err)
	}
	if err := x.docker.save(x.state); err != nil {
		t.Fatal(err)
	}
	killedRestore{Dir: x.dir, State: x.state, Recover: true}.run(t)
	if x.settled(t) {
		t.Fatal("a swap that never happened was finished")
	}
}

func TestRestoreNeedsFreeDiskSpace(t *testing.T) {
	file, _, _ := backUp(t)
	manifest, err := readManifest(context.Background(), file, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var stated, count int64
	if _, err := readBundle(context.Background(), file, 1<<20, func(header *tar.Header, _ io.Reader) error {
		count++
		stated += header.Size
		return nil
	}); err != nil || manifest.Entries != count || manifest.Bytes != stated {
		t.Fatalf("manifest states %d entries and %d bytes, found %d and %d: %v", manifest.Entries, manifest.Bytes, count, stated, err)
	}
	need := uint64(manifest.Bytes) + uint64(manifest.Entries)*4096
	for _, short := range []uint64{0, 1} {
		dir, docker := emptyTarget(t)
		before := tree(t, dir)
		err := Restore(context.Background(), RestoreOptions{Dir: dir, Bundle: file, Out: io.Discard, docker: docker.run,
			free: func(string) (uint64, error) { return need - short, nil }})
		if short == 0 {
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "free disk space") {
			t.Fatalf("error = %v", err)
		}
		assertUntouched(t, dir, before, docker)
	}
}

func TestBackupTriesAgainWhenAFileChanges(t *testing.T) {
	for _, changes := range []int{1, 5} {
		t.Run(strconv.Itoa(changes), func(t *testing.T) {
			dir := t.TempDir()
			name := filepath.Join(dir, "page.md")
			write(t, name, "page")
			manifest, passes := Manifest{Format: bundleFormat, Version: bundleVersion}, 0
			fill := func(w *bundleWriter, _ io.Writer) error {
				if passes++; passes <= 2*changes {
					write(t, name, strings.Repeat("x", passes))
				}
				return w.addFile("projects/page.md", name)
			}
			err := writeStable(context.Background(), &manifest, filepath.Join(t.TempDir(), "partial"), io.Discard, time.Millisecond, fill)
			if changes == 1 && (err != nil || passes != 4) || changes == 5 && (!errors.Is(err, errChanged) || passes != 6) {
				t.Fatalf("error = %v after %d passes", err, passes)
			}
		})
	}
}

func TestPublishWithoutHardLinksNeverReplacesAFile(t *testing.T) {
	noLinks := func(old, new string) error { return &os.LinkError{Op: "link", Old: old, New: new, Err: syscall.EPERM} }
	for name, link := range map[string]func(string, string) error{"links": os.Link, "no links": noLinks} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			partial, file := filepath.Join(dir, "partial"), filepath.Join(dir, "backup.tar.gz")
			write(t, partial, "new")
			if err := publish(partial, file, link); err != nil || readText(t, file) != "new" {
				t.Fatalf("error = %v", err)
			}
			_ = os.Remove(partial)
			write(t, partial, "newer")
			if err := publish(partial, file, link); !errors.Is(err, os.ErrExist) || readText(t, file) != "new" {
				t.Fatalf("an earlier backup was replaced: %v", err)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
				t.Fatalf("left behind: %v", left)
			}
		})
	}
}

func TestRestoreComparesTheDatabaseNames(t *testing.T) {
	file, _, _ := backUp(t)
	for name, prepare := range map[string]func(t *testing.T, dir string, docker *fakeDocker){
		"only settings": func(t *testing.T, dir string, _ *fakeDocker) {
			write(t, filepath.Join(dir, envFile), "POSTGRES_PASSWORD=other\nPOSTGRES_DB=other\n")
		},
		"only a volume and an exported name": func(t *testing.T, _ string, docker *fakeDocker) {
			docker.volumes["mine_postgres-data"], docker.databases = "", map[string]string{"factory": ""}
			t.Setenv("POSTGRES_USER", "other")
		},
		"nothing but an exported name": func(t *testing.T, _ string, _ *fakeDocker) { t.Setenv("POSTGRES_DB", "other") },
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := emptyTarget(t)
			prepare(t, dir, docker)
			before := tree(t, dir)
			if err := docker.restore(dir, file, true); err == nil || !strings.Contains(err.Error(), "use a different POSTGRES_") {
				t.Fatalf("error = %v", err)
			}
			assertUntouched(t, dir, before, docker)
		})
	}
}

func TestASandboxedStackIsStoppedWithItsOverlay(t *testing.T) {
	file, _, _ := backUp(t)
	dir, docker := newStack(t)
	write(t, filepath.Join(dir, sandboxComposeFile), "services: {}\n")
	if err := localstack.SetEnvValue(filepath.Join(dir, envFile), "FACTORY_SANDBOX", "1"); err != nil {
		t.Fatal(err)
	}
	var downs []bool
	run := func(ctx context.Context, call dockerCall) error {
		if slices.Contains(call.Args, "down") {
			downs = append(downs, slices.Contains(call.Args, sandboxComposeFile))
		}
		return docker.run(ctx, call)
	}
	if err := Restore(context.Background(), RestoreOptions{Dir: dir, Bundle: file, Replace: true, Out: io.Discard, docker: run}); err != nil {
		t.Fatal(err)
	}
	if len(downs) != 2 || !downs[0] {
		t.Fatalf("stopped with the overlay: %v", downs)
	}
}

func TestADamagedRecordIsNeverActedOn(t *testing.T) {
	file, _, _ := backUp(t)
	for name, damage := range map[string]func(j map[string]any) []byte{
		"half written": func(map[string]any) []byte { return []byte(`{"project":"mi`) },
		"empty":        func(map[string]any) []byte { return nil },
		"no project":   func(j map[string]any) []byte { delete(j, "project"); return encode(j) },
		"other staging": func(j map[string]any) []byte {
			j["staging"] = filepath.Dir(j["staging"].(string))
			return encode(j)
		},
		"other data":  func(j map[string]any) []byte { j["runtime_dir"] = "/home"; return encode(j) },
		"other aside": func(j map[string]any) []byte { j["aside"] = "/home"; return encode(j) },
		"other time": func(j map[string]any) []byte {
			j["aside"] = j["runtime_dir"].(string) + ".before-restore-../x"
			return encode(j)
		},
		"no volume":      func(j map[string]any) []byte { delete(j, "database_volume"); return encode(j) },
		"other database": func(j map[string]any) []byte { j["restored_database"] = `x"; DROP DATABASE "factory`; return encode(j) },
	} {
		for step, want := range map[string]string{"journal": "delete the record and run make up", "data aside": "If the record of a restore is damaged"} {
			t.Run(name+" after "+step, func(t *testing.T) {
				x := newTarget(t, true)
				if !(killedRestore{Dir: x.dir, State: x.state, File: file, Replace: true, KillStep: step}).run(t) {
					t.Fatal("the restore was not killed")
				}
				record := filepath.Join(x.dir, ".factory-restore.json")
				data, err := os.ReadFile(record)
				if err != nil {
					t.Fatal(err)
				}
				if info, err := os.Stat(record); err != nil || info.Mode().Perm() != 0o600 {
					t.Fatalf("record: %v, %v", info, err)
				}
				var j map[string]any
				if err := json.Unmarshal(data, &j); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(record, damage(j), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := x.docker.load(x.state); err != nil {
					t.Fatal(err)
				}
				before := tree(t, x.dir)
				if err := x.docker.restore(x.dir, file, true); err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v", err)
				}
				if after := tree(t, x.dir); after != before {
					t.Fatalf("files changed:\n%s\nwere:\n%s", after, before)
				}
			})
		}
	}
}

func encode(j map[string]any) []byte {
	data, _ := json.Marshal(j)
	return data
}

// The guide for a damaged record relies on this: while .env is away, the
// restored database keeps its own name exactly until it is the live one, and
// the unpacked files are in staging exactly until they are the data in place.
func TestWhatIsLeftTellsHowFarARestoreGot(t *testing.T) {
	file, _, _ := backUp(t)
	for step, want := range map[string]struct {
		staged, live bool
		undo         string
	}{
		"settings aside": {staged: true}, "data aside": {staged: true}, "data in": {}, "database in": {live: true}, "certificates in": {live: true},
		// Killed again while it is undone, before the settings are back.
		"data in, data back": {staged: true, undo: "data back"},
	} {
		for name, lost := range map[string]string{"all": "", "no data folder": ".local/factory-runtime"} {
			t.Run(step+" "+name, func(t *testing.T) {
				x := newTarget(t, true)
				if lost != "" {
					if err := os.RemoveAll(filepath.Join(x.dir, lost)); err != nil {
						t.Fatal(err)
					}
				}
				first, _, _ := strings.Cut(step, ", ")
				if !(killedRestore{Dir: x.dir, State: x.state, File: file, Replace: true, KillStep: first}).run(t) {
					t.Fatal("the restore was not killed")
				}
				if want.undo != "" && !(killedRestore{Dir: x.dir, State: x.state, Recover: true, KillStep: want.undo}).run(t) {
					t.Fatal("the recovery was not killed")
				}
				if err := x.docker.load(x.state); err != nil {
					t.Fatal(err)
				}
				page, _ := os.ReadFile(filepath.Join(x.dir, ".local/factory-runtime/projects/notes/page.md"))
				if restored := string(page) == "page"; restored == want.staged {
					t.Fatalf("restored files in place: %v", restored)
				}
				if _, err := os.Stat(filepath.Join(x.dir, envFile)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf(".env: %v", err)
				}
				staged, _ := filepath.Glob(filepath.Join(x.dir, ".local/.factory-restore-*.partial/runtime"))
				waiting := false
				for name := range x.docker.databases {
					waiting = waiting || strings.HasPrefix(name, "factory_restore_")
				}
				if (len(staged) == 1) != want.staged || waiting == want.live || (x.docker.databases["factory"] == fakeDump) != want.live {
					t.Fatalf("staged %v, databases %v", staged, x.docker.databases)
				}
			})
		}
	}
}
