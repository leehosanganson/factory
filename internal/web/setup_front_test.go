package restweb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const proxyAddress, workerAddress = "172.18.0.5", "172.18.0.6"

func composeFront(loopback bool) *LocalFront {
	return &LocalFront{Host: "ui", Loopback: loopback, lookup: func(_ context.Context, host string) ([]string, error) {
		if host != "ui" {
			return nil, errors.New("unknown host")
		}
		return []string{proxyAddress}, nil
	}}
}

func setupRequest(method, host, peer, body string) *http.Request {
	r := httptest.NewRequest(method, "https://"+host+"/ui/setup", strings.NewReader(body))
	r.Host = host
	r.RemoteAddr = peer + ":40000"
	if method == http.MethodPost {
		r.Header.Set("Origin", "https://"+host)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r
}

func setupState(t *testing.T, handler http.Handler, host, peer string) map[string]bool {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, setupRequest(http.MethodGet, host, peer, ""))
	var state map[string]bool
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil {
		t.Fatalf("setup state: %d %s", w.Code, w.Body)
	}
	return state
}

func TestBrowserSetupNeedsNoTokenOnlyThroughTheLocalProxy(t *testing.T) {
	const account = "username=operator&password=correct-horse-battery-staple"
	for _, tc := range []struct {
		name     string
		front    *LocalFront
		host     string
		peer     string
		noToken  bool
		wantCode int
	}{
		{"proxy on loopback", composeFront(true), "localhost:8443", proxyAddress, true, http.StatusCreated},
		{"proxy without a port in the host", composeFront(true), "localhost", proxyAddress, true, http.StatusCreated},
		{"worker container reaching the controller directly", composeFront(true), "localhost:8443", workerAddress, false, http.StatusBadRequest},
		{"proxy published on the network", composeFront(false), "localhost:8443", proxyAddress, false, http.StatusBadRequest},
		{"rebinding host name", composeFront(true), "attacker.example:8443", proxyAddress, false, http.StatusBadRequest},
		{"proxy name that does not resolve", &LocalFront{Host: "missing", Loopback: true, lookup: composeFront(true).lookup}, "localhost:8443", proxyAddress, false, http.StatusBadRequest},
		{"no proxy configured", nil, "localhost:8443", proxyAddress, false, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			handler := NewSetup(directory, "local-operator", tc.front)
			state := setupState(t, handler, tc.host, tc.peer)
			if !state["required"] || state["token_required"] == tc.noToken || state["token_available"] {
				t.Fatalf("setup state = %v", state)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, setupRequest(http.MethodPost, tc.host, tc.peer, account))
			if w.Code != tc.wantCode {
				t.Fatalf("setup without a token: %d %s", w.Code, w.Body)
			}
			_, err := os.Stat(filepath.Join(directory, "web-passwords.json"))
			if created := err == nil; created != tc.noToken {
				t.Fatalf("account created = %v", created)
			}
			if !tc.noToken {
				return
			}
			w = httptest.NewRecorder()
			handler.ServeHTTP(w, setupRequest(http.MethodPost, tc.host, tc.peer, "username=intruder&password=another-long-password-here"))
			if w.Code != http.StatusConflict {
				t.Fatalf("second browser setup: %d", w.Code)
			}
		})
	}
}

func TestBrowserSetupKeepsOriginAndFormChecks(t *testing.T) {
	handler := NewSetup(t.TempDir(), "local-operator", composeFront(true))
	crossSite := setupRequest(http.MethodPost, "localhost:8443", proxyAddress, "username=operator&password=correct-horse-battery-staple")
	crossSite.Header.Set("Origin", "https://attacker.example")
	extraField := setupRequest(http.MethodPost, "localhost:8443", proxyAddress, "token=x&username=operator&password=correct-horse-battery-staple")
	for _, r := range []*http.Request{crossSite, extraField} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unsafe browser setup accepted: %d", w.Code)
		}
	}
}

func TestSetupReportsWhetherATokenExists(t *testing.T) {
	directory := t.TempDir()
	handler := NewSetup(directory, "local-operator", composeFront(true))
	if state := setupState(t, handler, "localhost:8443", workerAddress); state["token_available"] {
		t.Fatalf("token reported without a token file: %v", state)
	}
	if err := os.WriteFile(filepath.Join(directory, "setup-token"), []byte(strings.Repeat("a", 43)), 0600); err != nil {
		t.Fatal(err)
	}
	if state := setupState(t, handler, "localhost:8443", workerAddress); !state["token_available"] {
		t.Fatalf("token file not reported: %v", state)
	}
	if state := setupState(t, handler, "localhost:8443", proxyAddress); state["token_required"] || state["token_available"] {
		t.Fatalf("browser setup still offered a token: %v", state)
	}
}

func TestLocalFrontFromEnvironment(t *testing.T) {
	for _, tc := range []struct {
		host, bind string
		want       *LocalFront
	}{
		{"", "127.0.0.1", nil},
		{"ui", "127.0.0.1", &LocalFront{Host: "ui", Loopback: true}},
		{"ui", "::1", &LocalFront{Host: "ui", Loopback: true}},
		{"ui", "localhost", &LocalFront{Host: "ui", Loopback: true}},
		{"ui", "0.0.0.0", &LocalFront{Host: "ui"}},
		{"ui", "192.168.1.20", &LocalFront{Host: "ui"}},
		{"ui", "", &LocalFront{Host: "ui"}},
	} {
		t.Setenv("FACTORY_WEB_FRONT_HOST", tc.host)
		t.Setenv("FACTORY_UI_BIND", tc.bind)
		got := LocalFrontFromEnvironment()
		if (got == nil) != (tc.want == nil) || got != nil && (got.Host != tc.want.Host || got.Loopback != tc.want.Loopback) {
			t.Fatalf("%q bound to %q: got %+v", tc.host, tc.bind, got)
		}
	}
}

func TestEnvironmentAdminFromPasswordFile(t *testing.T) {
	directory := t.TempDir()
	passwordFile := filepath.Join(t.TempDir(), "admin-password")
	if err := os.WriteFile(passwordFile, []byte("correct-horse-battery-staple\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_ADMIN_USERNAME", "owner")
	t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", passwordFile)
	if err := SetupAccountFromEnvironment(directory, "operator"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "web-passwords.json")
	principals := []restserver.PrincipalConfig{{ID: "operator", Role: "operator", Enabled: true}}
	accounts, err := restserver.LoadPasswordAccounts(path, principals, "operator")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := accounts.Authenticate("owner", "correct-horse-battery-staple"); !ok {
		t.Fatal("account from the password file was rejected")
	}
	before, _ := os.ReadFile(path)
	if err := os.WriteFile(passwordFile, []byte("a-different-long-password"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SetupAccountFromEnvironment(directory, "operator"); err != nil {
		t.Fatalf("restart with the variables still set: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("restart changed the existing account")
	}
}

func TestEnvironmentAdminRejectsUnsafeSettings(t *testing.T) {
	short := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(short, []byte("too-short"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, username, file, legacy string }{
		{"short password", "owner", short, ""},
		{"relative password file", "owner", "admin-password", ""},
		{"missing password file", "owner", filepath.Join(t.TempDir(), "absent"), ""},
		{"missing username", "", short, ""},
		{"both forms", "owner", short, "tester"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("FACTORY_ADMIN_USERNAME", tc.username)
			t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", tc.file)
			t.Setenv("ADMIN_USERNAME", tc.legacy)
			if SetupAccountFromEnvironment(directory, "operator") == nil {
				t.Fatal("unsafe environment accepted")
			}
			if _, err := os.Stat(filepath.Join(directory, "web-passwords.json")); !os.IsNotExist(err) {
				t.Fatal("account created from unsafe environment")
			}
		})
	}
}

func TestEnvironmentAdminFromPlainPassword(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("FACTORY_ADMIN_USERNAME", "owner")
	t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", "")
	t.Setenv("FACTORY_ADMIN_PASSWORD", "correct-horse-battery-staple")
	if err := SetupAccountFromEnvironment(directory, "operator"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "web-passwords.json")
	principals := []restserver.PrincipalConfig{{ID: "operator", Role: "operator", Enabled: true}}
	accounts, err := restserver.LoadPasswordAccounts(path, principals, "operator")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := accounts.Authenticate("owner", "correct-horse-battery-staple"); !ok {
		t.Fatal("account from FACTORY_ADMIN_PASSWORD was rejected")
	}
	before, _ := os.ReadFile(path)
	t.Setenv("FACTORY_ADMIN_PASSWORD", "a-different-long-password")
	if err := SetupAccountFromEnvironment(directory, "operator"); err != nil {
		t.Fatalf("restart with the variables still set: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("restart changed the existing account")
	}
}

func TestEnvironmentAdminPlainPasswordRejectsUnsafeSettings(t *testing.T) {
	passwordFile := filepath.Join(t.TempDir(), "admin-password")
	if err := os.WriteFile(passwordFile, []byte("correct-horse-battery-staple"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, username, password, file, legacy, want string }{
		{"short password", "owner", "short-secret", "", "", "FACTORY_ADMIN_PASSWORD must hold a password of 16 to 1024 characters"},
		{"long password", "owner", strings.Repeat("p", 1025), "", "", "FACTORY_ADMIN_PASSWORD must hold a password of 16 to 1024 characters"},
		{"missing username", "", "correct-horse-battery-staple", "", "", "FACTORY_ADMIN_USERNAME needs"},
		{"password and password file", "owner", "correct-horse-battery-staple", passwordFile, "", "set FACTORY_ADMIN_PASSWORD_FILE or FACTORY_ADMIN_PASSWORD, not both"},
		{"mixed with test shortcut", "owner", "correct-horse-battery-staple", "", "tester", "not both"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("FACTORY_ADMIN_USERNAME", tc.username)
			t.Setenv("FACTORY_ADMIN_PASSWORD", tc.password)
			t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", tc.file)
			t.Setenv("ADMIN_USERNAME", tc.legacy)
			err := SetupAccountFromEnvironment(directory, "operator")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), tc.password) {
				t.Fatal("error includes the password")
			}
			if _, err := os.Stat(filepath.Join(directory, "web-passwords.json")); !os.IsNotExist(err) {
				t.Fatal("account created from unsafe environment")
			}
		})
	}
}
