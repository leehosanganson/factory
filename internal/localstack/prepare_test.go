package localstack

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

func prepareOptions(t *testing.T) PrepareOptions {
	t.Helper()
	dir := t.TempDir()
	o := PrepareOptions{
		DataDir: filepath.Join(dir, "data"), ProjectsDir: filepath.Join(dir, "projects"),
		Hostname: "factory.home.arpa", AdminUsername: "admin", Harness: "claude",
		SandboxImage: "sha256:" + strings.Repeat("a", 64), DockerGID: 131,
		GatewayContainer: "homelab-model-gateway", SandboxSubnet: "10.213.0.16/28", GatewayIP: "10.213.0.18",
		UID: os.Getuid(), GID: os.Getgid(),
	}
	for _, path := range []string{o.DataDir, o.ProjectsDir} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

func prepare(t *testing.T, o PrepareOptions) string {
	t.Helper()
	lines, err := Prepare(o)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// startStack stands in for what PostgreSQL and the Controller write on a first start.
func startStack(t *testing.T, o PrepareOptions) {
	t.Helper()
	writeData(t, o, "postgres/18/docker/PG_VERSION", "18")
	writeData(t, o, "setup/web-passwords.json", "{}")
}

func writeData(t *testing.T, o PrepareOptions, name, contents string) {
	t.Helper()
	path := filepath.Join(o.DataDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func dataFiles(t *testing.T, o PrepareOptions) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(o.DataDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.Contains(path, ".git") {
			return err
		}
		data, err := os.ReadFile(path)
		files[strings.TrimPrefix(path, o.DataDir+"/")] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func secretFile(t *testing.T, setting, contents string) SuppliedSecret {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return SuppliedSecret{Setting: setting, Given: true, Path: path}
}

func TestPrepareMakesEverythingOnceAndPrintsNoSecret(t *testing.T) {
	o := prepareOptions(t)
	log := prepare(t, o)
	first := dataFiles(t, o)
	for _, want := range []string{"controller/server.json", "controller/api-key", "controller/model-key-secret", "worker/remote-worker.json", "shared/remote-worker-secret", "gateway/gateway.json", "setup/admin-password", "settings.env"} {
		if first[want] == "" {
			t.Errorf("missing %s", want)
		}
	}
	password := first["postgres-secret/password"]
	if password == "" || !strings.Contains(first["controller/server.json"], password) || !strings.Contains(first["settings.env"], password) {
		t.Error("the database, the Controller and the settings must agree on the database password")
	}
	if first["gateway-secret/gateway-admin-secret"] != first["shared/gateway-admin-secret"] {
		t.Error("the gateway must have the Worker's secret")
	}
	if !strings.Contains(first["worker/remote-worker.json"], "http://homelab-model-gateway:8080") || !strings.Contains(first["gateway/gateway.json"], "10.213.0.18:9090") {
		t.Error("the Worker and the gateway must use the names Compose fixes")
	}
	if !strings.Contains(log, showPassword) {
		t.Errorf("log does not say where the password is: %s", log)
	}
	for name, contents := range first {
		if strings.Contains(name, "secret") || strings.Contains(name, "password") || strings.Contains(name, "api-key") {
			if strings.Contains(log, strings.TrimSpace(contents)) {
				t.Errorf("log holds %s", name)
			}
		}
	}

	startStack(t, o)
	want := dataFiles(t, o)
	if log := prepare(t, o); strings.Contains(log, "Made") {
		t.Errorf("second run made something: %s", log)
	}
	if got := dataFiles(t, o); len(got) != len(want) {
		t.Errorf("second run changed the files: %d, want %d", len(got), len(want))
	} else {
		for name := range want {
			if got[name] != want[name] {
				t.Errorf("second run changed %s", name)
			}
		}
	}
}

// Each step is as if the start had been killed just before it wrote that file.
func TestPrepareFinishesAStartThatWasCutShort(t *testing.T) {
	// In the order Prepare first writes them.
	order := []string{
		"settings.env", "controller/server.json", "controller/api-key", "controller/model-key-secret",
		"controller/operator-verifier.json", "worker/remote-worker.json", "shared/remote-worker-secret",
		"claude/no-credentials.json", "shared/gateway-admin-secret", "gateway/gateway.json", "checkout/README.md",
		"postgres-secret/password", "gateway-secret/gateway-admin-secret", "setup/admin-password",
	}
	for i, name := range order {
		t.Run(name, func(t *testing.T) {
			o := prepareOptions(t)
			prepare(t, o)
			before := dataFiles(t, o)
			if len(before) != len(order) {
				t.Fatalf("Prepare writes %d files, but this test knows %d", len(before), len(order))
			}
			for _, gone := range order[i:] {
				if err := os.Remove(filepath.Join(o.DataDir, gone)); err != nil {
					t.Fatal(err)
				}
			}
			if i <= slices.Index(order, "checkout/README.md") {
				if err := os.RemoveAll(filepath.Join(o.DataDir, "checkout/.git")); err != nil {
					t.Fatal(err)
				}
			}
			prepare(t, o)
			after := dataFiles(t, o)
			for _, kept := range order[:i] {
				if after[kept] != before[kept] {
					t.Errorf("%s was replaced", kept)
				}
			}
			for _, name := range order {
				if after[name] == "" {
					t.Errorf("%s is missing or empty", name)
				}
			}
			password := after["postgres-secret/password"]
			env, err := readEnvFile(filepath.Join(o.DataDir, "settings.env"))
			if err != nil || env["POSTGRES_PASSWORD"] != password || !strings.Contains(after["controller/server.json"], "factory:"+password+"@") {
				t.Error("the database, the Controller and the settings do not agree on the database password")
			}
			if after["gateway-secret/gateway-admin-secret"] != after["shared/gateway-admin-secret"] {
				t.Error("the gateway does not have the Worker's secret")
			}
			startStack(t, o)
			prepare(t, o)
		})
	}
}

func TestPrepareTakesTurns(t *testing.T) {
	o := prepareOptions(t)
	var group sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		group.Go(func() {
			_, err := Prepare(o)
			errs <- err
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestPrepareUsesSuppliedSecrets(t *testing.T) {
	o := prepareOptions(t)
	key := strings.Repeat("k", 40)
	o.AdminPasswordIn = secretFile(t, "FACTORY_ADMIN_PASSWORD_FILE", "a password of mine\n")
	o.DatabasePassword = secretFile(t, "FACTORY_DATABASE_PASSWORD_FILE", "db#pass/word@1\n")
	o.ModelKeySecret = secretFile(t, "FACTORY_MODEL_KEY_SECRET_FILE", key+"\n")
	prepare(t, o)
	files := dataFiles(t, o)
	if files["setup/admin-password"] != "a password of mine" || files["postgres-secret/password"] != "db#pass/word@1" || files["controller/model-key-secret"] != key {
		t.Fatal("a supplied secret was not used")
	}
	startStack(t, o)
	prepare(t, o)

	// An account is never changed from outside.
	o.AdminPasswordIn = secretFile(t, "FACTORY_ADMIN_PASSWORD_FILE", "another password of mine")
	if log := prepare(t, o); !strings.Contains(log, "not used") {
		t.Errorf("log does not say the password is not used: %s", log)
	}
	if got := dataFiles(t, o)["setup/admin-password"]; got != "a password of mine" {
		t.Error("the stored password was replaced")
	}
	for _, change := range []func(*PrepareOptions){
		func(o *PrepareOptions) {
			o.DatabasePassword = secretFile(t, "FACTORY_DATABASE_PASSWORD_FILE", "other")
		},
		func(o *PrepareOptions) {
			o.ModelKeySecret = secretFile(t, "FACTORY_MODEL_KEY_SECRET_FILE", strings.Repeat("x", 40))
		},
	} {
		changed := o
		change(&changed)
		if _, err := Prepare(changed); err == nil || !strings.Contains(err.Error(), "Nothing was changed") {
			t.Errorf("a different secret was accepted: %v", err)
		}
	}
}

func TestPrepareStopsWhenHalfTheDataIsGone(t *testing.T) {
	for _, test := range []struct{ gone, want string }{
		{"settings.env", "settings.env"},
		{"controller/model-key-secret", "controller/model-key-secret"},
		{"postgres", "postgres folder is empty"},
	} {
		t.Run(test.gone, func(t *testing.T) {
			o := prepareOptions(t)
			prepare(t, o)
			startStack(t, o)
			if err := os.RemoveAll(filepath.Join(o.DataDir, test.gone)); err != nil {
				t.Fatal(err)
			}
			before := dataFiles(t, o)
			_, err := Prepare(o)
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "backup") {
				t.Fatalf("Prepare() = %v", err)
			}
			if after := dataFiles(t, o); len(after) != len(before) {
				t.Error("files were made before stopping")
			}
		})
	}
}

// The secret between the Controller and the Worker protects nothing stored, so a new one is as good.
func TestPrepareMakesReplaceableSecretsAgain(t *testing.T) {
	o := prepareOptions(t)
	prepare(t, o)
	startStack(t, o)
	if err := os.Remove(filepath.Join(o.DataDir, "shared/remote-worker-secret")); err != nil {
		t.Fatal(err)
	}
	if log := prepare(t, o); !strings.Contains(log, "Made shared/remote-worker-secret") || !strings.Contains(log, "docker compose restart") {
		t.Errorf("log does not say what to do: %s", log)
	}
}

func TestGiveFolderGivesTheFolderItselfLast(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	var given []string
	if err := giveFolder(dir, func(path string) error { given = append(given, path); return nil }); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "a"), filepath.Join(dir, "a", "b"), filepath.Join(dir, "link"), dir}
	if !slices.Equal(given, want) {
		t.Errorf("gave %v, want %v", given, want)
	}
	stopped := errors.New("stopped")
	if err := giveFolder(dir, func(path string) error {
		if path == dir {
			t.Error("the folder was given away before all that is in it")
		}
		return stopped
	}); !errors.Is(err, stopped) {
		t.Errorf("giveFolder() = %v", err)
	}
}

func TestPrepareGuideShowsThePasswordLikeTheLog(t *testing.T) {
	guide, err := os.ReadFile("../../docs/features/docker-compose.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guide), showPassword) {
		t.Errorf("the guide does not have: %s", showPassword)
	}
}

func TestStartGuideMatchesTheComposeFile(t *testing.T) {
	block := regexp.MustCompile("(?ms)^```sh\nmkdir factory.*?^```$")
	var steps []string
	for _, path := range []string{"docs/features/start.md", "README.md"} {
		page, err := os.ReadFile(filepath.Join("../..", path))
		if err != nil {
			t.Fatal(err)
		}
		steps = append(steps, block.FindString(string(page)))
	}
	if steps[0] == "" || steps[0] != steps[1] {
		t.Fatalf("the start page and the README do not have the same commands:\n%s\n%s", steps[0], steps[1])
	}
	// Each command runs only if the one before it worked.
	commands := strings.TrimSuffix(strings.TrimPrefix(steps[0], "```sh\n"), "\n```")
	lines := strings.Split(commands, "\n")
	for i, line := range lines {
		if strings.HasSuffix(line, " &&") != (i < len(lines)-1) {
			t.Errorf("the commands do not stop at the first failure, see: %s", line)
		}
	}
	_, file, _ := strings.Cut(commands, "leehosanganson/factory/main/")
	file, _, _ = strings.Cut(file, " ")
	data, err := os.ReadFile(filepath.Join("../..", file))
	if err != nil {
		t.Fatalf("the commands download a file that is not there: %v", err)
	}
	compose := string(data)
	if !strings.Contains(steps[0], showPassword) {
		t.Errorf("the commands do not have: %s", showPassword)
	}
	set := map[string]bool{}
	for _, match := range regexp.MustCompile(`(FACTORY_[A-Z_]+)=`).FindAllStringSubmatch(steps[0], -1) {
		set[match[1]] = true
		if !strings.Contains(compose, "${"+match[1]) {
			t.Errorf("the Compose file does not read %s", match[1])
		}
	}
	for _, match := range regexp.MustCompile(`\$\{(FACTORY_[A-Z_]+):\?`).FindAllStringSubmatch(compose, -1) {
		if !set[match[1]] {
			t.Errorf("the commands do not set %s, which the Compose file requires", match[1])
		}
	}

	// Run them with stand-ins for curl and docker, as a person pastes them.
	bin := t.TempDir()
	for name, script := range map[string]string{"curl": "echo new > compose.yaml", "docker": "echo \"$*\" >> started"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(dir string) error {
		cmd := exec.Command("sh", "-c", commands)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		return cmd.Run()
	}
	empty := t.TempDir()
	if err := run(empty); err != nil {
		t.Fatal(err)
	}
	env, err := os.ReadFile(filepath.Join(empty, "factory", ".env"))
	if want := fmt.Sprintf("\nFACTORY_UID=%d\nFACTORY_GID=%d\n", os.Getuid(), os.Getgid()); err != nil || !strings.Contains(string(env), want) {
		t.Errorf(".env does not name the person who installs: %q, %v", env, err)
	}
	used := t.TempDir()
	mine := filepath.Join(used, "factory", "compose.yaml")
	if err := errors.Join(os.Mkdir(filepath.Dir(mine), 0o755), os.WriteFile(mine, []byte("mine"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if run(used) == nil {
		t.Error("the commands go on when the folder exists already")
	}
	kept, _ := os.ReadFile(mine)
	around, _ := os.ReadDir(used)
	inside, _ := os.ReadDir(filepath.Dir(mine))
	if string(kept) != "mine" || len(around) != 1 || len(inside) != 1 {
		t.Errorf("the commands changed a folder that existed already: %q, %v, %v", kept, around, inside)
	}
}

func TestPrepareRefusesSettingsThatCannotWork(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*PrepareOptions)
		want   string
	}{
		"address as name":         {func(o *PrepareOptions) { o.Hostname = "192.168.1.5" }, "FACTORY_UI_HOSTNAME"},
		"url as name":             {func(o *PrepareOptions) { o.Hostname = "https://factory.home.arpa" }, "FACTORY_UI_HOSTNAME"},
		"short password":          {func(o *PrepareOptions) { o.AdminPassword = "short" }, "16 to 1024"},
		"empty password file":     {func(o *PrepareOptions) { o.AdminPasswordIn = secretFile(t, "FACTORY_ADMIN_PASSWORD_FILE", "\n") }, "one line"},
		"password file is a list": {func(o *PrepareOptions) { o.AdminPasswordIn = secretFile(t, "FACTORY_ADMIN_PASSWORD_FILE", "a\nb") }, "one line"},
		"password file is gone": {func(o *PrepareOptions) {
			o.AdminPasswordIn = SuppliedSecret{"FACTORY_ADMIN_PASSWORD_FILE", true, "/nowhere"}
		}, "cannot read"},
		"two passwords": {func(o *PrepareOptions) {
			o.AdminPasswordIn = secretFile(t, "X", "a password of mine")
			o.AdminPassword = "a password of mine"
		}, "not both"},
		"plain password by proxy":  {func(o *PrepareOptions) { o.ProxyAddresses, o.AdminPassword = "192.168.1.5", "a password of mine" }, "FACTORY_ADMIN_PASSWORD_FILE"},
		"localhost by proxy":       {func(o *PrepareOptions) { o.ProxyAddresses, o.Hostname = "192.168.1.5", "localhost" }, "FACTORY_UI_HOSTNAME"},
		"proxy trusts everyone":    {func(o *PrepareOptions) { o.ProxyAddresses = "0.0.0.0/0" }, "FACTORY_PROXY_ADDRESS"},
		"proxy trusts half of all": {func(o *PrepareOptions) { o.ProxyAddresses = "0.0.0.0/1" }, "stranger"},
		"proxy trusts a provider":  {func(o *PrepareOptions) { o.ProxyAddresses = "104.16.0.0/13" }, "stranger"},
		"proxy range beyond 10/8":  {func(o *PrepareOptions) { o.ProxyAddresses = "10.0.0.0/7" }, "stranger"},
		"proxy trusts all of IPv6": {func(o *PrepareOptions) { o.ProxyAddresses = "2000::/3" }, "stranger"},
		"proxy range in disguise":  {func(o *PrepareOptions) { o.ProxyAddresses = "::ffff:0.0.0.0/96" }, "stranger"},
		"proxy trusts a keyword":   {func(o *PrepareOptions) { o.ProxyAddresses = "192.168.1.5 private_ranges" }, "private_ranges"},
		"gateway outside network":  {func(o *PrepareOptions) { o.GatewayIP = "10.213.0.99" }, "FACTORY_NETWORK"},
		"short secret for AI keys": {func(o *PrepareOptions) { o.ModelKeySecret = secretFile(t, "FACTORY_MODEL_KEY_SECRET_FILE", "short") }, "at least 32"},
	} {
		t.Run(name, func(t *testing.T) {
			o := prepareOptions(t)
			test.change(&o)
			if _, err := Prepare(o); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Prepare() = %v, want %q", err, test.want)
			}
			if files := dataFiles(t, o); len(files) != 0 {
				t.Errorf("files were made: %v", files)
			}
		})
	}
}

func TestPrepareAcceptsProxyAddresses(t *testing.T) {
	o := prepareOptions(t)
	o.ProxyAddresses = "192.168.1.5 172.20.0.0/16 10.0.0.0/8 fd00::5 fd00::/8 203.0.113.7 203.0.113.0/24 2001:db8::/64"
	prepare(t, o)
}
