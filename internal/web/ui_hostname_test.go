package restweb

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateUIHostname(t *testing.T) {
	long := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	for _, name := range []string{
		"", "localhost", "factory-smoke.test", "factory.home", "nas", "my-nas.tailnet-name.ts.net",
		"a.b.c.d.example", long,
	} {
		if err := ValidateUIHostname(name); err != nil {
			t.Errorf("ValidateUIHostname(%q) = %v, want nil", name, err)
		}
	}
	tooLong := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 62)
	for _, name := range []string{
		"https://factory.home", "factory.home:8443", "factory.home/ui", "*.factory.home", "factory home",
		"Factory.home", "-factory.home", "factory-.home", "factory..home", "factory.home.", ".factory.home",
		"a_b.test", "factory.home?x", "{$FACTORY_UI_HOSTNAME}", "localhost, evil.test",
		strings.Repeat("a", 64) + ".test", tooLong,
		"::1", "2001:db8::1", "[::1]", "192.168.1.20", "10.0.0.5", "300.1.1.1", "1.2.3", "123",
	} {
		if err := ValidateUIHostname(name); err == nil {
			t.Errorf("ValidateUIHostname(%q) accepted, want an error", name)
		}
	}
}

// sharedNameFront reads the Compose environment for a UI with a teammate name.
func sharedNameFront(t *testing.T, bind, mode, name string) *LocalFront {
	t.Helper()
	t.Setenv("FACTORY_WEB_FRONT_HOST", "ui")
	t.Setenv("FACTORY_UI_BIND", bind)
	t.Setenv("FACTORY_SIGN_IN", mode)
	t.Setenv("FACTORY_UI_HOSTNAME", name)
	return localFrontFromEnvironment(func(context.Context, string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "host.docker.internal", IsNotFound: true}
	})
}

func TestSharedUIHostnameKeepsSignInRequired(t *testing.T) {
	for _, tc := range []struct {
		name, bind, hostname string
		off                  bool
	}{
		{"loopback bind with a shared name", "127.0.0.1", "factory-smoke.test", false},
		{"IPv6 loopback bind with a shared name", "::1", "factory-smoke.test", false},
		{"network bind with a shared name", "0.0.0.0", "factory-smoke.test", false},
		{"localhost is not a shared name", "127.0.0.1", "localhost", true},
		{"no name", "127.0.0.1", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			front := sharedNameFront(t, tc.bind, "off", tc.hostname)
			if front.SignInOff != tc.off {
				t.Fatalf("SignInOff = %v, want %v (note %q)", front.SignInOff, tc.off, front.SignInNote)
			}
			if !tc.off && front.SignInNote == "" {
				t.Fatal("expected a log note explaining why sign-in stays required")
			}
		})
	}
}

func TestSharedNameRequestsNeedSignInEvenWithSignInOff(t *testing.T) {
	front := sharedNameFront(t, "127.0.0.1", "off", "factory-smoke.test")
	h := signInOffHandler(t, front)
	reply, cookie := getLocalSession(t, h, "factory-smoke.test", "172.18.0.5")
	if reply.Authenticated || reply.SignInOff || cookie != nil {
		t.Fatalf("teammate name opened the UI without sign-in: %+v cookie=%v", reply, cookie != nil)
	}
}

func TestBrowserSetupStaysOnLocalhostWithSharedName(t *testing.T) {
	front := sharedNameFront(t, "127.0.0.1", "required", "factory-smoke.test")
	front.lookup = composeFront(true).lookup
	if !front.allowsBrowserSetup(localRequest(http.MethodGet, "/ui/setup", "localhost:8443", proxyAddress, "")) {
		t.Fatal("first-run setup from localhost through the proxy should stay allowed")
	}
	if front.allowsBrowserSetup(localRequest(http.MethodGet, "/ui/setup", "factory-smoke.test:8443", proxyAddress, "")) {
		t.Fatal("first-run setup must not be allowed through the teammate name")
	}
}

func TestSameOriginWorksForTheSharedName(t *testing.T) {
	const origin = "https://factory-smoke.test:8443"
	h, _ := teammateHandler(t)
	login := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, origin+"/ui/login", strings.NewReader("username=owner&password="+teammateOperatorPassword))
		r.Host = "factory-smoke.test:8443"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := login("https://evil.example")
	if w.Code == http.StatusOK {
		t.Fatalf("cross-origin sign-in through the teammate name: %d", w.Code)
	}
	w = login(origin)
	if w.Code != http.StatusOK {
		t.Fatalf("same-origin sign-in through the teammate name: %d %s", w.Code, w.Body)
	}
	var session webSession
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			session.cookie = c
		}
	}
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	session.csrf = stringField(reply, "csrf")
	add := func(origin string) int {
		r := httptest.NewRequest(http.MethodPost, origin+"/ui/api/v1/teammates", strings.NewReader(`{"name":"Dana","username":"dana"}`))
		r.Host = "factory-smoke.test:8443"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-CSRF-Token", session.csrf)
		r.AddCookie(session.cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := add("https://evil.example"); code != http.StatusForbidden {
		t.Fatalf("cross-origin change through the teammate name: %d", code)
	}
	if code := add(origin); code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("same-origin change through the teammate name: %d", code)
	}
}
