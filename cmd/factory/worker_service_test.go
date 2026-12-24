package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/server"
)

const testWorkerKey = "fake-worker-secret-for-an-installation-only"

type workerFixture struct {
	workerService
	dir, source, bin, projects, stack           string
	server                                      *httptest.Server
	output                                      bytes.Buffer
	commands                                    []string
	running, container, refused, lingers, stale bool
	fail                                        string
}

func workerFixtureWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func workerFixtureRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newWorkerFixture(t *testing.T) *workerFixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), `name "100%"`)
	f := &workerFixture{dir: filepath.Join(root, "stack"), bin: filepath.Join(root, "tools")}
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("PATH", f.bin)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	w, err := newWorkerService(&f.output)
	if err != nil {
		t.Fatal(err)
	}
	f.workerService = w
	f.uid = 1000
	f.program = filepath.Join(f.bin, "factory")
	f.command = f.fakeCommand
	f.sandbox = func(context.Context, restserver.RemoteWorkerConfig) error { return nil }
	f.source = filepath.Join(f.dir, "my data", "shared", "remote-worker-secret")
	f.projects = filepath.Join(f.dir, "my projects #1")
	workerFixtureWrite(t, f.source, testWorkerKey)
	workerFixtureWrite(t, filepath.Join(f.dir, "my data", "checkout", "README"), "keep")
	workerFixtureWrite(t, filepath.Join(f.projects, "note"), "keep")
	f.agent(t, "pi")
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/worker/probe" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		switch r.Header.Get("Authorization") {
		case "Bearer " + testWorkerKey, "Bearer " + testWorkerKey + "2":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(f.server.Close)
	f.compose = f.fakeCompose
	bind := func(source, target string) string {
		return fmt.Sprintf(`{"type":"bind","source":%q,"target":%q}`, source, target)
	}
	f.stack = fmt.Sprintf(`{"services":{"controller":{"ports":[{"host_ip":"127.0.0.1","target":8080,"published":%q}]},"worker":{"volumes":[%s,%s,%s,%s]}}}`,
		strings.TrimPrefix(f.server.URL, "http://127.0.0.1:"), bind("/var/run/docker.sock", "/var/run/docker.sock"), bind(filepath.Dir(f.source), "/run/factory-secrets"),
		bind(filepath.Join(f.dir, "my data", "checkout"), "/var/lib/factory/checkouts/local"), bind(f.projects, "/var/lib/factory/projects"))
	return f
}

func (f *workerFixture) agent(t *testing.T, name string) {
	path := filepath.Join(f.bin, name)
	workerFixtureWrite(t, path, "not run")
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
}

func (f *workerFixture) fakeCompose(dir string, args ...string) (string, error) {
	switch {
	case dir != f.dir:
		return "", fmt.Errorf("asked in %s", dir)
	case args[0] == "config":
		return f.stack, nil
	case f.container:
		return "container-id", nil
	}
	return "", nil
}

func (f *workerFixture) fakeCommand(name string, args ...string) (string, error) {
	command := name + " " + strings.Join(args, " ")
	f.commands = append(f.commands, command)
	if f.fail != "" && strings.Contains(command, f.fail) {
		f.fail = ""
		return "", errors.New("fake failure")
	}
	switch name {
	case "loginctl":
		if args[0] == "show-user" && f.lingers {
			return "yes\n", nil
		}
		if f.refused {
			return "", errors.New("refused")
		}
	case "systemctl":
		if slices.Contains(args, "restart") {
			f.running = true
		}
		if slices.Contains(args, "disable") || slices.Contains(args, "stop") {
			f.running = false
		}
		if slices.Contains(args, "show") && f.running {
			stamp := time.Now().Unix()
			if f.stale {
				stamp -= 1000
			}
			return fmt.Sprintf("ActiveState=active\nStatusText=Connected %d\n", stamp), nil
		}
	default:
		panic(command)
	}
	return "", nil
}
func (f *workerFixture) start(extra ...string) error {
	return f.run(append([]string{"install", "--compose-dir", f.dir}, extra...))
}

func TestWorkerServiceLifecycle(t *testing.T) {
	f := newWorkerFixture(t)
	f.refused = true
	f.agent(t, "gemini")
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	cfg, err := restserver.LoadRemoteWorkerConfig(f.config)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HostSandbox == nil || !cfg.HostSandbox.Enabled || cfg.ProjectsFolder != f.projects || cfg.HarnessProfiles["pi"].Executable != filepath.Join(f.bin, "pi") || len(cfg.HarnessProfiles) != 1 || cfg.ControllerBaseURL != f.server.URL {
		t.Fatal("unexpected Worker configuration")
	}
	if workerFixtureRead(t, f.secret) != testWorkerKey || cfg.SharedSecretFile != f.secret {
		t.Fatal("wrong secret copy")
	}
	for _, path := range []string{f.secret, f.config} {
		for p, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700} {
			if info, err := os.Stat(p); err != nil || info.Mode().Perm() != mode {
				t.Fatalf("unsafe mode: %s", p)
			}
		}
	}
	unit := workerFixtureRead(t, f.unit)
	for _, want := range []string{`name \"100%%\"/tools/factory" worker remote --config "`, `name \"100%%\"/config/factory/host-worker/worker.json"`, `Environment="PATH=`, `name \"100%%\"/tools"`, "Type=notify"} {
		if !strings.Contains(unit, want) {
			t.Errorf("missing %q in unit", want)
		}
	}
	if !strings.Contains(f.output.String(), "loginctl enable-linger 1000") || !strings.Contains(f.output.String(), "skipped") || !strings.Contains(f.output.String(), workerLog) {
		t.Fatal("missing guidance")
	}
	f.output.Reset()
	if err := f.run([]string{"status", "--json"}); err != nil {
		t.Fatal(err)
	}
	var status workerStatus
	if json.Unmarshal(f.output.Bytes(), &status) != nil || !status.Connected || !status.Running || !status.Sandbox || !slices.Equal(status.Agents, []string{"pi"}) {
		t.Fatal("invalid status")
	}
	f.stale = true
	if f.run([]string{"status"}) == nil {
		t.Fatal("stale report accepted")
	}
	f.stale = false
	f.lingers = true
	workerFixtureWrite(t, f.config, strings.NewReplacer(`"job_timeout": "5m"`, `"job_timeout": "20m"`, `"max_concurrent_jobs": 1`, `"max_concurrent_jobs": 2`).Replace(workerFixtureRead(t, f.config)))
	f.output.Reset()
	f.program += "-new"
	f.agent(t, "codex")
	workerFixtureWrite(t, f.source, testWorkerKey+"2")
	if err := f.start("--no-sandbox"); err != nil {
		t.Fatal(err)
	}
	next, err := restserver.LoadRemoteWorkerConfig(f.config)
	if err != nil || next.WorkerID != cfg.WorkerID || len(next.HarnessProfiles) != 3 || next.Limits.JobTimeout != "20m" || next.MaxConcurrentJobs != 2 || next.HostSandbox != nil || workerFixtureRead(t, f.secret) != testWorkerKey+"2" || !strings.Contains(workerFixtureRead(t, f.unit), "factory-new") {
		t.Fatalf("update failed: %v", err)
	}
	if !strings.Contains(f.output.String(), "everything this account can") {
		t.Fatal("missing warning")
	}
	if strings.Contains(f.output.String(), "enable-linger") {
		t.Fatal("asked for lingering that is already on")
	}
	if strings.Contains(workerFixtureRead(t, f.unit)+workerFixtureRead(t, f.config)+strings.Join(f.commands, " ")+f.output.String(), testWorkerKey) {
		t.Fatal("secret escaped")
	}
	f.server.Close()
	if f.run([]string{"status"}) == nil {
		t.Fatal("away server accepted")
	}
	if err := f.run([]string{"uninstall"}); err != nil {
		t.Fatal(err)
	}
	if f.running || workerFixtureRead(t, f.source) != testWorkerKey+"2" || workerFixtureRead(t, filepath.Join(f.projects, "note")) != "keep" {
		t.Fatal("uninstall damaged user files or left service running")
	}
	for _, path := range []string{f.unit, f.config, f.secret} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("left %s", path)
		}
	}
	if err := f.run([]string{"status"}); err == nil || !strings.Contains(err.Error(), "no Worker is installed") {
		t.Fatalf("status without a Worker = %v", err)
	}
	workerFixtureWrite(t, f.secret, testWorkerKey)
	if err := f.run([]string{"uninstall"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.secret); !os.IsNotExist(err) {
		t.Fatal("half install remains")
	}
}

func TestWorkerServicePreflight(t *testing.T) {
	for reason, change := range map[string]func(*workerFixture){
		"root":         func(f *workerFixture) { f.uid = 0 },
		"systemd":      func(f *workerFixture) { f.fail = "Version" },
		"COMPOSE_FILE": func(f *workerFixture) { f.container = true },
		"put COMPOSE_FILE": func(f *workerFixture) {
			f.stack = strings.Replace(f.stack, `"host_ip":"127.0.0.1"`, `"host_ip":"0.0.0.0"`, 1)
		},
		"from 1 to 65535": func(f *workerFixture) {
			f.stack = strings.Replace(f.stack, `"published":"`, `"published":"9`, 1)
		},
		"folders on this computer": func(f *workerFixture) {
			f.stack = strings.Replace(f.stack, `"type":"bind","source":"`+"/", `"type":"volume","source":"`+"/", -1)
		},
		"update Docker Compose": func(f *workerFixture) { f.stack = "old" },
		"rejected":              func(f *workerFixture) { workerFixtureWrite(t, f.source, strings.Repeat("x", 40)) },
		"did not answer":        func(f *workerFixture) { f.server.Close() },
		"no supported agent":    func(f *workerFixture) { t.Setenv("PATH", f.dir) },
		"access": func(f *workerFixture) {
			if err := os.Rename(f.projects, f.projects+"-gone"); err != nil {
				t.Fatal(err)
			}
		},
		"install bubblewrap": func(f *workerFixture) {
			f.sandbox = func(context.Context, restserver.RemoteWorkerConfig) error { return errors.New("install bubblewrap") }
		},
	} {
		t.Run(reason, func(t *testing.T) {
			f := newWorkerFixture(t)
			change(f)
			err := f.start()
			if err == nil || !strings.Contains(err.Error(), reason) {
				t.Fatalf("expected %s: %v", reason, err)
			}
			for _, p := range []string{f.unit, f.config, f.secret} {
				if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
					t.Fatalf("preflight wrote %s", p)
				}
			}
			if reason == "install bubblewrap" {
				if err := f.start("--no-sandbox"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestWorkerUpdateRollback(t *testing.T) {
	for _, step := range []string{"secret", "worker.json", workerUnit, "daemon-reload", "enable ", "restart ", "StatusText"} {
		t.Run(step, func(t *testing.T) {
			f := newWorkerFixture(t)
			if err := f.start(); err != nil {
				t.Fatal(err)
			}
			old := map[string]string{}
			for _, p := range []string{f.unit, f.secret, f.config} {
				old[p] = workerFixtureRead(t, p)
			}
			f.agent(t, "claude")
			workerFixtureWrite(t, f.source, testWorkerKey+"2")
			f.program += "-new"
			f.rename = func(from, to string) error {
				if filepath.Base(to) == step {
					return errors.New("disk failure")
				}
				return os.Rename(from, to)
			}
			if step != workerUnit {
				f.fail = step
			}
			if err := f.start(); err == nil {
				t.Fatal("expected failure")
			}
			if !f.running {
				t.Fatal("previous Worker not running")
			}
			for path, data := range old {
				if workerFixtureRead(t, path) != data {
					t.Fatalf("did not restore %s", path)
				}
			}
		})
	}
}

func TestWorkerFirstInstallLeavesNothingWhenItCannotStart(t *testing.T) {
	f := newWorkerFixture(t)
	f.fail = "restart "
	if err := f.start(); err == nil {
		t.Fatal("expected start failure")
	}
	for _, p := range []string{f.unit, f.secret, f.config} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("left %s", p)
		}
	}
}

func TestWorkerInstallKeepsSandboxFoldersAndDropsAgentsThatAreGone(t *testing.T) {
	f := newWorkerFixture(t)
	f.agent(t, "codex")
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	workerFixtureWrite(t, f.config, strings.Replace(workerFixtureRead(t, f.config), `"enabled": true`, fmt.Sprintf(`"enabled": true, "read_only": [%q]`, tools), 1))
	if err := os.Remove(filepath.Join(f.bin, "codex")); err != nil {
		t.Fatal(err)
	}
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	cfg, err := restserver.LoadRemoteWorkerConfig(f.config)
	if err != nil || cfg.HostSandbox == nil || !slices.Equal(cfg.HostSandbox.ReadOnly, []string{tools}) || len(cfg.HarnessProfiles) != 1 {
		t.Fatalf("second install = %+v, %v", cfg, err)
	}
	workerFixtureWrite(t, f.config, "broken")
	if err := f.start(); err == nil || !strings.Contains(err.Error(), "correct or delete "+f.config) || workerFixtureRead(t, f.config) != "broken" {
		t.Fatalf("install over a broken config = %v", err)
	}
}

func TestWorkerServiceLeavesAUnitItDidNotMake(t *testing.T) {
	f := newWorkerFixture(t)
	workerFixtureWrite(t, f.unit, "[Service]\nExecStart=/bin/true\n")
	for _, args := range [][]string{{"install", "--compose-dir", f.dir}, {"uninstall"}} {
		if err := f.run(args); err == nil || !strings.Contains(err.Error(), "not managed by") {
			t.Fatalf("%s = %v", args[0], err)
		}
	}
	if workerFixtureRead(t, f.unit) != "[Service]\nExecStart=/bin/true\n" || f.running {
		t.Fatal("changed the unit")
	}
}

func TestComposeRunsInTheStackFolderAndSaysWhatWentWrong(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	workerFixtureWrite(t, filepath.Join(bin, "docker"), "#!/bin/sh\n[ \"$2\" = config ] && pwd && exit\necho no such file >&2; exit 1\n")
	if err := os.Chmod(filepath.Join(bin, "docker"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got, err := composeCommand(dir, "config"); err != nil || strings.TrimSpace(got) != dir {
		t.Fatalf("ran in %q, %v", got, err)
	}
	if _, err := composeCommand(dir, "ps"); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("error = %v", err)
	}
}

func TestWorkerInstallSaysWhichAgentsNeedAKey(t *testing.T) {
	const claude, codex = "Claude Code cannot see your own sign-in", "Codex never uses your own sign-in"
	for _, test := range []struct {
		agents        []string
		arguments     []string
		claude, codex bool
	}{
		{},
		{agents: []string{"claude", "codex"}, claude: true, codex: true},
		{agents: []string{"claude", "codex"}, arguments: []string{"--no-sandbox"}, codex: true},
	} {
		f := newWorkerFixture(t)
		for _, name := range test.agents {
			f.agent(t, name)
		}
		if err := f.start(test.arguments...); err != nil {
			t.Fatal(err)
		}
		if said := f.output.String(); strings.Contains(said, claude) != test.claude || strings.Contains(said, codex) != test.codex {
			t.Errorf("%v %v said %q", test.agents, test.arguments, said)
		}
	}
}
