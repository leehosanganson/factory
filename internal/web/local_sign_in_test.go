package restweb

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func signInOffHandler(t *testing.T, front *LocalFront) *Handler {
	t.Helper()
	h := testWebHandler(t).(*Handler)
	h.setupDirectory = t.TempDir()
	h.setupPrincipals = []restserver.PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}
	h.front = front
	return h
}

func openFront() *LocalFront {
	front := composeFront(true)
	front.SignInOff = true
	return front
}

func localRequest(method, path, host, peer, body string) *http.Request {
	r := httptest.NewRequest(method, "https://"+host+path, strings.NewReader(body))
	r.Host = host
	r.RemoteAddr = peer + ":40000"
	return r
}

type sessionReply struct {
	Authenticated bool   `json:"authenticated"`
	CSRF          string `json:"csrf"`
	Role          string `json:"role"`
	SignInOff     bool   `json:"sign_in_off"`
}

func getLocalSession(t *testing.T, h http.Handler, host, peer string) (sessionReply, *http.Cookie) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, localRequest(http.MethodGet, "/ui/session", host, peer, ""))
	var reply sessionReply
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			cookie = c
		}
	}
	return reply, cookie
}

func TestSignInOffOpensTheUIOnlyFromThisComputer(t *testing.T) {
	h := signInOffHandler(t, openFront())
	reply, cookie := getLocalSession(t, h, "localhost:8443", proxyAddress)
	if !reply.Authenticated || !reply.SignInOff || reply.Role != "operator" || reply.CSRF == "" || cookie == nil {
		t.Fatalf("local browser was not signed in: %+v cookie=%v", reply, cookie)
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unsafe session cookie: %+v", cookie)
	}

	// The same session reaches the API without any account existing.
	read := localRequest(http.MethodGet, "/ui/api/v1/jobs", "localhost:8443", proxyAddress, "")
	read.AddCookie(cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, read)
	if w.Code != http.StatusOK {
		t.Fatalf("local API read: %d %s", w.Code, w.Body)
	}

	// Changes still need the same-origin CSRF token.
	for _, csrf := range []string{"", "wrong"} {
		write := localRequest(http.MethodPost, "/ui/api/v1/threads", "localhost:8443", proxyAddress, `{"repository":"widget","task":"safe task"}`)
		write.Header.Set("Origin", "https://localhost:8443")
		write.Header.Set("Content-Type", "application/json")
		write.Header.Set("Idempotency-Key", "local-sign-in-off")
		write.Header.Set("X-CSRF-Token", csrf)
		write.AddCookie(cookie)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, write)
		if w.Code != http.StatusForbidden {
			t.Fatalf("change without a valid CSRF token: %d", w.Code)
		}
	}

	// A second visit reuses the session instead of starting another.
	request := localRequest(http.MethodGet, "/ui/session", "localhost:8443", proxyAddress, "")
	request.AddCookie(cookie)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request)
	var reused sessionReply
	_ = json.Unmarshal(w.Body.Bytes(), &reused)
	if reused.CSRF != reply.CSRF || len(w.Result().Cookies()) != 0 {
		t.Fatalf("existing session not reused: %+v", reused)
	}
}

func TestSignInOffDoesNotOpenTheUIForOthers(t *testing.T) {
	for _, tc := range []struct {
		name, host, peer string
		front            *LocalFront
	}{
		{"worker container reaching the controller directly", "localhost:8443", workerAddress, openFront()},
		{"rebinding host name", "attacker.example:8443", proxyAddress, openFront()},
		{"sign-in required", "localhost:8443", proxyAddress, composeFront(true)},
		{"no proxy configured", "localhost:8443", proxyAddress, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := signInOffHandler(t, tc.front)
			reply, cookie := getLocalSession(t, h, tc.host, tc.peer)
			if reply.Authenticated || reply.SignInOff || cookie != nil {
				t.Fatalf("UI opened without sign-in: %+v", reply)
			}
			read := localRequest(http.MethodGet, "/ui/api/v1/jobs", tc.host, tc.peer, "")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, read)
			if w.Code == http.StatusOK {
				t.Fatalf("API read without a session: %d", w.Code)
			}
		})
	}
}

func TestSignInOffSkipsAccountSetup(t *testing.T) {
	directory := t.TempDir()
	handler := NewSetup(directory, "admin", openFront())
	if state := setupState(t, handler, "localhost:8443", proxyAddress); state["required"] || !state["sign_in_off"] {
		t.Fatalf("local browser asked to set up an account: %v", state)
	}
	if state := setupState(t, handler, "localhost:8443", workerAddress); !state["required"] || state["sign_in_off"] {
		t.Fatalf("worker address skipped setup: %v", state)
	}
}

func TestSignInSettingFromEnvironment(t *testing.T) {
	desktop := func(_ context.Context, host string) ([]string, error) {
		if host == "host.docker.internal" {
			return []string{"192.168.65.254"}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	linux := func(_ context.Context, host string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	timeout := func(_ context.Context, host string) ([]string, error) {
		return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
	}
	broken := func(context.Context, string) ([]string, error) { return nil, errors.New("resolver unavailable") }
	for _, tc := range []struct {
		name, mode, bind string
		lookup           func(context.Context, string) ([]string, error)
		off, noted       bool
	}{
		{"default stays required", "", "127.0.0.1", linux, false, false},
		{"required", "required", "127.0.0.1", linux, false, false},
		{"off on this computer", "off", "127.0.0.1", linux, true, false},
		{"off on IPv6 loopback", "off", "::1", linux, true, false},
		{"off but published on the network", "off", "0.0.0.0", linux, false, true},
		{"off on Docker Desktop", "off", "127.0.0.1", desktop, false, true},
		{"unknown value", "no", "127.0.0.1", linux, false, true},
		{"off but the Docker Desktop check timed out", "off", "127.0.0.1", timeout, false, true},
		{"off but the Docker Desktop check failed", "off", "127.0.0.1", broken, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FACTORY_WEB_FRONT_HOST", "ui")
			t.Setenv("FACTORY_UI_BIND", tc.bind)
			t.Setenv("FACTORY_SIGN_IN", tc.mode)
			front := localFrontFromEnvironment(tc.lookup)
			if front.SignInOff != tc.off || (front.SignInNote != "") != tc.noted {
				t.Fatalf("got off=%v note=%q", front.SignInOff, front.SignInNote)
			}
		})
	}
}
