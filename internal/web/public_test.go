package restweb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const publicAdminMessage = "Factory will not start publicly without an admin account. Set FACTORY_ADMIN_USERNAME and FACTORY_ADMIN_PASSWORD_FILE."

func TestValidatePublicMode(t *testing.T) {
	for _, tc := range []struct {
		name, public, hostname, username, passwordFile string
		want                                           string
	}{
		{"local mode needs nothing", "", "", "", "", ""},
		{"zero is local mode", "0", "localhost", "", "", ""},
		{"public with name and admin", "1", "factory.example.com", "owner", "/var/lib/factory/setup/admin-password", ""},
		{"public without admin", "1", "factory.example.com", "", "", publicAdminMessage},
		{"public without password file", "1", "factory.example.com", "owner", "", publicAdminMessage},
		{"public without username", "1", "factory.example.com", "", "/var/lib/factory/setup/admin-password", publicAdminMessage},
		{"public without a name", "1", "", "owner", "/var/lib/factory/setup/admin-password", "Factory will not start publicly without a domain name. Set FACTORY_UI_HOSTNAME to your domain, such as factory.example.com."},
		{"public at localhost", "1", "localhost", "owner", "/var/lib/factory/setup/admin-password", "Factory will not start publicly without a domain name. Set FACTORY_UI_HOSTNAME to your domain, such as factory.example.com."},
		{"public with an IP address", "1", "203.0.113.7", "owner", "/var/lib/factory/setup/admin-password", "Factory will not start publicly: FACTORY_UI_HOSTNAME \"203.0.113.7\" must be a name, not an IP address: the last part is all digits"},
		{"unknown value", "yes", "factory.example.com", "owner", "/var/lib/factory/setup/admin-password", "FACTORY_PUBLIC must be 1 to put Factory on the internet, or empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FACTORY_PUBLIC", tc.public)
			t.Setenv("FACTORY_UI_HOSTNAME", tc.hostname)
			t.Setenv("FACTORY_ADMIN_USERNAME", tc.username)
			t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", tc.passwordFile)
			err := ValidatePublicMode()
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Fatalf("ValidatePublicMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPublicModeNeverTurnsSignInOff(t *testing.T) {
	for _, bind := range []string{"0.0.0.0", "127.0.0.1"} {
		t.Run(bind, func(t *testing.T) {
			t.Setenv("FACTORY_PUBLIC", "1")
			front := sharedNameFront(t, bind, "off", "factory.example.com")
			if front.SignInOff {
				t.Fatal("FACTORY_SIGN_IN=off must not apply to a public Factory")
			}
			if front.SignInNote == "" {
				t.Fatal("expected a log note explaining why sign-in stays required")
			}
		})
	}
}

// The public Caddyfile must serve the same routes and headers as the local one,
// plus HSTS, and must not use Caddy's local CA or turn off the http redirect.
func TestPublicCaddyfileMatchesLocalAndAddsHSTS(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	local, public := read("web-service.Caddyfile"), read("web-service.public.Caddyfile")
	const hsts = "\t\tStrict-Transport-Security \"max-age=31536000\"\n"
	if strings.Contains(local, "Strict-Transport-Security") {
		t.Fatal("local mode must not send HSTS")
	}
	if strings.Count(public, hsts) != 1 {
		t.Fatalf("public Caddyfile must set HSTS once as %q", hsts)
	}
	for _, refused := range []string{"tls internal", "disable_redirects", "localhost"} {
		if strings.Contains(public, refused) {
			t.Errorf("public Caddyfile must not contain %q", refused)
		}
	}
	if !strings.Contains(public, "\n{$FACTORY_UI_HOSTNAME} {\n") {
		t.Error("public Caddyfile must serve FACTORY_UI_HOSTNAME with automatic HTTPS")
	}
	body := func(file string) string {
		start := strings.Index(file, "\theader {\n")
		if start < 0 {
			t.Fatal("site block has no header block")
		}
		return file[start:]
	}
	if got, want := strings.Replace(body(public), hsts, "", 1), body(local); got != want {
		t.Fatalf("public Caddyfile routes drifted from web-service.Caddyfile:\n%s\nwant:\n%s", got, want)
	}
}
