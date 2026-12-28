package launcher

import (
	"bytes"
	"context"
	"encoding/pem"
	"flag"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/localstack"
	"github.com/leehosanganson/factory/internal/stackbackup"
)

// The fake Docker runs the real runtime setup in a test subprocess. Keep all
// its controls beside the executable so it needs no inherited test variables.
const serverDocker = `#!/bin/sh
set -eu
bin=${0%/*}
echo "$* ${FACTORY_WORKER_IMAGE-}" >> "$bin/calls"
if test -f "$bin/kill" && test -f upgrade.json && grep -q '"Phase":"'"$(cat "$bin/kill")"'"' upgrade.json; then
 case "$*" in
   *pg_dump*|*' postgres controller'|*pg_restore*|*' --no-build') kill -9 "$PPID"; exit 1;;
 esac
fi
if env | grep -q 'inherited-danger'; then exit 9; fi
case "$*" in
 'compose version'*) if test -e "$bin/old"; then echo v2.24.3; else echo v2.24.4; fi;;
 info*) if test -e "$bin/windows"; then echo windows; else echo linux; fi;;
 ps*) if test -e "$bin/container"; then echo xyz; fi;;
 'volume ls'*) if test -e "$bin/volume"; then echo xyz; fi
   if test -e "$bin/data"; then echo test-server_postgres-data; fi;;
 compose*' config --format json') echo '{"name":"test-server","volumes":{"postgres-data":{"name":"test-server_postgres-data"},"task-board-tls":{"name":"test-server_task-board-tls"}},"services":{"postgres":{"image":"postgres:18"}}}';;
 compose*' up --detach --wait postgres') exit 0;;
 compose*pg_dump*) test ! -e "$bin/nodump"; echo dump;;
 compose*' ps --services --status running') if test -e "$bin/running"; then echo postgres controller ui; fi;;
 compose*' worker --check') test ! -e "$bin/badworker";;
 compose*pg_restore*) test ! -e "$bin/norestore"; grep -q dump;;
 compose*psql*)
   case "$(cat)" in
     *to_regclass*) echo t;;
     *'max(version)'*) echo 1;;
     *lease_until*) echo 0;;
   esac;;
 'image inspect'*)
   test ! -e "$bin/noimages"
   test ! -e "$bin/noimages"
   case "$*" in *sandbox-agent*) test ! -e "$bin/missing";; esac
   printf 'sha256:%064d\n' 123;;
 run*stat*) test ! -e "$bin/socket"; echo 987;;
 run*)
   while test "$1" != init; do shift; done; shift
   exec "$bin/setup" -test.run=^TestServerSetupProcess$ -- "$@";;
 compose*' restart '*) test ! -e "$bin/norestart";;
 pull*) if test -e "$bin/offline"; then echo 'registry unreachable' >&2; exit 1; fi;;
 compose*' up '*)
   case "$*" in
    *' postgres controller') test ! -e "$bin/badcontroller";;
    *' --no-build') test ! -e "$bin/noopen";;
   esac
   test -s runtime/setup/admin-password || test -s runtime/setup/web-passwords.json
   grep -qx FACTORY_SIGN_IN=required .env
   grep -qx FACTORY_ADMIN_PASSWORD_FILE=/var/lib/factory/setup/admin-password .env
   if test -e runtime/setup/admin-password; then head -1 runtime/setup/admin-password; fi
   test ! -e "$bin/interrupted";;
 compose*' cp '*) for dest do :; done; cp "$bin/ca" "$dest";;
 compose*' logs '*) head -1 runtime/setup/admin-password;;
esac
`

func TestServerSetupProcess(t *testing.T) {
	if len(flag.Args()) == 0 {
		return
	}
	var o localstack.Options
	f := flag.NewFlagSet("setup", flag.ExitOnError)
	f.StringVar(&o.RuntimeDir, "runtime-dir", "", "")
	f.StringVar(&o.EnvFile, "env-file", "", "")
	f.StringVar(&o.Harness, "harness", "", "")
	f.StringVar(&o.SandboxImage, "sandbox-image", "", "")
	f.IntVar(&o.DockerGID, "docker-gid", -1, "")
	if err := f.Parse(flag.Args()); err != nil {
		t.Fatal(err)
	}
	if _, err := localstack.Init(o); err != nil {
		t.Fatal(err)
	}
}

type fixtureServer struct {
	home, bin string
	out       bytes.Buffer
}

func serverFixture(t *testing.T) *fixtureServer {
	t.Helper()
	s := &fixtureServer{home: filepath.Join(t.TempDir(), "server"), bin: t.TempDir()}
	writeExecutable(t, filepath.Join(s.bin, "docker"), serverDocker)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(s.bin, "setup")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", s.bin+":"+os.Getenv("PATH"))
	t.Setenv("FACTORY_HOME", s.home)
	t.Setenv("FACTORY_PROJECT", "test-server")
	t.Setenv("FACTORY_IMAGE_TAG", "dev")
	t.Setenv("FACTORY_SKIP_PULL", "1")
	for _, key := range []string{"FACTORY_UI_HOSTNAME", "FACTORY_UI_BIND", "FACTORY_UI_PORT", "FACTORY_PUBLIC", "FACTORY_RUNTIME_DIR", "FACTORY_ADMIN_USERNAME", "FACTORY_ADMIN_PASSWORD_FILE", "FACTORY_ADMIN_PASSWORD", "FACTORY_REGISTRY"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	for _, key := range []string{"POSTGRES_PASSWORD", "CLAUDE_CREDENTIALS_FILE", "CLAUDE_CODE_OAUTH_TOKEN", "FACTORY_CONTROLLER_IMAGE", "FACTORY_WORKER_IMAGE", "FACTORY_UI_IMAGE", "COMPOSE_FILE", "COMPOSE_PROJECT_NAME", "FACTORY_SIGN_IN", "FACTORY_PROJECTS_DIR"} {
		t.Setenv(key, "inherited-danger")
	}
	return s
}
func (s *fixtureServer) run(t *testing.T, f InstallFlags) {
	t.Helper()
	if err := Server(t.Context(), "install", "dev", f, &s.out); err != nil {
		t.Fatal(err)
	}
}
func (s *fixtureServer) mark(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.bin, name), nil, 0600); err != nil {
		t.Fatal(err)
	}
}
func serverRead(t *testing.T, dir, name string) string {
	t.Helper()
	d, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(d)
}

func TestServerInstallLifecycle(t *testing.T) {
	s := serverFixture(t)
	s.mark(t, "interrupted")
	if err := Server(t.Context(), "install", "dev", InstallFlags{}, &s.out); err == nil || !strings.Contains(err.Error(), "launcher.log") {
		t.Fatalf("interrupted: %v", err)
	}
	if err := os.Remove(filepath.Join(s.bin, "interrupted")); err != nil {
		t.Fatal(err)
	}
	const file = "runtime/setup/admin-password"
	pw := serverRead(t, s.home, file)
	if len(pw) < 40 {
		t.Fatal("short password")
	}
	env := serverRead(t, s.home, ".env")
	if !strings.Contains(env, "FACTORY_DOCKER_GID=987") || !strings.Contains(env, "FACTORY_SANDBOX_IMAGE=sha256:") || strings.Contains(env, "FACTORY_UI_BIND=") {
		t.Fatal("wrong sandbox or bind settings")
	}
	s.run(t, InstallFlags{})
	if !strings.Contains(s.out.String(), "Username: admin") || !strings.Contains(s.out.String(), "https://localhost:") || !strings.Contains(s.out.String(), filepath.Join(s.home, file)) {
		t.Fatal(s.out.String())
	}
	for _, p := range []string{"", "runtime", "runtime/setup", "installation.json", ".env", "launcher.log", file, "docker-compose.yaml", "docker-compose.sandbox.yaml"} {
		info, err := os.Stat(filepath.Join(s.home, p))
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0600)
		if info.IsDir() {
			want = 0700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: %v", p, info.Mode())
		}
	}
	if env != serverRead(t, s.home, ".env") {
		t.Fatal("repeat changed settings or secrets")
	}
	s.run(t, InstallFlags{Harness: "codex", Sandbox: "off"})
	s.run(t, InstallFlags{})
	if readEnv(filepath.Join(s.home, ".env"))["FACTORY_SANDBOX"] != "0" {
		t.Fatal("sandbox not disabled")
	}
	for _, action := range []string{"status", "stop", "logs", "uninstall"} {
		if err := Server(t.Context(), action, "dev", InstallFlags{}, &s.out); err != nil {
			t.Fatal(err)
		}
	}
	calls := serverRead(t, s.bin, "calls")
	for _, want := range []string{"--project-name test-server", "--harness claude --sandbox-image sha256:", "--docker-gid 987", "factory-sandbox-agent:pin-000000000000", "docker-compose.sandbox.yaml down", "--harness codex", "ps --all", " stop ", " logs ", "docker-compose.yaml down"} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %s in %s", want, calls)
		}
	}
	if strings.Count(calls, "--harness codex") != 2 || strings.Contains(calls, "--volumes") || strings.Contains(calls, "volume rm") || strings.Contains(calls, "pull ") || !strings.Contains(s.out.String(), "docker volume rm test-server_postgres-data test-server_task-board-tls") || serverRead(t, s.home, file) != pw {
		t.Fatal("uninstall, harness, or image mismatch")
	}
	if strings.Contains(calls+s.out.String()+serverRead(t, s.home, "launcher.log")+env, pw) {
		t.Fatal("password leaked")
	}
}

func TestServerShare(t *testing.T) {
	s := serverFixture(t)
	ca := httptest.NewTLSServer(nil)
	defer ca.Close()
	if err := os.WriteFile(filepath.Join(s.bin, "ca"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	original := waitPublic
	defer func() { waitPublic = original }()
	checks := 0
	waitPublic = func(ctx context.Context, name string) error { checks++; return nil }
	s.run(t, InstallFlags{Share: "factory.home.arpa", Sandbox: "off"})
	if !strings.Contains(s.out.String(), "Root certificate:") || serverRead(t, s.home, "runtime/factory-root-ca.crt") != serverRead(t, s.bin, "ca") {
		t.Fatal("missing CA")
	}
	owner := filepath.Join(s.home, "runtime/setup/web-passwords.json")
	if err := os.WriteFile(owner, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	s.run(t, InstallFlags{Share: "factory.example.com", Public: true})
	s.run(t, InstallFlags{})
	s.run(t, InstallFlags{Share: "other.example.com"})
	if checks != 3 || !strings.Contains(s.out.String(), "https://other.example.com/ui") {
		t.Fatal(s.out.String())
	}
	s.run(t, InstallFlags{Share: "off"})
	env := readEnv(filepath.Join(s.home, ".env"))
	if env["FACTORY_UI_BIND"] != "" || env["FACTORY_PUBLIC"] != "" || env["FACTORY_UI_HOSTNAME"] != "" || env["FACTORY_SIGN_IN"] != "required" || serverRead(t, s.home, "runtime/setup/web-passwords.json") != "existing" {
		t.Fatal("share off changed login or kept sharing")
	}
	calls := serverRead(t, s.bin, "calls")
	if strings.Count(calls, "docker-compose.public.yaml up") != 3 || strings.Count(calls, "root.crt") != 1 || strings.Contains(calls, "root.key") || strings.Contains(calls, "sandbox-agent") {
		t.Fatal(calls)
	}
}

func TestServerStartsAfterInitialPasswordIsDeleted(t *testing.T) {
	s := serverFixture(t)
	s.run(t, InstallFlags{})
	password := filepath.Join(s.home, "runtime/setup/admin-password")
	if err := os.Remove(password); err != nil {
		t.Fatal(err)
	}
	if err := Server(t.Context(), "install", "dev", InstallFlags{}, &s.out); err == nil || !strings.Contains(err.Error(), "before the account was created") {
		t.Fatalf("no account and no password: %v", err)
	}
	if err := os.WriteFile(filepath.Join(s.home, "runtime/setup/web-passwords.json"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	s.out.Reset()
	s.run(t, InstallFlags{})
	if _, err := os.Lstat(password); !os.IsNotExist(err) {
		t.Fatal("wrote a password that does not match the account")
	}
	if out := s.out.String(); !strings.Contains(out, "Username: admin") || strings.Contains(out, "password file") {
		t.Fatal(out)
	}
}

func TestServerReportsAnUnfinishedChange(t *testing.T) {
	s := serverFixture(t)
	if err := os.WriteFile(filepath.Join(s.bin, "ca"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	fails := func(f InstallFlags) {
		t.Helper()
		err := Server(t.Context(), "install", "dev", f, &s.out)
		if err == nil || !strings.Contains(err.Error(), "may still be running") || !strings.Contains(err.Error(), "factory server stop") {
			t.Fatalf("does not warn about the earlier settings: %v", err)
		}
	}
	status := func() string {
		t.Helper()
		s.out.Reset()
		if err := Server(t.Context(), "status", "dev", InstallFlags{}, &s.out); err != nil {
			t.Fatal(err)
		}
		return s.out.String()
	}
	s.run(t, InstallFlags{})
	fails(InstallFlags{Share: "factory.home.arpa"})
	s.mark(t, "interrupted")
	fails(InstallFlags{Share: "off"})
	if out := status(); strings.Contains(out, "localhost") || !strings.Contains(out, "did not finish") {
		t.Fatalf("claims to be private while it may be shared: %s", out)
	}
	if err := os.Remove(filepath.Join(s.bin, "interrupted")); err != nil {
		t.Fatal(err)
	}
	s.run(t, InstallFlags{})
	if out := status(); !strings.Contains(out, "https://localhost:") || !strings.Contains(out, "Sandbox: on") {
		t.Fatal(out)
	}

	s.mark(t, "norestart")
	fails(InstallFlags{Harness: "codex"})
	if err := os.Remove(filepath.Join(s.bin, "norestart")); err != nil {
		t.Fatal(err)
	}
	before := strings.Count(serverRead(t, s.bin, "calls"), " restart worker")
	s.run(t, InstallFlags{})
	if strings.Count(serverRead(t, s.bin, "calls"), " restart worker") != before+1 {
		t.Fatal("the retry left the Worker on the earlier agent")
	}
	s.run(t, InstallFlags{})
	if strings.Count(serverRead(t, s.bin, "calls"), " restart worker") != before+1 {
		t.Fatal("restarted the Worker when nothing changed")
	}

	s.run(t, InstallFlags{Sandbox: "off"})
	s.run(t, InstallFlags{Sandbox: "on"})
	calls := strings.Split(strings.TrimSpace(serverRead(t, s.bin, "calls")), "\n")
	if last := calls[len(calls)-1]; !strings.Contains(last, "docker-compose.sandbox.yaml up") || readEnv(filepath.Join(s.home, ".env"))["FACTORY_SANDBOX"] != "1" {
		t.Fatalf("sandbox not back on: %s", last)
	}
}

func TestServerExplainsAFailedPull(t *testing.T) {
	s := serverFixture(t)
	t.Setenv("FACTORY_SKIP_PULL", "")
	s.mark(t, "noimages")
	s.mark(t, "offline")
	if err := Server(t.Context(), "install", "dev", InstallFlags{}, &s.out); err == nil || !strings.Contains(err.Error(), "registry unreachable") {
		t.Fatalf("hides the reason: %v", err)
	}
	if _, err := os.Lstat(s.home); !os.IsNotExist(err) {
		t.Fatal("wrote files before the images were ready")
	}
}

func TestServerOwnerAndImages(t *testing.T) {
	s := serverFixture(t)
	t.Setenv("FACTORY_HOME", "")
	t.Setenv("XDG_DATA_HOME", filepath.Dir(s.home))
	s.home = filepath.Join(filepath.Dir(s.home), "factory-server")
	t.Setenv("FACTORY_REGISTRY", "registry.example:5000/team")
	t.Setenv("FACTORY_IMAGE_TAG", "v1.2.3")
	t.Setenv("FACTORY_SKIP_PULL", "")
	file := filepath.Join(t.TempDir(), "owner")
	const password = "test-owner-password-for-setup"
	if err := os.WriteFile(file, []byte(password+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// WriteFile applies the umask; set the mode explicitly so the test does not depend on it.
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_ADMIN_USERNAME", "alice")
	t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", file)
	if err := Server(t.Context(), "install", "dev", InstallFlags{}, &s.out); err == nil {
		t.Fatal("accepted insecure input")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	s.run(t, InstallFlags{})
	os.Unsetenv("FACTORY_ADMIN_USERNAME")
	os.Unsetenv("FACTORY_ADMIN_PASSWORD_FILE")
	for _, key := range []string{"FACTORY_REGISTRY"} {
		saved := os.Getenv(key)
		t.Setenv(key, "different")
		if err := Server(t.Context(), "install", "dev", InstallFlags{}, &s.out); err == nil || !strings.Contains(err.Error(), key+" differs") {
			t.Fatalf("%s ignored: %v", key, err)
		}
		if err := Server(t.Context(), "stop", "dev", InstallFlags{}, &s.out); err != nil {
			t.Fatalf("%s blocks stopping the server: %v", key, err)
		}
		t.Setenv(key, saved)
	}
	s.mark(t, "offline")
	s.run(t, InstallFlags{})
	calls := serverRead(t, s.bin, "calls")
	if strings.Count(calls, "pull --quiet registry.example:5000/team/factory-sandbox-agent:v1.2.3") != 1 || strings.Contains(calls, "helper") {
		t.Fatal(calls)
	}
	if strings.Count(s.out.String(), "Username: alice") != 2 || serverRead(t, s.home, "runtime/setup/admin-password") != password {
		t.Fatal("owner not preserved")
	}
	if strings.Contains(calls+s.out.String()+serverRead(t, s.home, "launcher.log")+serverRead(t, s.home, ".env"), password) {
		t.Fatal("owner password exposed")
	}
}

func TestInstalledBackupRestore(t *testing.T) {
	s := serverFixture(t)
	old := waitPublic
	waitPublic = func(context.Context, string) error { return nil }
	defer func() { waitPublic = old }()
	s.run(t, InstallFlags{Public: true, Share: "source.example.com", Harness: "codex"})
	s.mark(t, "data")
	for name, value := range map[string]string{"setup/web-passwords.json": "accounts", "setup/model-keys.json": "sealed", "projects/page": "content"} {
		if err := os.WriteFile(filepath.Join(s.home, "runtime", name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file, err := BackupServer(t.Context(), stackbackup.BackupOptions{Destination: t.TempDir(), Out: &s.out})
	if err != nil {
		t.Fatal(err)
	}
	calls := serverRead(t, s.bin, "calls")
	if !strings.Contains(calls, "-f docker-compose.public.yaml -f docker-compose.sandbox.yaml config --format json") || !strings.Contains(calls, "--project-name test-server") {
		t.Fatal(calls)
	}
	options := stackbackup.RestoreOptions{Bundle: file, Out: &s.out}
	if err := RestoreServer(t.Context(), "dev", options); err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("existing: %v", err)
	}
	options.Replace = true
	if err := RestoreServer(t.Context(), "dev", options); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.out.String(), "runtime.before-restore-") || !strings.Contains(s.out.String(), "factory_before_restore_") {
		t.Fatal(s.out.String())
	}
	s.out.Reset()
	s.run(t, InstallFlags{})
	if !strings.Contains(s.out.String(), "https://source.example.com/ui") || strings.Contains(s.out.String(), "password file") {
		t.Fatal(s.out.String())
	}
	target := serverFixture(t)
	options.Replace = false
	options.Out = &target.out
	t.Setenv("FACTORY_IMAGE_TAG", "target")
	// A damaged backup fails after the new installation is saved, and must not block the next try.
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	damaged := options
	damaged.Bundle = filepath.Join(t.TempDir(), filepath.Base(file))
	if err := os.WriteFile(damaged.Bundle, data[:len(data)-10], 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreServer(t.Context(), "dev", damaged); err == nil {
		t.Fatal("restored a damaged backup")
	}
	if _, exists, err := loadInstallation(target.home); !exists || err != nil {
		t.Fatalf("the damaged backup was refused too early for this test: %v", err)
	}
	if err := RestoreServer(t.Context(), "dev", options); err != nil {
		t.Fatal(err)
	}
	target.run(t, InstallFlags{})
	if saved, _, err := loadInstallation(target.home); err != nil || saved.Harness != "codex" {
		t.Fatalf("the new server lost its coding agent: %+v %v", saved, err)
	}
	env := readEnv(filepath.Join(target.home, ".env"))
	if env["FACTORY_PUBLIC"] != "" || env["FACTORY_UI_BIND"] != "" || env["FACTORY_UI_HOSTNAME"] != "" || env["FACTORY_DOCKER_GID"] != "987" || !strings.Contains(target.out.String(), "https://localhost:") || strings.Contains(target.out.String(), "password file") || strings.Contains(target.out.String(), "make ") || !strings.Contains(serverRead(t, target.bin, "calls"), "factory-worker:target") {
		t.Fatal(target.out.String())
	}
	for _, name := range []string{"setup/web-passwords.json", "setup/model-keys.json", "controller/model-key-secret", "projects/page"} {
		if serverRead(t, target.home, "runtime/"+name) != serverRead(t, s.home, "runtime/"+name) {
			t.Error(name)
		}
	}
	// An existing server keeps its own coding agent.
	target.run(t, InstallFlags{Harness: "claude"})
	options.Replace = true
	if err := RestoreServer(t.Context(), "dev", options); err != nil {
		t.Fatal(err)
	}
	if saved, _, err := loadInstallation(target.home); err != nil || saved.Harness != "claude" {
		t.Fatalf("the restore changed the coding agent: %+v %v", saved, err)
	}
}

func TestInstalledLockAndRestoreGuard(t *testing.T) {
	s := serverFixture(t)
	s.run(t, InstallFlags{})
	unlock, err := stackbackup.LockServer(s.home)
	if err != nil {
		t.Fatal(err)
	}
	err = Server(t.Context(), "install", "dev", InstallFlags{Sandbox: "off"}, &s.out)
	unlock()
	if err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatal(err)
	}
	if err := os.WriteFile(localstack.RestoreJournal(filepath.Join(s.home, ".env")), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "stop", "status", "uninstall", "backup", "start"} {
		switch action {
		case "backup":
			_, err = BackupServer(t.Context(), stackbackup.BackupOptions{})
		case "start":
			err = Start(t.Context(), Options{Home: s.home})
		default:
			err = Server(t.Context(), action, "dev", InstallFlags{}, &s.out)
		}
		if err == nil || !strings.Contains(err.Error(), "factory server restore --recover") || strings.Contains(err.Error(), "make ") {
			t.Fatalf("%s: %v", action, err)
		}
	}
}

func upgradeFixture(t *testing.T) *fixtureServer {
	s := serverFixture(t)
	s.run(t, InstallFlags{Harness: "codex"})
	s.mark(t, "data")
	s.mark(t, "running")
	if err := os.WriteFile(filepath.Join(s.home, composeFileName), []byte("# original\n"+serverRead(t, s.home, composeFileName)), 0600); err != nil {
		t.Fatal(err)
	}
	s.out.Reset()
	return s
}

func (s *fixtureServer) change(t *testing.T, action, version string, yes bool) error {
	t.Helper()
	return Server(t.Context(), action, version, InstallFlags{Yes: yes}, &s.out)
}

func TestUpgradeFailures(t *testing.T) {
	for _, tc := range []struct {
		marker, want string
		restore      bool
	}{
		{"offline", "images", false}, {"nodump", "backup", false}, {"badcontroller", "Controller", true}, {"badworker", "Worker", true}, {"noopen", "factory server rollback", false},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			s := upgradeFixture(t)
			s.mark(t, tc.marker)
			t.Setenv("FACTORY_SKIP_PULL", "0")
			before := serverRead(t, s.home, ".env")
			err := s.change(t, "upgrade", "v2.0.0", false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%v: %s", err, s.out.String())
			}
			calls := serverRead(t, s.bin, "calls")
			if strings.Contains(calls, "pg_restore") != tc.restore || strings.Contains(calls, "stop controller") != (tc.marker != "offline") {
				t.Fatal(calls)
			}
			if tc.marker == "nodump" && !strings.Contains(calls, "start controller") {
				t.Fatal(calls)
			}
			installed, _, err := loadInstallation(s.home)
			if err != nil || (installed.Tag == "dev") != (tc.marker != "noopen") || before != serverRead(t, s.home, ".env") {
				t.Fatalf("wrong version or settings: %+v %v", installed, err)
			}
			if tc.restore != strings.Contains(s.out.String(), "The upgrade failed: the new "+tc.want) || strings.Contains(calls, "logs --no-color --tail 50 controller") != (tc.marker == "badcontroller") {
				t.Fatal(s.out.String(), calls)
			}
			if tc.restore && (!strings.HasPrefix(serverRead(t, s.home, composeFileName), "# original") || !strings.Contains(calls, "--no-build "+imageRef(DefaultRegistry, "worker", "dev"))) {
				t.Fatal(calls)
			}
		})
	}
}

func TestUpgradeRollback(t *testing.T) {
	s := upgradeFixture(t)
	old := waitPublic
	waitPublic = func(context.Context, string) error { return nil }
	defer func() { waitPublic = old }()
	s.run(t, InstallFlags{Share: "example.test", Public: true})
	original := "# saved\n" + serverRead(t, s.home, composeFileName)
	if err := os.WriteFile(filepath.Join(s.home, composeFileName), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(s.home, "runtime/projects/page")
	write := func(data string) {
		if err := os.WriteFile(page, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("before")
	if err := s.change(t, "install", "v1.10.0", false); err != nil || serverRead(t, s.home, composeFileName) != original || !strings.Contains(s.out.String(), "factory server upgrade") {
		t.Fatal(err, s.out.String())
	}
	if err := s.change(t, "upgrade", "v1.10.0", false); err != nil {
		t.Fatal(err, s.out.String())
	}
	installed, _, err := loadInstallation(s.home)
	if err != nil || installed.Tag != "v1.10.0" || !installed.Public || installed.Share != "example.test" || installed.Harness != "codex" || installed.Sandbox != "on" {
		t.Fatal(installed, err)
	}
	calls := serverRead(t, s.bin, "calls")
	if a, b, c := strings.Index(calls, "--no-build postgres controller"), strings.Index(calls, "worker --check"), strings.LastIndex(calls, "--no-build "+imageRef(DefaultRegistry, "worker", "v1.10.0")); a < 0 || b < a || c < b {
		t.Fatal(calls)
	}
	if err := s.change(t, "upgrade", "v1.10.0", false); err != nil || !strings.Contains(s.out.String(), "already") {
		t.Fatal(err)
	}
	if err := s.change(t, "upgrade", "v1.9.0", false); err == nil || !strings.Contains(err.Error(), "rollback") || serverRead(t, s.bin, "calls") != calls {
		t.Fatal(err)
	}
	write("after")
	// Logins are not in the backup, so going back must keep the current ones.
	login := filepath.Join(s.home, "runtime/pi/auth.json")
	if err := os.WriteFile(login, []byte("login"), 0600); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(s.home, ".env")
	if err := os.WriteFile(env, []byte(serverRead(t, s.home, ".env")+"OPENAI_API_KEY=kept-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.change(t, "rollback", "v1.10.0", false); err == nil || !strings.Contains(err.Error(), "--yes") || !strings.Contains(s.out.String(), "changes since") || serverRead(t, s.bin, "calls") != calls {
		t.Fatal(err, s.out.String())
	}
	s.mark(t, "noimages")
	if err := s.change(t, "rollback", "v1.10.0", true); err == nil || !strings.Contains(err.Error(), "nothing was changed") || strings.Contains(serverRead(t, s.bin, "calls"), "pg_restore") {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.bin, "noimages")); err != nil {
		t.Fatal(err)
	}
	if err := s.change(t, "rollback", "v1.10.0", true); err != nil {
		t.Fatal(err, s.out.String())
	}
	if serverRead(t, s.home, "runtime/pi/auth.json") != "login" || strings.Count(serverRead(t, s.home, ".env"), "OPENAI_API_KEY=kept-key\n") != 1 {
		t.Fatal("lost the agent logins")
	}
	if err := RestoreServer(t.Context(), "v1.10.0", stackbackup.RestoreOptions{Bundle: "unused", Replace: true, Out: &s.out}); err == nil {
		t.Fatal("restored with another version")
	}
	aside, _ := filepath.Glob(filepath.Join(s.home, "runtime.before-restore-*/projects/page"))
	if len(aside) != 1 || serverRead(t, filepath.Dir(aside[0]), "page") != "after" || serverRead(t, s.home, "runtime/projects/page") != "before" {
		t.Fatal(aside)
	}
	for _, action := range []string{"status", "stop", "install"} {
		if err := s.change(t, action, "v1.10.0", false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := BackupServer(t.Context(), stackbackup.BackupOptions{Destination: t.TempDir(), Out: &s.out}); err != nil {
		t.Fatal(err)
	}
	if serverRead(t, s.home, composeFileName) != original || !strings.Contains(serverRead(t, s.home, ".env"), "FACTORY_PUBLIC=1") {
		t.Fatal("lost old settings")
	}
	if strings.Contains(s.out.String(), "make ") || strings.Contains(s.out.String()+serverRead(t, s.bin, "calls"), readEnv(filepath.Join(s.home, ".env"))["POSTGRES_PASSWORD"]) {
		t.Fatal("unsafe output")
	}
}

func TestStoppedUpgradeAndRetention(t *testing.T) {
	s := serverFixture(t)
	s.run(t, InstallFlags{Sandbox: "off"})
	s.mark(t, "data")
	var first string
	for _, tag := range []string{"blue", "green", "yellow"} {
		t.Setenv("FACTORY_IMAGE_TAG", tag)
		if err := s.change(t, "upgrade", "dev", false); err != nil {
			t.Fatal(err)
		}
		u, err := readUpgrade(s.home)
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = u.Last.Backup
			if err := os.WriteFile(filepath.Join(filepath.Dir(first), "factory-backup-other.tar.gz"), []byte("mine"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, path := range []string{u.Last.Backup, filepath.Join(s.home, "upgrade.json"), filepath.Dir(u.Last.Backup)} {
			if st, err := os.Stat(path); err != nil || st.Mode().Perm()&0077 != 0 {
				t.Fatal(path, err)
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(s.home, "upgrades/*/factory-backup-test-*.tar.gz"))
	if _, err := os.Stat(first); !os.IsNotExist(err) || len(files) != 2 || serverRead(t, filepath.Dir(first), "factory-backup-other.tar.gz") != "mine" {
		t.Fatal(files, err)
	}
	calls := serverRead(t, s.bin, "calls")
	if strings.Count(calls, "--no-build "+DefaultRegistry) != 1 {
		t.Fatal("started a stopped server", calls)
	}
	// Someone started the server after the upgrade, so going back starts it too.
	s.mark(t, "running")
	if err := s.change(t, "rollback", "dev", true); err != nil {
		t.Fatal(err)
	}
	calls = serverRead(t, s.bin, "calls")
	if strings.Count(calls, "--no-build "+DefaultRegistry) != 2 || strings.Contains(calls, "--no-build gateway") || !strings.Contains(s.out.String(), "server is stopped") {
		t.Fatal(calls)
	}
}

func TestFailedAutomaticRollback(t *testing.T) {
	s := upgradeFixture(t)
	s.mark(t, "badworker")
	s.mark(t, "norestore")
	err := s.change(t, "upgrade", "v2.0.0", false)
	if err == nil || !strings.Contains(err.Error(), ".tar.gz") || !strings.Contains(err.Error(), "factory server rollback") || !strings.Contains(serverRead(t, s.bin, "calls"), " stop ") {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.bin, "norestore")); err != nil {
		t.Fatal(err)
	}
	if err := s.change(t, "rollback", "v2.0.0", false); err != nil {
		t.Fatal(err)
	}
}

func TestKilledUpgrade(t *testing.T) {
	if action := os.Getenv("TEST_UPGRADE_CHILD"); action != "" {
		t.Fatal(Server(t.Context(), action, "v2.0.0", InstallFlags{Yes: true}, os.Stdout))
	}
	for _, phase := range []string{"saving", "changing", "opening", "restoring", "restored"} {
		t.Run(phase, func(t *testing.T) {
			s := upgradeFixture(t)
			action, retry := "upgrade", "rollback"
			if phase == "restoring" || phase == "restored" {
				if err := s.change(t, "upgrade", "v2.0.0", false); err != nil {
					t.Fatal(err)
				}
				action = "rollback"
			}
			if phase == "opening" {
				retry = "upgrade"
			}
			marker := filepath.Join(s.bin, "kill")
			if err := os.WriteFile(marker, []byte(phase), 0600); err != nil {
				t.Fatal(err)
			}
			child := exec.Command(os.Args[0], "-test.run=^TestKilledUpgrade$")
			child.Env = append(os.Environ(), "TEST_UPGRADE_CHILD="+action)
			if out, err := child.CombinedOutput(); err == nil || child.ProcessState.ExitCode() != -1 {
				t.Fatal(err, string(out))
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			if phase == "restoring" {
				if _, err := os.Stat(localstack.RestoreJournal(filepath.Join(s.home, ".env"))); err != nil {
					t.Fatal(err)
				}
			}
			for _, other := range []string{"status", "stop", "logs", "uninstall", "install", "backup", "restore", "upgrade", "rollback"} {
				if other == retry {
					continue
				}
				var err error
				switch other {
				case "backup":
					_, err = BackupServer(t.Context(), stackbackup.BackupOptions{Out: &s.out})
				case "restore":
					err = RestoreServer(t.Context(), "v2.0.0", stackbackup.RestoreOptions{RecoverOnly: true, Out: &s.out})
				default:
					err = s.change(t, other, "v2.0.0", false)
				}
				if err == nil || !strings.Contains(err.Error(), "factory server "+retry) {
					t.Fatalf("%s: %v", other, err)
				}
			}
			if err := s.change(t, retry, "v2.0.0", false); err != nil {
				t.Fatal(err, s.out.String())
			}
			calls := serverRead(t, s.bin, "calls")
			_ = s.change(t, retry, "v2.0.0", false)
			if serverRead(t, s.bin, "calls") != calls {
				t.Fatal("retry changed server twice")
			}
			if left, _ := os.ReadDir(filepath.Join(s.home, "upgrades")); phase == "saving" && len(left) != 0 {
				t.Fatal("left an unused backup", left)
			}
			installed, _, err := loadInstallation(s.home)
			if err != nil || (installed.Tag == "v2.0.0") != (phase == "opening") {
				t.Fatal(installed, err)
			}
		})
	}
}

func TestServerRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, marker, env, want string
		flags                   InstallFlags
	}{
		{"domain", "", "", "DNS", InstallFlags{Share: "https://bad"}},
		{"conflict", "", "FACTORY_UI_HOSTNAME", "unset", InstallFlags{Share: "factory.home.arpa"}},
		{"off", "", "FACTORY_UI_BIND", "unset", InstallFlags{Share: "off"}},
		{"admin", "", "FACTORY_ADMIN_USERNAME", "exactly one", InstallFlags{}},
		{"public", "", "", "--share", InstallFlags{Public: true}},
		{"version", "old", "", "2.24.4", InstallFlags{Share: "factory.example.com", Public: true}},
		{"daemon", "windows", "", "--sandbox off", InstallFlags{}},
		{"container", "container", "", "FACTORY_PROJECT", InstallFlags{}},
		{"volume", "volume", "", "FACTORY_PROJECT", InstallFlags{}},
		{"agent", "missing", "", "--sandbox off", InstallFlags{}},
		{"socket", "socket", "", "--sandbox off", InstallFlags{}},
		{"busy", "", "", "in use", InstallFlags{}},
		{"foreign", "", "", "empty FACTORY_HOME", InstallFlags{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := serverFixture(t)
			if tc.marker != "" {
				s.mark(t, tc.marker)
			}
			if tc.env != "" {
				t.Setenv(tc.env, "wrong")
			}
			if tc.name == "busy" {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				t.Setenv("FACTORY_UI_PORT", fmt.Sprint(l.Addr().(*net.TCPAddr).Port))
			}
			if tc.name == "foreign" {
				if err := os.Mkdir(s.home, 0755); err != nil {
					t.Fatal(err)
				}
				writeExecutable(t, filepath.Join(s.home, ".env"), "desktop")
			}
			err := Server(t.Context(), "install", "dev", tc.flags, &s.out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
			if tc.name == "socket" || tc.name == "agent" {
				if strings.Contains(serverRead(t, s.bin, "calls"), " up ") {
					t.Fatal("started without sandbox")
				}
			}
			if tc.name == "foreign" {
				entries, _ := os.ReadDir(s.home)
				if len(entries) != 1 || serverRead(t, s.home, ".env") != "desktop" {
					t.Fatal("modified desktop")
				}
				return
			}
			if _, err := os.Stat(s.home); !os.IsNotExist(err) {
				t.Fatal("refusal wrote files")
			}
		})
	}
}
