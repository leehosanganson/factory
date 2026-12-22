package localstack

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restweb "github.com/leehosanganson/factory/internal/web"
)

func shareOptions(t *testing.T) Options {
	t.Helper()
	for _, key := range []string{"FACTORY_UI_HOSTNAME", "FACTORY_UI_BIND", "FACTORY_UI_PORT", "FACTORY_RUNTIME_DIR", "FACTORY_PUBLIC", "FACTORY_ADMIN_USERNAME", "FACTORY_ADMIN_PASSWORD_FILE", "FACTORY_ADMIN_PASSWORD"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	o := testOptions(t)
	o.Share = "factory.home.arpa"
	return o
}

func shareInit(t *testing.T, o Options) (string, map[string]string) {
	t.Helper()
	report, err := Init(o)
	if err != nil {
		t.Fatal(err)
	}
	env, err := readEnvFile(o.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	return report.ShareNotice, env
}

// Exercise only the export recipe, with a stand-in for Compose and no stack.
func TestShareExportsOnlyThePublicCertificate(t *testing.T) {
	dir := t.TempDir()
	const cert = ".local/factory-runtime/factory-root-ca.crt"
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(cert)), 0o700); err != nil {
		t.Fatal(err)
	}
	makefile, err := filepath.Abs("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	const src = "ui:/data/caddy/pki/authorities/local/root.crt"
	for _, fail := range []string{"0", "1"} {
		cmd := exec.Command("make", "-f", makefile, "-f", "-", "copy-test", "COMPOSE=copy_test")
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader("copy-test:\n\t@copy_test() { echo \"$$@\"; echo public > \"$$3\"; return " + fail + "; }; $(EXPORT_ROOT_CERT)\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("cp "+src+" ")) || bytes.Contains(out, []byte("root.key")) || !bytes.Contains(out, []byte("#trust-the-certificate")) {
			t.Fatalf("export: %v: %s", err, out)
		}
		if fail == "1" && !bytes.Contains(out, []byte("docker compose cp "+src+" "+cert)) {
			t.Fatalf("missing manual command: %s", out)
		}
		path := filepath.Join(dir, cert)
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 || info.Size() == 0 {
			t.Fatal("missing or unprotected certificate")
		}
	}
}

func TestPlainStartPrintsTheSharedAddress(t *testing.T) {
	shareOptions(t)
	makefile, err := filepath.Abs("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	for env, want := range map[string]string{
		"": "https://localhost:8443/ui",
		"FACTORY_UI_HOSTNAME=factory.home.arpa\nFACTORY_UI_PORT=9443\n": "https://factory.home.arpa:9443/ui",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("make", "-f", makefile, "-f", "-", "address-test")
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader("address-test:\n\t@$(PRINT_ADDRESS)\n")
		if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte(want)) {
			t.Errorf("want %s: %v: %s", want, err, out)
		}
	}
}

func TestShareFirstStartAndRerun(t *testing.T) {
	o := shareOptions(t)
	if err := CheckShare(o); err != nil || exists(o.RuntimeDir) || exists(o.EnvFile) {
		t.Fatalf("preflight must not write files: %v", err)
	}
	notice, env := shareInit(t, o)
	setup := filepath.Join(o.RuntimeDir, "setup")
	path := filepath.Join(setup, "admin-password")
	for _, file := range []string{o.EnvFile, path} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s must be private", file)
		}
	}
	if env["FACTORY_UI_HOSTNAME"] != o.Share || env["FACTORY_UI_BIND"] != "0.0.0.0" || env["FACTORY_ADMIN_USERNAME"] != "admin" || env["FACTORY_ADMIN_PASSWORD_FILE"] != "/var/lib/factory/setup/admin-password" {
		t.Fatal("missing share or admin settings")
	}
	password, err := os.ReadFile(path)
	decoded, decodeErr := base64.RawURLEncoding.DecodeString(string(password))
	if err != nil || decodeErr != nil || len(decoded) != 32 || strings.Contains(notice, string(password)) || strings.Contains(notice, env["POSTGRES_PASSWORD"]) {
		t.Fatal("missing, weak or disclosed password")
	}
	for _, want := range []string{"https://factory.home.arpa:8443/ui", "Username: admin", path, "Settings > Teammate accounts"} {
		if !strings.Contains(notice, want) {
			t.Errorf("missing %s", want)
		}
	}
	// A previous init may have written the password but not the settings.
	for _, key := range []string{"FACTORY_ADMIN_USERNAME", "FACTORY_ADMIN_PASSWORD_FILE"} {
		if err := SetEnvValue(o.EnvFile, key, ""); err != nil {
			t.Fatal(err)
		}
	}
	if next, _ := shareInit(t, o); next != notice {
		t.Fatal("rerun lost instructions")
	}
	if next, _ := os.ReadFile(path); !bytes.Equal(password, next) {
		t.Fatal("password overwritten")
	}
	// Use the real Controller setup with the host side of the setup mount.
	t.Setenv("FACTORY_ADMIN_USERNAME", env["FACTORY_ADMIN_USERNAME"])
	t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", path)
	t.Setenv("ADMIN_USERNAME", "")
	t.Setenv("ADMIN_PASSWORD", "")
	if err := restweb.SetupAccountFromEnvironment(setup, OperatorID); err != nil {
		t.Fatal(err)
	}
	account := filepath.Join(setup, "web-passwords.json")
	before, err := os.ReadFile(account)
	if err != nil {
		t.Fatal(err)
	}
	if next, _ := shareInit(t, o); !strings.Contains(next, "Sign in with your existing account") || strings.Contains(next, path) {
		t.Fatal("existing account must not be offered an initial password")
	}
	o.Share = ""
	if next, saved := shareInit(t, o); next != "" || saved["FACTORY_UI_HOSTNAME"] != env["FACTORY_UI_HOSTNAME"] {
		t.Fatal("plain init changed sharing")
	}
	o.Share = "off"
	next, saved := shareInit(t, o)
	if !strings.Contains(next, "Sharing is off") || saved["FACTORY_ADMIN_USERNAME"] != "admin" || saved["POSTGRES_PASSWORD"] != env["POSTGRES_PASSWORD"] {
		t.Fatal("turning off sharing lost settings")
	}
	if after, _ := os.ReadFile(account); !bytes.Equal(before, after) || !exists(path) {
		t.Fatal("account or password changed")
	}
}

func TestSharePublicAndOff(t *testing.T) {
	o := shareOptions(t)
	o.Share = "factory.example.com"
	t.Setenv("FACTORY_PUBLIC", "1")
	notice, env := shareInit(t, o)
	if !strings.Contains(notice, "https://factory.example.com/ui") || env["FACTORY_PUBLIC"] != "1" {
		t.Fatal("public mode not recorded")
	}
	t.Run("controller accepts settings", func(t *testing.T) {
		for _, key := range []string{"FACTORY_UI_HOSTNAME", "FACTORY_ADMIN_USERNAME", "FACTORY_ADMIN_PASSWORD_FILE"} {
			t.Setenv(key, env[key])
		}
		if err := restweb.ValidatePublicMode(); err != nil {
			t.Fatal(err)
		}
	})
	t.Setenv("FACTORY_PUBLIC", "")
	if notice, env = shareInit(t, o); !strings.Contains(notice, "https://factory.example.com/ui") || env["FACTORY_PUBLIC"] != "1" {
		t.Fatal("sharing again left public mode")
	}
	t.Setenv("FACTORY_PUBLIC", "0")
	if notice, env = shareInit(t, o); !strings.Contains(notice, ":8443/ui") || env["FACTORY_PUBLIC"] != "" {
		t.Fatal("FACTORY_PUBLIC=0 did not return to private sharing")
	}
	o.Share = "off"
	_, env = shareInit(t, o)
	for _, key := range []string{"FACTORY_UI_HOSTNAME", "FACTORY_UI_BIND", "FACTORY_PUBLIC"} {
		if _, ok := env[key]; ok {
			t.Errorf("%s still set", key)
		}
	}
}

func TestShareKeepsAccountAndAddress(t *testing.T) {
	o := shareOptions(t)
	setup := filepath.Join(o.RuntimeDir, "setup")
	if err := os.MkdirAll(setup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(setup, "web-passwords.json"), []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	for bind, want := range map[string]string{"127.0.0.2": "0.0.0.0", "::1": "0.0.0.0", "localhost": "0.0.0.0", "192.168.1.9": "192.168.1.9"} {
		if _, err := Init(o); err != nil {
			t.Fatal(err)
		}
		if err := SetEnvValue(o.EnvFile, "FACTORY_UI_BIND", bind); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_UI_PORT", "9443")
		notice, env := shareInit(t, o)
		if env["FACTORY_UI_BIND"] != want || !strings.Contains(notice, ":9443/ui") || env["FACTORY_ADMIN_USERNAME"] != "" || exists(filepath.Join(setup, "admin-password")) {
			t.Fatalf("incorrect sharing settings for %s", bind)
		}
	}
	t.Setenv("FACTORY_PUBLIC", "1")
	if _, err := Init(o); err == nil || !strings.Contains(err.Error(), "FACTORY_ADMIN_PASSWORD_FILE") {
		t.Fatal("public mode must still require admin settings")
	}
}

func TestShareRespectsAdminSettings(t *testing.T) {
	o := shareOptions(t)
	o.Share = ""
	shareInit(t, o)
	if err := SetEnvValue(o.EnvFile, "FACTORY_ADMIN_USERNAME", "owner"); err != nil {
		t.Fatal(err)
	}
	o.Share = "factory.home.arpa"
	if _, err := Init(o); err == nil || exists(filepath.Join(o.RuntimeDir, "setup", "admin-password")) {
		t.Fatal("incomplete admin settings must not be replaced")
	}
	const secret = "private-fixture-password"
	t.Setenv("FACTORY_ADMIN_PASSWORD", secret)
	notice, env := shareInit(t, o)
	if env["FACTORY_ADMIN_USERNAME"] != "owner" || env["FACTORY_ADMIN_PASSWORD_FILE"] != "" || env["FACTORY_ADMIN_PASSWORD"] != "" || strings.Contains(notice, secret) || exists(filepath.Join(o.RuntimeDir, "setup", "admin-password")) {
		t.Fatal("changed or exposed supplied credentials")
	}
	t.Setenv("FACTORY_PUBLIC", "1")
	if _, err := Init(o); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("public plain password not rejected safely")
	}
}

func TestShareRejectsBadRequestsBeforeWrites(t *testing.T) {
	for _, tc := range []struct{ share, key, value string }{
		{"localhost", "", ""}, {"127.0.0.1", "", ""}, {"https://bad", "", ""}, {"Bad_Name", "", ""},
		{"factory.test", "FACTORY_UI_HOSTNAME", "other.test"}, {"factory.test", "FACTORY_UI_BIND", "127.0.0.1"},
		{"off", "FACTORY_UI_BIND", "0.0.0.0"}, {"off", "FACTORY_PUBLIC", "1"}, {"off", "FACTORY_UI_HOSTNAME", "other.test"},
	} {
		o := shareOptions(t)
		o.Share = tc.share
		if tc.key != "" {
			t.Setenv(tc.key, tc.value)
		}
		before := []byte("POSTGRES_PASSWORD=fixture\nFACTORY_UID=1\nFACTORY_GID=1\nFACTORY_RUNTIME_DIR=" + o.RuntimeDir + "\n")
		if err := os.WriteFile(o.EnvFile, before, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Init(o)
		after, _ := os.ReadFile(o.EnvFile)
		if err == nil || exists(o.RuntimeDir) || !bytes.Equal(before, after) {
			t.Errorf("request not refused before writes: %v", tc)
		}
	}
}
