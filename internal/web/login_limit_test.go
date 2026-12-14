package restweb

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const limitTestPassword = "a private test password"

// limitTestHandler signs in "alice" with limitTestPassword, on a fake clock, with its log captured.
func limitTestHandler(t *testing.T) (*Handler, *time.Time, *[]string) {
	t.Helper()
	salt := []byte("0123456789abcdef")
	hash, _ := pbkdf2.Key(sha256.New, limitTestPassword, salt, restserver.PasswordIterations, 32)
	data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": "alice", "principal_id": "alice", "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}}})
	path := filepath.Join(t.TempDir(), "passwords.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	passwords, err := restserver.LoadPasswordAccounts(path, []restserver.PrincipalConfig{{ID: "alice", Role: "submitter", Enabled: true}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	h := testWebHandler(t).(*Handler)
	h.passwords = passwords
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return now }
	var logged []string
	h.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	return h, &now, &logged
}

func signIn(h *Handler, peer, forwardedFor, username, password string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	form := url.Values{"username": {username}, "password": {password}}
	req := httptest.NewRequest("POST", "https://factory.example/ui/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = peer + ":40000"
	req.Header.Set("Origin", "https://factory.example")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func failUntilLocked(t *testing.T, h *Handler, peer, forwardedFor, username string) {
	t.Helper()
	for i := 0; i < clientFailureLimit; i++ {
		if w := signIn(h, peer, forwardedFor, username, "wrong"); w.Code != 401 {
			t.Fatalf("failure %d: status %d", i, w.Code)
		}
	}
}

func TestSignInLockoutIsPerClient(t *testing.T) {
	h, now, logged := limitTestHandler(t)
	failUntilLocked(t, h, "198.51.100.7", "", "alice")
	w := signIn(h, "198.51.100.7", "", "alice", limitTestPassword)
	if w.Code != 429 || w.Header().Get("Retry-After") != "60" || strings.TrimSpace(w.Body.String()) != "Too many sign-in attempts. Try again in 1 minute." {
		t.Fatalf("locked client: %d %q retry %q", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
	if got := signIn(h, "203.0.113.9", "", "alice", limitTestPassword).Code; got != 200 {
		t.Fatalf("another client is blocked: %d", got)
	}
	// Each further failure doubles the lockout, up to the cap.
	*now = now.Add(time.Minute)
	if got := signIn(h, "198.51.100.7", "", "alice", "wrong").Code; got != 401 {
		t.Fatalf("lockout did not end: %d", got)
	}
	w = signIn(h, "198.51.100.7", "", "alice", "wrong")
	if w.Code != 429 || w.Header().Get("Retry-After") != "120" || !strings.Contains(w.Body.String(), "Try again in 2 minutes.") {
		t.Fatalf("backoff did not double: %d %q %q", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
	text := strings.Join(*logged, "\n")
	if !strings.Contains(text, "198.51.100.7") || strings.Contains(text, "wrong") || strings.Contains(text, limitTestPassword) || strings.Contains(text, "alice") {
		t.Fatalf("log must name the client and neither the password nor the username:\n%s", text)
	}
	if !strings.Contains(text, "locked") || !strings.Contains(text, "failures 6") {
		t.Fatalf("log lacks lockout or count:\n%s", text)
	}
}

func TestSignInUsernameLockoutNeedsManyClientsAndExpires(t *testing.T) {
	h, now, _ := limitTestHandler(t)
	clients := 0
	for failures := 0; failures < usernameFailureLimit; failures += clientFailureLimit {
		clients++
		failUntilLocked(t, h, fmt.Sprintf("198.51.100.%d", clients), "", "alice")
	}
	if clients < 2 {
		t.Fatalf("one client can lock a username: limit %d per client, %d per username", clientFailureLimit, usernameFailureLimit)
	}
	w := signIn(h, "203.0.113.9", "", "alice", limitTestPassword)
	if w.Code != 429 || !strings.Contains(w.Body.String(), "Too many sign-in attempts.") {
		t.Fatalf("username not locked: %d %q", w.Code, w.Body)
	}
	if got := signIn(h, "203.0.113.9", "", "bob", "wrong").Code; got != 401 {
		t.Fatalf("other usernames are blocked: %d", got)
	}
	*now = now.Add(maxLockout)
	if got := signIn(h, "203.0.113.9", "", "alice", limitTestPassword).Code; got != 200 {
		t.Fatalf("username lockout did not expire: %d", got)
	}
}

func TestSignInLockoutIsCappedAndForgottenAfterTheWindow(t *testing.T) {
	h, now, _ := limitTestHandler(t)
	failUntilLocked(t, h, "198.51.100.7", "", "nobody")
	for _, want := range []string{"60", "120", "240", "480", "900", "900"} {
		w := signIn(h, "198.51.100.7", "", "nobody", "wrong")
		if w.Code != 429 || w.Header().Get("Retry-After") != want {
			t.Fatalf("lockout %d Retry-After %q, want %s", w.Code, w.Header().Get("Retry-After"), want)
		}
		if want == "900" {
			break
		}
		seconds, _ := strconv.Atoi(want)
		*now = now.Add(time.Duration(seconds) * time.Second)
		if got := signIn(h, "198.51.100.7", "", "nobody", "wrong").Code; got != 401 {
			t.Fatalf("lockout did not end after %ss: %d", want, got)
		}
	}
	*now = now.Add(maxLockout)
	for i := 0; i < clientFailureLimit; i++ {
		if got := signIn(h, "198.51.100.7", "", "nobody", "wrong").Code; got != 401 {
			t.Fatalf("failures were not forgotten after the window: attempt %d status %d", i, got)
		}
	}
}

func TestSignInSuccessClearsClientAndUsernameCounters(t *testing.T) {
	h, _, _ := limitTestHandler(t)
	for i := 0; i < clientFailureLimit-1; i++ {
		signIn(h, "198.51.100.7", "", "alice", "wrong")
	}
	if got := signIn(h, "198.51.100.7", "", "alice", limitTestPassword).Code; got != 200 {
		t.Fatalf("sign-in status %d", got)
	}
	failUntilLocked(t, h, "198.51.100.7", "", "alice")
}

func TestSignInLockoutIsCheckedBeforeThePasswordHash(t *testing.T) {
	h, _, _ := limitTestHandler(t)
	failUntilLocked(t, h, "198.51.100.7", "", "alice")
	before := h.loginAttempts
	// Occupied slots: a request that reached the password check would get the
	// global "try again later" reply instead of the lockout message.
	h.loginSlots <- struct{}{}
	h.loginSlots <- struct{}{}
	defer func() { <-h.loginSlots; <-h.loginSlots }()
	w := signIn(h, "198.51.100.7", "", "alice", limitTestPassword)
	if w.Code != 429 || !strings.Contains(w.Body.String(), "Too many sign-in attempts.") || h.loginAttempts != before {
		t.Fatalf("locked request reached the password check: %d %q attempts %d->%d", w.Code, w.Body, before, h.loginAttempts)
	}
}

func TestSignInTrustsForwardedForOnlyFromTheProxy(t *testing.T) {
	h, _, _ := limitTestHandler(t)
	h.front = composeFront(false)
	// A client talking to the Controller directly cannot pick its own address.
	for i := 0; i < clientFailureLimit; i++ {
		signIn(h, workerAddress, fmt.Sprintf("192.0.2.%d", i), "alice", "wrong")
	}
	if got := signIn(h, workerAddress, "192.0.2.200", "alice", limitTestPassword).Code; got != 429 {
		t.Fatalf("spoofed X-Forwarded-For was trusted: %d", got)
	}
	// Through the proxy, the right-most address, which the proxy added, is the client.
	failUntilLocked(t, h, proxyAddress, "192.0.2.50, 198.51.100.7", "alice")
	if got := signIn(h, proxyAddress, "198.51.100.7", "alice", limitTestPassword).Code; got != 429 {
		t.Fatalf("proxied client not locked: %d", got)
	}
	if got := signIn(h, proxyAddress, "198.51.100.7, 203.0.113.9", "alice", limitTestPassword).Code; got != 200 {
		t.Fatalf("a different proxied client is blocked: %d", got)
	}
}

func TestSignInIPv6ClientsShareTheirSlash64(t *testing.T) {
	h, _, _ := limitTestHandler(t)
	for i := 0; i < clientFailureLimit; i++ {
		signIn(h, fmt.Sprintf("[2001:db8:1:2::%x]", i+1), "", "alice", "wrong")
	}
	if got := signIn(h, "[2001:db8:1:2:ffff::1]", "", "alice", limitTestPassword).Code; got != 429 {
		t.Fatalf("a /64 neighbor escaped the lockout: %d", got)
	}
	if got := signIn(h, "[2001:db8:1:3::1]", "", "alice", limitTestPassword).Code; got != 200 {
		t.Fatalf("another /64 is blocked: %d", got)
	}
}

func TestSignInFailureTrackingIsBounded(t *testing.T) {
	limits := newSignInLimits()
	start := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	for i := 0; i < maxTrackedSignInKeys+50; i++ {
		limits.fail(fmt.Sprintf("ip:%d", i), clientFailureLimit, start.Add(time.Duration(i)*time.Millisecond))
	}
	if len(limits.entries) != maxTrackedSignInKeys {
		t.Fatalf("tracked %d keys, cap %d", len(limits.entries), maxTrackedSignInKeys)
	}
	if _, ok := limits.entries["ip:0"]; ok {
		t.Fatal("oldest entry was not evicted")
	}
	if _, ok := limits.entries[fmt.Sprintf("ip:%d", maxTrackedSignInKeys+49)]; !ok {
		t.Fatal("newest entry missing")
	}
	// Expired entries go first, before any live one is evicted.
	later := start.Add(failureWindow + time.Hour)
	limits.fail("ip:live", clientFailureLimit, later)
	limits.fail("ip:new", clientFailureLimit, later)
	if len(limits.entries) != 2 {
		t.Fatalf("expired entries kept: %d", len(limits.entries))
	}
}

func knownDeviceCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == knownDeviceCookieName {
			return cookie
		}
	}
	t.Fatalf("no known-device cookie in %d reply", w.Code)
	return nil
}

func TestSignInSustainedAttackCannotLockOutAKnownDevice(t *testing.T) {
	h, now, _ := limitTestHandler(t)
	device := knownDeviceCookie(t, signIn(h, "203.0.113.9", "", "alice", limitTestPassword))
	if !device.HttpOnly || !device.Secure || device.SameSite != http.SameSiteStrictMode || device.Path != "/ui/login" || device.MaxAge != int(knownDeviceTTL.Seconds()) {
		t.Fatalf("unsafe known-device cookie: %+v", device)
	}
	// Several addresses lock the username, then a wrong password every 14
	// minutes keeps it locked for over five hours. Each sign-in from the known device
	// clears the username count, so the attacker locks it again each time.
	for i := 1; i <= 4; i++ {
		failUntilLocked(t, h, fmt.Sprintf("198.51.100.%d", i), "", "alice")
	}
	for i := 0; i < 24; i++ {
		*now = now.Add(failureWindow - time.Minute)
		if got := signIn(h, fmt.Sprintf("192.0.2.%d", i+1), "", "alice", "wrong").Code; got != 401 {
			t.Fatalf("cycle %d: attacker refused: %d", i, got)
		}
		if got := signIn(h, "192.0.2.200", "", "alice", limitTestPassword).Code; got != 429 {
			t.Fatalf("cycle %d: username lock not held against an unknown device: %d", i, got)
		}
		if got := signIn(h, "192.0.2.201", "", "alice", limitTestPassword, device).Code; got != 200 {
			t.Fatalf("cycle %d: known device locked out: %d", i, got)
		}
		// Many addresses lock the username again; counted directly to keep the test fast.
		h.mu.Lock()
		for j := 0; j < usernameFailureLimit; j++ {
			h.limits.fail(h.limits.usernameKey("alice"), usernameFailureLimit, *now)
		}
		h.mu.Unlock()
	}
}

func TestSignInKnownDeviceStillHasTheClientLimitAndIsBound(t *testing.T) {
	h, now, _ := limitTestHandler(t)
	device := knownDeviceCookie(t, signIn(h, "203.0.113.9", "", "alice", limitTestPassword))
	for i := 1; i <= 4; i++ {
		failUntilLocked(t, h, fmt.Sprintf("198.51.100.%d", i), "", "alice")
	}
	// The cookie names one username and cannot be edited.
	tampered := *device
	tampered.Value = strings.Replace(device.Value, ".", "x.", 1)
	other := *device
	other.Value = base64.RawURLEncoding.EncodeToString([]byte("bob")) + device.Value[strings.Index(device.Value, "."):]
	for name, cookie := range map[string]*http.Cookie{"tampered": &tampered, "other username": &other} {
		if got := signIn(h, "192.0.2.10", "", "alice", limitTestPassword, cookie).Code; got != 429 {
			t.Fatalf("%s cookie skipped the username lock: %d", name, got)
		}
	}
	// A known device still gets the per-client limit.
	failUntilLocked(t, h, "203.0.113.9", "", "nobody")
	if got := signIn(h, "203.0.113.9", "", "alice", limitTestPassword, device).Code; got != 429 {
		t.Fatalf("known device skipped the client lock: %d", got)
	}
	// The cookie expires.
	*now = now.Add(knownDeviceTTL)
	for i := 1; i <= 4; i++ {
		failUntilLocked(t, h, fmt.Sprintf("198.51.102.%d", i), "", "alice")
	}
	if got := signIn(h, "192.0.2.11", "", "alice", limitTestPassword, device).Code; got != 429 {
		t.Fatalf("expired cookie skipped the username lock: %d", got)
	}
}

func TestSignInUsesTheLastOfSeveralForwardedForHeaders(t *testing.T) {
	h, _, _ := limitTestHandler(t)
	h.front = composeFront(false)
	for i := 0; i < clientFailureLimit; i++ {
		form := url.Values{"username": {"alice"}, "password": {"wrong"}}
		req := httptest.NewRequest("POST", "https://factory.example/ui/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = proxyAddress + ":40000"
		req.Header.Set("Origin", "https://factory.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Add("X-Forwarded-For", fmt.Sprintf("192.0.2.%d", i))
		req.Header.Add("X-Forwarded-For", fmt.Sprintf("192.0.2.%d, 198.51.100.7", 100+i))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
	}
	if got := signIn(h, proxyAddress, "198.51.100.7", "alice", limitTestPassword).Code; got != 429 {
		t.Fatalf("last header's last entry was not the client: %d", got)
	}
	if got := signIn(h, proxyAddress, "192.0.2.0", "alice", limitTestPassword).Code; got != 200 {
		t.Fatalf("an earlier entry was taken as the client: %d", got)
	}
}

func TestSignInFallsBackToTheConnectionWhenTheProxyLookupFails(t *testing.T) {
	h, _, _ := limitTestHandler(t)
	h.front = &LocalFront{Host: "ui", lookup: func(context.Context, string) ([]string, error) { return nil, errors.New("lookup failed") }}
	for i := 0; i < clientFailureLimit; i++ {
		signIn(h, proxyAddress, fmt.Sprintf("192.0.2.%d", i), "alice", "wrong")
	}
	// Without a confirmed proxy, X-Forwarded-For is ignored and every client
	// behind the proxy shares the proxy's address.
	if got := signIn(h, proxyAddress, "203.0.113.9", "alice", limitTestPassword).Code; got != 429 {
		t.Fatalf("X-Forwarded-For trusted after a failed lookup: %d", got)
	}
}
