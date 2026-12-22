package stackbackup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/localstack"
)

const fakeDump = "made-up database dump"

// fakeDocker stands in for one Compose project: it tracks service states,
// volumes and databases, and can fail or run a hook at a chosen command.
type fakeDocker struct {
	t         *testing.T
	schema    int
	services  map[string]string // running, paused or stopped
	volumes   map[string]string // name to content
	databases map[string]string // name to content
	busy      []string          // successive answers to "how many jobs run"
	ready     bool              // the lasting database server was waited for
	hook      func(command string) error
	log       []string
}

func (f *fakeDocker) run(ctx context.Context, call dockerCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	args := call.Args
	if args[0] == "compose" {
		for i, arg := range args {
			if arg == "-f" {
				args = args[i+2:]
				break
			}
		}
		for args[0] == "-f" {
			args = args[2:]
		}
	}
	command := strings.Join(args, " ")
	var stdin string
	if call.Stdin != nil {
		data, err := io.ReadAll(call.Stdin)
		if err != nil {
			return err
		}
		stdin = string(data)
	}
	f.log = append(f.log, command)
	if f.hook != nil {
		if err := f.hook(command + " " + stdin); err != nil {
			return err
		}
	}
	list := func(state string) string {
		var names []string
		for name, have := range f.services {
			if have == state {
				names = append(names, name)
			}
		}
		return strings.Join(names, "\n")
	}
	var out string
	switch {
	case args[0] == "config":
		out = `{"name":"mine","volumes":{"postgres-data":{"name":"mine_postgres-data"},"task-board-tls":{"name":"mine_task-board-tls"}},"services":{"postgres":{"image":"postgres:18"}}}`
	case args[0] == "ps":
		out = list(args[len(args)-1])
	case args[0] == "pause":
		f.services[args[1]] = "paused"
	case args[0] == "unpause", args[0] == "start":
		f.services[args[1]] = "running"
	case args[0] == "stop":
		f.services[args[1]] = "stopped"
	case args[0] == "up":
		f.services["postgres"] = "running"
		if _, ok := f.volumes["mine_postgres-data"]; !ok {
			f.volumes["mine_postgres-data"], f.databases = "", map[string]string{"factory": ""}
		}
	case args[0] == "down":
		f.services = map[string]string{}
	case args[0] == "volume" && args[1] == "ls":
		for name := range f.volumes {
			out += name + "\n"
		}
	case args[0] == "volume" && args[1] == "create":
		f.volumes[args[len(args)-1]] = ""
	case args[0] == "volume" && args[1] == "rm":
		delete(f.volumes, args[len(args)-1])
		if args[len(args)-1] == "mine_postgres-data" {
			f.databases = nil
		}
	case args[0] == "run" && strings.Contains(command, "-cf"):
		out = f.volumes["mine_task-board-tls"]
	case args[0] == "run" && strings.Contains(command, "-xpf"):
		f.volumes["mine_task-board-tls"] = stdin
	case strings.Contains(command, "pg_isready"):
		f.ready = true
	case strings.Contains(command, "pg_dump"):
		out = fakeDump
	case strings.Contains(command, "pg_restore"):
		f.databases[args[len(args)-1]] = stdin
	case strings.Contains(stdin, "CREATE DATABASE"):
		if !f.ready {
			return errors.New("the first-run database server is shutting down")
		}
		f.databases[strings.Split(stdin, `"`)[1]] = ""
	case strings.Contains(stdin, "DROP DATABASE"):
		delete(f.databases, strings.Split(stdin, `"`)[1])
	case strings.Contains(stdin, "RENAME TO"):
		restored, previous := args[len(args)-2], args[len(args)-1]
		f.databases[previous] = f.databases["factory"]
		f.databases["factory"] = f.databases[restored]
		delete(f.databases, restored)
	case strings.Contains(stdin, "to_regclass"):
		out = "t"
		if args[len(args)-1] == "" && f.databases["factory"] == "" {
			out = "f"
		}
	case strings.Contains(stdin, "max(version)"):
		out = fmt.Sprint(f.schema)
	case strings.Contains(stdin, "lease_until"):
		out = "0"
		if len(f.busy) > 0 {
			out, f.busy = f.busy[0], f.busy[1:]
		}
	case strings.Contains(stdin, "pg_terminate_backend"):
	case strings.Contains(stdin, "pg_database"):
		out = "0"
		if _, ok := f.databases[strings.Split(stdin, "'")[1]]; ok {
			out = "1"
		}
	default:
		f.t.Errorf("unexpected docker command: %s", command)
	}
	if call.Stdout != nil {
		_, err := io.WriteString(call.Stdout, out)
		return err
	}
	return nil
}

func write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, composeFile), "services: {}\n")
	return dir
}

func clearSettings(t *testing.T) {
	t.Helper()
	for _, name := range []string{"FACTORY_RUNTIME_DIR", "FACTORY_PROJECTS_DIR", "COMPOSE_PROJECT_NAME"} {
		t.Setenv(name, "")
	}
}

func newStack(t *testing.T) (dir string, docker *fakeDocker) {
	t.Helper()
	clearSettings(t)
	schema, err := restjobs.PostgresSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	dir = checkout(t)
	runtime := filepath.Join(dir, ".local", "factory-runtime")
	if err := os.MkdirAll(filepath.Dir(runtime), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := localstack.Init(localstack.Options{RuntimeDir: runtime, EnvFile: filepath.Join(dir, envFile), UID: os.Getuid(), GID: os.Getgid()}); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"setup/web-passwords.json":                           "accounts",
		"setup/model-keys.json":                              "sealed key",
		"setup/downloads/one/report.pdf":                     "result",
		"projects/notes/page.md":                             "page",
		"projects/notes/.git/HEAD":                           "ref: refs/heads/main",
		"state/factory/rest-server/abc/threads/t/work.txt":   "workspace",
		"state/factory/rest-server/abc/codex-home/s.jsonl":   "session",
		"claude/projects/-work/session.jsonl":                "conversation",
		"pi/auth.json":                                       "LOGIN pi",
		"claude/.credentials.json":                           "LOGIN claude",
		"state/.claude.json":                                 "LOGIN home",
		"state/factory/rest-server/abc/codex-home/auth.json": "LOGIN codex",
		"state/factory/rest-server/check-cache/big":          "LOGIN not a login, but a cache",
	} {
		write(t, filepath.Join(runtime, name), content)
	}
	if err := os.Symlink("page.md", filepath.Join(runtime, "projects/notes/link.md")); err != nil {
		t.Fatal(err)
	}
	if err := localstack.SetEnvValue(filepath.Join(dir, envFile), "CLAUDE_CODE_OAUTH_TOKEN", "LOGIN-token"); err != nil {
		t.Fatal(err)
	}
	return dir, &fakeDocker{t: t, schema: schema,
		services:  map[string]string{"postgres": "running", "controller": "running", "worker": "running", "ui": "running"},
		volumes:   map[string]string{"mine_postgres-data": "", "mine_task-board-tls": "certificates", "someone-elses": ""},
		databases: map[string]string{"factory": "live data"},
	}
}

func (f *fakeDocker) options(dir, destination string) BackupOptions {
	return BackupOptions{Dir: dir, Destination: destination, Wait: time.Minute, Version: "test", Out: io.Discard, docker: f.run, poll: time.Millisecond}
}

func backUp(t *testing.T) (file, dir string, docker *fakeDocker) {
	t.Helper()
	dir, docker = newStack(t)
	file, err := Backup(context.Background(), docker.options(dir, filepath.Join(t.TempDir(), "backups")))
	if err != nil {
		t.Fatal(err)
	}
	return file, dir, docker
}

func bundleEntries(t *testing.T, file string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	if _, err := readBundle(context.Background(), file, 1<<20, func(header *tar.Header, content io.Reader) error {
		data, err := io.ReadAll(content)
		entries[header.Name] = string(data) + header.Linkname
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return entries
}

// tree describes every file under dir, to prove that nothing changed.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		data := ""
		if entry.Type().IsRegular() {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			data = string(raw)
		}
		fmt.Fprintf(&out, "%s %s %q\n", path, entry.Type(), data)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestBackupSavesEverythingButAgentLogins(t *testing.T) {
	file, _, docker := backUp(t)
	entries := bundleEntries(t, file)
	for name, want := range map[string]string{
		"database.dump":                                            fakeDump,
		"ui-tls.tar":                                               "certificates",
		"runtime/setup/web-passwords.json":                         "accounts",
		"runtime/setup/model-keys.json":                            "sealed key",
		"runtime/setup/downloads/one/report.pdf":                   "result",
		"projects/notes/page.md":                                   "page",
		"projects/notes/.git/HEAD":                                 "ref: refs/heads/main",
		"projects/notes/link.md":                                   "page.md",
		"runtime/state/factory/rest-server/abc/threads/t/work.txt": "workspace",
		"runtime/state/factory/rest-server/abc/codex-home/s.jsonl": "session",
		"runtime/claude/projects/-work/session.jsonl":              "conversation",
	} {
		if entries[name] != want {
			t.Errorf("%s = %q, want %q", name, entries[name], want)
		}
	}
	for _, name := range []string{"runtime/controller/model-key-secret", "runtime/controller/server.json", "runtime/shared/remote-worker-secret", "runtime/worker/remote-worker.json"} {
		if entries[name] == "" {
			t.Errorf("%s is not in the backup", name)
		}
	}
	for name, content := range entries {
		if strings.Contains(content, "LOGIN") {
			t.Errorf("the backup holds an agent login or cache in %s", name)
		}
	}
	for _, service := range []string{"postgres", "controller", "worker", "ui"} {
		if docker.services[service] != "running" {
			t.Errorf("%s is %q after the backup", service, docker.services[service])
		}
	}
}

func TestBackupIsPrivateAndNeverReplacesAnother(t *testing.T) {
	file, dir, docker := backUp(t)
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	folder, err := os.Stat(filepath.Dir(file))
	if err != nil || folder.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, %v", folder.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	open := t.TempDir()
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Backup(context.Background(), docker.options(dir, open)); err == nil {
		t.Fatal("a folder others can write to was accepted")
	}
	if _, err := Backup(context.Background(), docker.options(dir, filepath.Join(dir, ".local/factory-runtime/projects"))); err == nil {
		t.Fatal("a backup inside the data it saves was accepted")
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := openBundle(file); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("a backup others can read was accepted: %v", err)
	}
}

func TestBackupWaitsForRunningJobs(t *testing.T) {
	dir, docker := newStack(t)
	// One job runs, then none, then the Worker takes one just before its pause.
	docker.busy = []string{"1", "0", "1", "1"}
	if _, err := Backup(context.Background(), docker.options(dir, t.TempDir())); err != nil {
		t.Fatal(err)
	}
	want := []string{"pause worker", "unpause worker", "pause worker", "stop controller", "unpause worker", "stop worker", "start controller", "start worker"}
	var got []string
	for _, command := range docker.log {
		if slices.Contains(want, command) {
			got = append(got, command)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("steps = %q, want %q", got, want)
	}

	docker.busy = slices.Repeat([]string{"1"}, 1000)
	docker.log = nil
	options := docker.options(dir, t.TempDir())
	options.Wait = 5 * time.Millisecond
	if _, err := Backup(context.Background(), options); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("error = %v", err)
	}
	if slices.Contains(docker.log, "stop controller") {
		t.Fatal("the Controller stopped while a job was running")
	}
}

func TestInterruptedOrFailedBackupLeavesNoFileAndRestartsFactory(t *testing.T) {
	for _, step := range []string{"pause worker", "stop controller", "stop worker", "pg_dump", "-cf"} {
		for _, interrupted := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s interrupted=%v", step, interrupted), func(t *testing.T) {
				dir, docker := newStack(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				fired := false
				docker.hook = func(command string) error {
					if fired || !strings.Contains(command, step) || strings.HasPrefix(command, "un") {
						return nil
					}
					fired = true
					if interrupted {
						cancel()
						return ctx.Err()
					}
					return errors.New("made-up failure")
				}
				destination := t.TempDir()
				_, err := Backup(ctx, docker.options(dir, destination))
				if err == nil || interrupted && !errors.Is(err, context.Canceled) {
					t.Fatalf("error = %v", err)
				}
				if left, _ := os.ReadDir(destination); len(left) != 0 {
					t.Fatalf("left behind: %v", left)
				}
				for _, service := range []string{"postgres", "controller", "worker", "ui"} {
					if docker.services[service] != "running" {
						t.Errorf("%s is %q", service, docker.services[service])
					}
				}
			})
		}
	}
}

func TestBackupReportsWhenFactoryDoesNotStartAgain(t *testing.T) {
	dir, docker := newStack(t)
	docker.hook = func(command string) error {
		if strings.HasPrefix(command, "start controller") {
			return errors.New("made-up failure")
		}
		return nil
	}
	if _, err := Backup(context.Background(), docker.options(dir, t.TempDir())); err == nil || !strings.Contains(err.Error(), "make up") {
		t.Fatalf("error = %v", err)
	}
}

func TestErrorsDoNotShowTheDatabasePassword(t *testing.T) {
	dir, docker := newStack(t)
	env, err := localstack.ReadEnv(filepath.Join(dir, envFile))
	if err != nil {
		t.Fatal(err)
	}
	docker.hook = func(command string) error {
		if strings.Contains(command, "pg_dump") {
			return errors.New("failed with " + env["POSTGRES_PASSWORD"])
		}
		return nil
	}
	if _, err = Backup(context.Background(), docker.options(dir, t.TempDir())); err == nil || strings.Contains(err.Error(), env["POSTGRES_PASSWORD"]) {
		t.Fatalf("error = %v", err)
	}
}

func emptyTarget(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	schema, err := restjobs.PostgresSchemaVersion()
	if err != nil {
		t.Fatal(err)
	}
	return checkout(t), &fakeDocker{t: t, schema: schema, services: map[string]string{}, volumes: map[string]string{"someone-elses": ""}}
}

func (f *fakeDocker) restore(dir, file string, replace bool) error {
	return Restore(context.Background(), RestoreOptions{Dir: dir, Bundle: file, Replace: replace, Out: io.Discard, docker: f.run,
		now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }})
}

func readText(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRestoreIntoAnEmptyFolder(t *testing.T) {
	file, source, _ := backUp(t)
	dir, docker := emptyTarget(t)
	if err := docker.restore(dir, file, false); err != nil {
		t.Fatal(err)
	}
	runtime := filepath.Join(dir, ".local", "factory-runtime")
	for _, name := range []string{"setup/web-passwords.json", "setup/model-keys.json", "controller/model-key-secret", "controller/server.json", "setup/downloads/one/report.pdf", "projects/notes/page.md", "projects/notes/.git/HEAD", "projects/notes/link.md"} {
		if got, want := readText(t, filepath.Join(runtime, name)), readText(t, filepath.Join(source, ".local/factory-runtime", name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !maps(docker.databases, map[string]string{"factory": fakeDump}) || docker.volumes["mine_task-board-tls"] != "certificates" {
		t.Fatalf("databases = %v, volumes = %v", docker.databases, docker.volumes)
	}
	before, _ := localstack.ReadEnv(filepath.Join(source, envFile))
	after, err := localstack.ReadEnv(filepath.Join(dir, envFile))
	if err != nil || after["POSTGRES_PASSWORD"] != before["POSTGRES_PASSWORD"] || after["FACTORY_RUNTIME_DIR"] != runtime {
		t.Fatalf("the settings do not fit the new folder: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dir, envFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf(".env mode = %v, %v", info.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".local", ".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	// make up runs init over the result.
	if _, err := localstack.Init(localstack.Options{RuntimeDir: runtime, EnvFile: filepath.Join(dir, envFile), UID: os.Getuid(), GID: os.Getgid()}); err != nil {
		t.Fatal(err)
	}
}

func maps(got, want map[string]string) bool {
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	return string(a) == string(b)
}

func TestRestoreRefusesToOverwriteWithoutReplace(t *testing.T) {
	file, _, _ := backUp(t)
	for name, prepare := range map[string]func(dir string, docker *fakeDocker){
		"settings":        func(dir string, _ *fakeDocker) { write(t, filepath.Join(dir, envFile), "POSTGRES_PASSWORD=other\n") },
		"files":           func(dir string, _ *fakeDocker) { write(t, filepath.Join(dir, ".local/factory-runtime/a"), "mine") },
		"database volume": func(_ string, docker *fakeDocker) { docker.volumes["mine_postgres-data"] = "" },
		"certificates":    func(_ string, docker *fakeDocker) { docker.volumes["mine_task-board-tls"] = "" },
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := emptyTarget(t)
			prepare(dir, docker)
			before := tree(t, dir)
			if err := docker.restore(dir, file, false); err == nil || !strings.Contains(err.Error(), "--replace") {
				t.Fatalf("error = %v", err)
			}
			assertUntouched(t, dir, before, docker)
		})
	}
}

// assertUntouched allows only questions to Docker, never a change.
func assertUntouched(t *testing.T, dir, before string, docker *fakeDocker) {
	t.Helper()
	if after := tree(t, dir); after != before {
		t.Errorf("files changed:\n%s\nwere:\n%s", after, before)
	}
	for _, command := range docker.log {
		if command != "config --format json" && command != "volume ls --quiet" {
			t.Errorf("Docker was changed: %s", command)
		}
	}
}

func TestRestoreReplaceSetsTheOldDataAside(t *testing.T) {
	file, _, _ := backUp(t)
	dir, docker := newStack(t)
	write(t, filepath.Join(dir, ".local/factory-runtime/projects/notes/page.md"), "newer page")
	oldEnv := readText(t, filepath.Join(dir, envFile))
	if err := docker.restore(dir, file, true); err != nil {
		t.Fatal(err)
	}
	aside := filepath.Join(dir, ".local/factory-runtime.before-restore-20260102T030405Z")
	if readText(t, filepath.Join(aside, "projects/notes/page.md")) != "newer page" || readText(t, aside+".env") != oldEnv || readText(t, aside+".tls.tar") != "certificates" {
		t.Fatal("the old data was not set aside")
	}
	if readText(t, filepath.Join(dir, ".local/factory-runtime/projects/notes/page.md")) != "page" {
		t.Fatal("the page was not restored")
	}
	if !maps(docker.databases, map[string]string{"factory": fakeDump, "factory_before_restore_20260102t030405z": "live data"}) {
		t.Fatalf("databases = %v", docker.databases)
	}
}

func TestFailedRestoreChangesNothing(t *testing.T) {
	file, _, _ := backUp(t)
	for _, step := range []string{"up --detach", "CREATE DATABASE", "pg_restore", "max(version)", "RENAME TO"} {
		t.Run(step, func(t *testing.T) {
			fail := func(command string) error {
				if strings.Contains(command, step) {
					return errors.New("made-up failure")
				}
				return nil
			}
			dir, docker := emptyTarget(t)
			docker.hook = fail
			before := tree(t, dir)
			if err := docker.restore(dir, file, false); err == nil {
				t.Fatal("no error")
			}
			if after := tree(t, dir); after != before || !maps(docker.volumes, map[string]string{"someone-elses": ""}) {
				t.Fatalf("an empty folder kept %s and %v", after, docker.volumes)
			}

			dir, docker = newStack(t)
			docker.hook = fail
			before = tree(t, dir)
			if err := docker.restore(dir, file, true); err == nil || !strings.Contains(err.Error(), "make up") {
				t.Fatalf("error = %v", err)
			}
			if after := tree(t, dir); after != before || !maps(docker.databases, map[string]string{"factory": "live data"}) {
				t.Fatalf("the old Factory changed: %v", docker.databases)
			}
		})
	}
}

// rewrite copies a bundle, changing it on the way, as damage or tampering would.
func rewrite(t *testing.T, file string, change func(*tar.Header, []byte) (*tar.Header, []byte)) string {
	t.Helper()
	source, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	gz, err := gzip.NewReader(source)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "changed.tar.gz")
	if err := writePrivate(target, func(out io.Writer) error {
		zip := gzip.NewWriter(out)
		reader, writer := tar.NewReader(gz), tar.NewWriter(zip)
		for {
			header, err := reader.Next()
			if err == io.EOF {
				return errors.Join(writer.Close(), zip.Close())
			}
			if err != nil {
				return err
			}
			data, err := io.ReadAll(reader)
			if err != nil {
				return err
			}
			if header, data = change(header, data); header == nil {
				continue
			}
			header.Size = int64(len(data))
			if err := writer.WriteHeader(header); err != nil {
				return err
			}
			if _, err := writer.Write(data); err != nil {
				return err
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	return target
}

func setManifest(t *testing.T, change func(*Manifest)) func(*tar.Header, []byte) (*tar.Header, []byte) {
	return func(header *tar.Header, data []byte) (*tar.Header, []byte) {
		if header.Name == entryManifest {
			var manifest Manifest
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			change(&manifest)
			data, _ = json.Marshal(manifest)
		}
		return header, data
	}
}

func TestRestoreRefusesABadBundleAndChangesNothing(t *testing.T) {
	file, _, _ := backUp(t)
	whole := []byte(readText(t, file))
	raw := func(data []byte) string {
		name := filepath.Join(t.TempDir(), "raw.tar.gz")
		write(t, name, string(data))
		return name
	}
	flipped := slices.Clone(whole)
	flipped[len(flipped)/2] ^= 0xff
	drop := func(name string) string {
		return rewrite(t, file, func(header *tar.Header, data []byte) (*tar.Header, []byte) {
			if header.Name == name {
				return nil, nil
			}
			return header, data
		})
	}
	for name, test := range map[string]struct{ file, want string }{
		"changed byte":   {raw(flipped), "damaged"},
		"cut short":      {raw(whole[:len(whole)*2/3]), "damaged"},
		"last byte lost": {raw(whole[:len(whole)-1]), "damaged"},
		"not a backup":   {raw([]byte("hello")), "not a Factory"},
		"changed page": {rewrite(t, file, func(header *tar.Header, data []byte) (*tar.Header, []byte) {
			if header.Name == "projects/notes/page.md" {
				data = []byte("epag")
			}
			return header, data
		}), "damaged"},
		"missing page":   {drop("projects/notes/page.md"), "damaged"},
		"missing digest": {drop(entryDigest), "damaged"},
		"path outside": {rewrite(t, file, func(header *tar.Header, data []byte) (*tar.Header, []byte) {
			if header.Name == "projects/notes/page.md" {
				header.Name = "projects/../../outside"
			}
			return header, data
		}), "damaged"},
		"hard link": {rewrite(t, file, func(header *tar.Header, data []byte) (*tar.Header, []byte) {
			if header.Name == "projects/notes/page.md" {
				header.Typeflag, header.Linkname, data = tar.TypeLink, "/etc/passwd", nil
			}
			return header, data
		}), "damaged"},
		"oversized entry": {rewrite(t, file, func(header *tar.Header, data []byte) (*tar.Header, []byte) {
			if header.Name == "projects/notes/page.md" {
				data = make([]byte, 8<<20)
			}
			return header, data
		}), "holds more than it says"},
		"larger than stated":       {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Bytes-- })), "holds more than it says"},
		"more entries than stated": {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Entries-- })), "holds more than it says"},
		"smaller than stated":      {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Bytes++ })), "damaged"},
		"no size":                  {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Bytes = 0 })), "damaged"},
		"absurd size":              {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Bytes = 1 << 62 })), "damaged"},
		"more than the disk holds": {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Bytes = 1 << 49 })), "free disk space"},
		"newer schema":             {rewrite(t, file, setManifest(t, func(m *Manifest) { m.SchemaVersion++ })), "newer Factory: its database schema"},
		"newer format":             {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Version++ })), "newer Factory"},
		"other kind":               {rewrite(t, file, setManifest(t, func(m *Manifest) { m.Format = "factory-recovery-bundle" })), "not a Factory Compose backup"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, docker := emptyTarget(t)
			before := tree(t, dir)
			if err := docker.restore(dir, test.file, false); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			assertUntouched(t, dir, before, docker)

			dir, docker = newStack(t)
			before = tree(t, dir)
			if err := docker.restore(dir, test.file, true); err == nil {
				t.Fatal("--replace accepted a bad backup")
			}
			assertUntouched(t, dir, before, docker)
		})
	}
}

func TestExtractNeverWritesThroughASymbolicLink(t *testing.T) {
	outside := t.TempDir()
	file := filepath.Join(t.TempDir(), "links.tar.gz")
	if err := writePrivate(file, func(out io.Writer) error {
		w := newBundleWriter(context.Background(), out)
		manifest, _ := json.Marshal(Manifest{Format: bundleFormat, Version: 1, SchemaVersion: 1, Entries: 6, Bytes: 7})
		return errors.Join(
			w.addBytes(entryManifest, manifest), w.addBytes(entryEnv, nil), w.addBytes(entryDatabase, nil),
			w.add(&tar.Header{Name: "runtime/", Typeflag: tar.TypeDir, Mode: 0o700}, nil),
			w.add(&tar.Header{Name: "projects/", Typeflag: tar.TypeDir, Mode: 0o700}, nil),
			w.add(&tar.Header{Name: "projects/link", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777}, nil),
			w.addBytes("projects/link/file", []byte("escaped")), w.close())
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := extractBundle(context.Background(), file, t.TempDir(), 1); err == nil {
		t.Fatal("a file inside a link was accepted")
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Fatalf("wrote outside: %v", left)
	}
}
