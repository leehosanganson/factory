package stackbackup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/localstack"
)

func testInstallation(dir string) LoadInstallation {
	return func(Manifest) (Installation, error) {
		return Installation{Project: "mine", Runtime: filepath.Join(dir, "runtime"), Files: []string{composeFile, sandboxComposeFile}, Environment: []string{"FACTORY_WORKER_IMAGE=test"}}, nil
	}
}

func installedFixture(t *testing.T) (string, *fakeDocker) {
	dir, d := newStack(t)
	runtime := filepath.Join(dir, "runtime")
	if err := os.Rename(filepath.Join(dir, ".local/factory-runtime"), runtime); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "installation.json"), "{}")
	for key, value := range map[string]string{"FACTORY_RUNTIME_DIR": runtime, "FACTORY_ADMIN_USERNAME": "owner", "FACTORY_UI_BIND": "0.0.0.0", "FACTORY_DOCKER_GID": "123"} {
		if err := localstack.SetEnvValue(filepath.Join(dir, envFile), key, value); err != nil {
			t.Fatal(err)
		}
	}
	return dir, d
}

func installedArchive(t *testing.T) string {
	dir, d := installedFixture(t)
	opts := d.options(dir, t.TempDir())
	opts.Installed = testInstallation(dir)
	file, err := Backup(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestInstalledBackupServiceState(t *testing.T) {
	for _, mode := range []string{"running", "stopped", "busy", "cancel", "failure"} {
		t.Run(mode, func(t *testing.T) {
			dir, d := installedFixture(t)
			opts := d.options(dir, t.TempDir())
			opts.Installed = testInstallation(dir)
			t.Setenv("FACTORY_RUNTIME_DIR", "/not-this-stack")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch mode {
			case "stopped":
				for k := range d.services {
					d.services[k] = "stopped"
				}
			case "busy":
				d.busy = []string{"1"}
				opts.Wait = 0
			case "cancel", "failure":
				d.hook = func(cmd string) error {
					if strings.Contains(cmd, "pg_dump") {
						if mode == "cancel" {
							cancel()
							return ctx.Err()
						}
						return errors.New("failed")
					}
					return nil
				}
			default:
				d.busy = []string{"1", "0"}
			}
			file, err := Backup(ctx, opts)
			if mode == "running" || mode == "stopped" {
				if err != nil {
					t.Fatal(err)
				}
				if bundleEntries(t, file)["projects/notes/page.md"] != "page" {
					t.Fatal("missing page")
				}
			} else if entries, _ := os.ReadDir(opts.Destination); err == nil || len(entries) != 0 {
				t.Fatalf("%v: %v", entries, err)
			}
			want := "running"
			if mode == "stopped" {
				want = "stopped"
			}
			for name, state := range d.services {
				if state != want {
					t.Errorf("%s is %s", name, state)
				}
			}
		})
	}
}

func TestInstalledArchiveBoundaries(t *testing.T) {
	installed := installedArchive(t)
	checkout, _, _ := backUp(t)
	newer := rewrite(t, installed, setManifest(t, func(m *Manifest) { m.SchemaVersion++ }))
	for file, reason := range map[string]string{checkout: "factory compose restore", newer: "newer Factory"} {
		dir := filepath.Join(t.TempDir(), "new")
		err := Restore(t.Context(), RestoreOptions{Dir: dir, Installed: testInstallation(dir), Bundle: file, Out: io.Discard})
		if _, stat := os.Stat(dir); err == nil || !strings.Contains(err.Error(), reason) || !os.IsNotExist(stat) {
			t.Fatalf("%s: %v, %v", reason, err, stat)
		}
	}
	dir, d := emptyTarget(t)
	before := tree(t, dir)
	if err := d.restore(dir, installed, false); err == nil || !strings.Contains(err.Error(), "factory server restore") || tree(t, dir) != before {
		t.Fatal(err)
	}
}

func TestKilledInstalledRestore(t *testing.T) {
	file := installedArchive(t)
	eachTarget(t, func(t *testing.T, replace bool) {
		for _, step := range []string{"journal", "database started", "database loaded", "recorded", "settings aside", "data aside", "data in", "database in", "certificates in", "settings in"} {
			t.Run(step, func(t *testing.T) {
				var dir string
				var d *fakeDocker
				if replace {
					dir, d = installedFixture(t)
					write(t, filepath.Join(dir, "runtime/projects/notes/page.md"), "old")
				} else {
					dir, d = emptyTarget(t)
					write(t, filepath.Join(dir, "installation.json"), "{}")
				}
				state := filepath.Join(t.TempDir(), "state")
				if err := d.save(state); err != nil {
					t.Fatal(err)
				}
				plan := killedRestore{Dir: dir, State: state, File: file, Replace: replace, Installed: true, KillStep: step}
				if !plan.run(t) {
					t.Fatal("step not reached")
				}
				opts := d.options(dir, t.TempDir())
				opts.Installed = testInstallation(dir)
				if _, err := Backup(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "factory server restore --recover") {
					t.Fatal(err)
				}
				if err := d.load(state); err != nil {
					t.Fatal(err)
				}
				if err := Restore(t.Context(), RestoreOptions{Dir: dir, Installed: testInstallation(dir), RecoverOnly: true, docker: d.run, Out: io.Discard}); err != nil {
					t.Fatal(err)
				}
				page, _ := os.ReadFile(filepath.Join(dir, "runtime/projects/notes/page.md"))
				if step == "database in" || step == "certificates in" || step == "settings in" {
					if string(page) != "page" || d.databases["factory"] != fakeDump {
						t.Fatal("did not finish")
					}
				} else if replace {
					if string(page) != "old" || d.databases["factory"] != "live data" {
						t.Fatal("did not roll back")
					}
				} else if len(page) != 0 || len(d.databases) != 0 {
					t.Fatal("left data behind")
				}
				if err := localstack.CheckNoRestore(filepath.Join(dir, envFile)); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
}
