package restweb

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// authenticatorCode is what an authenticator app shows for the base32 secret
// at the 30-second step, computed here independently of the server's code.
func authenticatorCode(t *testing.T, secret string, step uint64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, step)
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:])&0x7fffffff)%1000000)
}

// wrongCode is a six-digit code no step near step accepts.
func wrongCode(t *testing.T, secret string, step uint64) string {
	t.Helper()
	for i := 0; ; i++ {
		code := fmt.Sprintf("%06d", i*111111%1000000)
		if code != authenticatorCode(t, secret, step-1) && code != authenticatorCode(t, secret, step) && code != authenticatorCode(t, secret, step+1) && code != authenticatorCode(t, secret, step+2) {
			return code
		}
	}
}

// twoStepHandler is teammateHandler with a server key, so two-step sign-in can be turned on.
func twoStepHandler(t *testing.T) *Handler {
	t.Helper()
	h, _ := teammateHandler(t)
	if err := h.accounts.UseTwoStepKey([32]byte{7}); err != nil {
		t.Fatal(err)
	}
	return h
}

type twoStepSetup struct {
	secret   string
	step     uint64
	recovery []string
}

// turnOnTwoStep turns on two-step sign-in for the signed-in session's account.
// It returns the secret, the step whose code turned it on, and the recovery codes.
func turnOnTwoStep(t *testing.T, h http.Handler, s webSession, password string) twoStepSetup {
	t.Helper()
	start := s.send(t, h, http.MethodPost, twoStepStartPath, `{}`)
	var started struct{ Secret, URI string }
	if start.Code != http.StatusOK || json.Unmarshal(start.Body.Bytes(), &started) != nil || started.Secret == "" {
		t.Fatalf("start: %d %s", start.Code, start.Body)
	}
	step := uint64(time.Now().Unix()) / 30
	enable := s.send(t, h, http.MethodPost, twoStepEnablePath, `{"password":"`+password+`","code":"`+authenticatorCode(t, started.Secret, step)+`"}`)
	var enabled struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if enable.Code != http.StatusOK || json.Unmarshal(enable.Body.Bytes(), &enabled) != nil || len(enabled.RecoveryCodes) != 10 {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body)
	}
	return twoStepSetup{secret: started.Secret, step: step, recovery: enabled.RecoveryCodes}
}

// browser is a client that keeps the cookies the server sets.
type browser struct {
	peer    string
	cookies map[string]*http.Cookie
}

func newBrowser(peer string) *browser {
	return &browser{peer: peer, cookies: map[string]*http.Cookie{}}
}

func (b *browser) post(h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "https://factory.example"+path, strings.NewReader(form.Encode()))
	r.RemoteAddr = b.peer + ":40000"
	r.Header.Set("Origin", "https://factory.example")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, cookie := range b.cookies {
		if strings.HasPrefix(path, cookie.Path) {
			r.AddCookie(cookie)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	for _, cookie := range w.Result().Cookies() {
		if cookie.MaxAge < 0 {
			delete(b.cookies, cookie.Name)
		} else {
			b.cookies[cookie.Name] = cookie
		}
	}
	return w
}

func (b *browser) password(h http.Handler, username, password string) *httptest.ResponseRecorder {
	return b.post(h, "/ui/login", url.Values{"username": {username}, "password": {password}})
}

func (b *browser) code(h http.Handler, code string) *httptest.ResponseRecorder {
	return b.post(h, loginCodePath, url.Values{"code": {code}})
}

// session is the browser's signed-in session, if it has one.
func (b *browser) session(w *httptest.ResponseRecorder) (webSession, bool) {
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	cookie, ok := b.cookies[cookieName]
	return webSession{cookie: cookie, csrf: stringField(reply, "csrf")}, ok && reply["authenticated"] == true
}

func TestTwoStepSignInNeedsTheCodeAfterThePassword(t *testing.T) {
	h := twoStepHandler(t)
	var logged []string
	h.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }

	first := newBrowser("192.0.2.1")
	signedIn := first.password(h, "owner", teammateOperatorPassword)
	owner, ok := first.session(signedIn)
	if !ok {
		t.Fatalf("the password alone did not sign in while two-step sign-in is off: %d %s", signedIn.Code, signedIn.Body)
	}
	elsewhere, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	if state := owner.send(t, h, http.MethodGet, twoStepPath, ""); !strings.Contains(state.Body.String(), `"enabled":true`) {
		t.Fatalf("the session that turned it on was signed out or sees it off: %d %s", state.Code, state.Body)
	}
	if w := elsewhere.send(t, h, http.MethodGet, twoStepPath, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("another session outlived turning two-step sign-in on: %d %s", w.Code, w.Body)
	}

	second := newBrowser("192.0.2.2")
	password := second.password(h, "owner", teammateOperatorPassword)
	if password.Code != http.StatusOK || !strings.Contains(password.Body.String(), `"second_step":true`) {
		t.Fatalf("password step: %d %s", password.Code, password.Body)
	}
	if _, ok := second.session(password); ok || second.cookies[cookieName] != nil {
		t.Fatal("the password alone started a session")
	}
	ticket := second.cookies[secondStepCookieName]
	if ticket == nil || !ticket.HttpOnly || !ticket.Secure || ticket.SameSite != http.SameSiteStrictMode || ticket.Path != loginCodePath || ticket.MaxAge != 300 {
		t.Fatalf("unsafe second-step cookie: %+v", ticket)
	}
	if got := (webSession{cookie: &http.Cookie{Name: cookieName, Value: ticket.Value}}).send(t, h, http.MethodGet, "/ui/session", ""); strings.Contains(got.Body.String(), `"authenticated":true`) {
		t.Fatal("the second-step ticket works as a session")
	}

	code := authenticatorCode(t, setup.secret, setup.step+1)
	done := second.code(h, code)
	session, ok := second.session(done)
	if !ok || !strings.Contains(done.Body.String(), `"role":"operator"`) {
		t.Fatalf("the code did not sign in: %d %s", done.Code, done.Body)
	}
	if second.cookies[secondStepCookieName] != nil {
		t.Fatal("the used ticket's cookie was kept")
	}
	if got := session.send(t, h, http.MethodGet, "/ui/api/v1/teammates", ""); got.Code != http.StatusOK {
		t.Fatalf("the new session cannot work: %d", got.Code)
	}

	// The ticket is spent, and the code cannot be used again with a new one.
	second.cookies[secondStepCookieName] = ticket
	if again := second.code(h, code); again.Code != http.StatusUnauthorized || errorCode(t, again) != "sign_in_expired" {
		t.Fatalf("a used ticket worked again: %d %s", again.Code, again.Body)
	}
	third := newBrowser("192.0.2.3")
	third.password(h, "owner", teammateOperatorPassword)
	if replay := third.code(h, code); replay.Code != http.StatusUnauthorized || errorCode(t, replay) != "wrong_code" {
		t.Fatalf("a used code worked again: %d %s", replay.Code, replay.Body)
	}

	// A recovery code works once.
	recovered := third.code(h, setup.recovery[0])
	if _, ok := third.session(recovered); !ok {
		t.Fatalf("recovery code: %d %s", recovered.Code, recovered.Body)
	}
	fourth := newBrowser("192.0.2.4")
	fourth.password(h, "owner", teammateOperatorPassword)
	if reused := fourth.code(h, setup.recovery[0]); errorCode(t, reused) != "wrong_code" {
		t.Fatalf("a recovery code worked twice: %d %s", reused.Code, reused.Body)
	}

	// No step of this logs a secret, a code or the username.
	log := strings.Join(logged, "\n")
	for _, forbidden := range append([]string{setup.secret, code, "owner", teammateOperatorPassword}, setup.recovery...) {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
	if !strings.Contains(log, "two-step sign-in turned on") || !strings.Contains(log, "recovery code") {
		t.Fatalf("the log lacks the two-step events:\n%s", log)
	}
}

func TestSecondStepTicketExpiresAfterFiveMinutes(t *testing.T) {
	h := twoStepHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	now := time.Now()
	h.now = func() time.Time { return now }
	b := newBrowser("192.0.2.2")
	b.password(h, "owner", teammateOperatorPassword)
	now = now.Add(secondStepTTL)
	late := b.code(h, authenticatorCode(t, setup.secret, setup.step+1))
	if late.Code != http.StatusUnauthorized || errorCode(t, late) != "sign_in_expired" || b.cookies[cookieName] != nil {
		t.Fatalf("an expired ticket: %d %s", late.Code, late.Body)
	}
	if none := newBrowser("192.0.2.3").code(h, authenticatorCode(t, setup.secret, setup.step+1)); errorCode(t, none) != "sign_in_expired" {
		t.Fatalf("a code without a password: %d %s", none.Code, none.Body)
	}
}

func TestWrongCodesCountTowardTheSignInLimits(t *testing.T) {
	h := twoStepHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	b := newBrowser("192.0.2.2")
	b.password(h, "owner", teammateOperatorPassword)
	wrong := wrongCode(t, setup.secret, setup.step)
	for i := 1; i < maxSecondStepTries; i++ {
		if w := b.code(h, wrong); w.Code != http.StatusUnauthorized || errorCode(t, w) != "wrong_code" {
			t.Fatalf("wrong code %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := b.code(h, wrong); errorCode(t, w) != "sign_in_expired" || b.cookies[secondStepCookieName] != nil {
		t.Fatalf("the ticket outlived %d wrong codes: %d %s", maxSecondStepTries, w.Code, w.Body)
	}
	// The wrong codes locked this client, as wrong passwords would.
	if w := b.password(h, "owner", teammateOperatorPassword); w.Code != http.StatusTooManyRequests {
		t.Fatalf("the client was not locked by wrong codes: %d %s", w.Code, w.Body)
	}
	if w := b.code(h, authenticatorCode(t, setup.secret, setup.step+1)); w.Code == http.StatusOK {
		t.Fatal("a locked client signed in with a code")
	}
}

func TestARightPasswordDoesNotClearWrongCodes(t *testing.T) {
	t.Run("client", func(t *testing.T) {
		h := twoStepHandler(t)
		owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
		setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
		wrong := wrongCode(t, setup.secret, setup.step)
		b := newBrowser("192.0.2.2")
		b.password(h, "owner", teammateOperatorPassword)
		for i := 1; i < clientFailureLimit; i++ {
			b.code(h, wrong)
		}
		if w := b.password(h, "owner", teammateOperatorPassword); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"second_step":true`) {
			t.Fatalf("the right password after wrong codes: %d %s", w.Code, w.Body)
		}
		b.code(h, wrong)
		if w := b.password(h, "owner", teammateOperatorPassword); w.Code != http.StatusTooManyRequests {
			t.Fatalf("the right password cleared the client's wrong codes: %d %s", w.Code, w.Body)
		}
	})
	t.Run("username", func(t *testing.T) {
		h := twoStepHandler(t)
		owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
		setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
		wrong := wrongCode(t, setup.secret, setup.step)
		failures := 0
		for peer := 10; failures < usernameFailureLimit-1; peer++ {
			b := newBrowser(fmt.Sprintf("198.51.100.%d", peer))
			b.password(h, "owner", teammateOperatorPassword)
			for i := 1; i < clientFailureLimit && failures < usernameFailureLimit-1; i++ {
				b.code(h, wrong)
				failures++
			}
		}
		last := newBrowser("203.0.113.1")
		if w := last.password(h, "owner", teammateOperatorPassword); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"second_step":true`) {
			t.Fatalf("the right password after %d wrong codes: %d %s", failures, w.Code, w.Body)
		}
		last.code(h, wrong)
		if w := newBrowser("203.0.113.2").password(h, "owner", teammateOperatorPassword); w.Code != http.StatusTooManyRequests {
			t.Fatalf("the right password cleared the username's wrong codes: %d %s", w.Code, w.Body)
		}
	})
}

func TestLockedClientKeepsItsTicketButCannotUseIt(t *testing.T) {
	h := twoStepHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	b := newBrowser("192.0.2.2")
	b.password(h, "owner", teammateOperatorPassword)
	for i := 0; i < clientFailureLimit; i++ {
		b.password(h, "nobody", "wrong password")
	}
	if w := b.code(h, authenticatorCode(t, setup.secret, setup.step+1)); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a locked client checked a code: %d %s", w.Code, w.Body)
	}
}

func TestKnownDeviceDoesNotSkipTheCode(t *testing.T) {
	h := twoStepHandler(t)
	b := newBrowser("192.0.2.2")
	owner, ok := b.session(b.password(h, "owner", teammateOperatorPassword))
	if !ok || b.cookies[knownDeviceCookieName] == nil {
		t.Fatal("no known-device cookie after a password sign-in")
	}
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	delete(b.cookies, cookieName)
	w := b.password(h, "owner", teammateOperatorPassword)
	if _, ok := b.session(w); ok || !strings.Contains(w.Body.String(), `"second_step":true`) {
		t.Fatalf("the known device skipped the code: %d %s", w.Code, w.Body)
	}
	if _, ok := b.session(b.code(h, authenticatorCode(t, setup.secret, setup.step+1))); !ok {
		t.Fatal("the code did not sign the known device in")
	}
}

func TestTurningTwoStepOnNeedsACodeFromTheNewSecret(t *testing.T) {
	h := twoStepHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	if w := owner.send(t, h, http.MethodPost, twoStepEnablePath, `{"code":"123456"}`); w.Code != http.StatusConflict || errorCode(t, w) != "enrollment_expired" {
		t.Fatalf("enable without a started setup: %d %s", w.Code, w.Body)
	}
	start := owner.send(t, h, http.MethodPost, twoStepStartPath, `{}`)
	var started struct{ Secret, URI string }
	_ = json.Unmarshal(start.Body.Bytes(), &started)
	if !strings.HasPrefix(started.URI, "otpauth://totp/Factory:owner?") || len(started.Secret) != 32 {
		t.Fatalf("start: %d %s", start.Code, start.Body)
	}
	step := uint64(time.Now().Unix()) / 30
	right := authenticatorCode(t, started.Secret, step)
	// A stolen session knows the new secret but not the password, so it cannot add its own authenticator.
	for _, body := range []string{`{"code":"` + right + `"}`, `{"password":"not the owner's password","code":"` + right + `"}`} {
		if w := owner.send(t, h, http.MethodPost, twoStepEnablePath, body); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_password" {
			t.Fatalf("enable without the right password: %d %s", w.Code, w.Body)
		}
	}
	if w := owner.send(t, h, http.MethodPost, twoStepEnablePath, `{"password":"`+teammateOperatorPassword+`","code":"`+wrongCode(t, started.Secret, step)+`"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_code" {
		t.Fatalf("enable with a wrong code: %d %s", w.Code, w.Body)
	}
	if w := owner.send(t, h, http.MethodGet, twoStepPath, ""); !strings.Contains(w.Body.String(), `"enabled":false`) || !strings.Contains(w.Body.String(), `"available":true`) {
		t.Fatalf("state after a wrong code: %s", w.Body)
	}
	if w := signIn(h, "192.0.2.5", "", "owner", teammateOperatorPassword); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "second_step") {
		t.Fatalf("a refused code turned two-step sign-in on: %d %s", w.Code, w.Body)
	}
}

func TestTurningTwoStepOffNeedsThePasswordAndACode(t *testing.T) {
	h := twoStepHandler(t)
	b := newBrowser("192.0.2.2")
	owner, _ := b.session(b.password(h, "owner", teammateOperatorPassword))
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	code := authenticatorCode(t, setup.secret, setup.step+1)
	if w := owner.send(t, h, http.MethodPost, twoStepDisablePath, `{"password":"not the password","code":"`+code+`"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_password" {
		t.Fatalf("turn off with a wrong password: %d %s", w.Code, w.Body)
	}
	if w := owner.send(t, h, http.MethodPost, twoStepDisablePath, `{"password":"`+teammateOperatorPassword+`","code":"`+wrongCode(t, setup.secret, setup.step)+`"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_code" {
		t.Fatalf("turn off with a wrong code: %d %s", w.Code, w.Body)
	}
	if w := owner.send(t, h, http.MethodPost, twoStepDisablePath, `{"password":"`+teammateOperatorPassword+`","code":"`+code+`"}`); w.Code != http.StatusOK {
		t.Fatalf("turn off: %d %s", w.Code, w.Body)
	}
	if w := owner.send(t, h, http.MethodGet, twoStepPath, ""); !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("the session was signed out, or two-step sign-in is still on: %d %s", w.Code, w.Body)
	}
	if w := signIn(h, "192.0.2.3", "", "owner", teammateOperatorPassword); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "second_step") {
		t.Fatalf("the password still needs a code: %d %s", w.Code, w.Body)
	}
}

func TestOnlyTheAdminResetsATeammatesTwoStep(t *testing.T) {
	h := twoStepHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	dana, _, _ := signInAs(t, h, "dana", starting)
	if w := dana.send(t, h, http.MethodPost, twoStepStartPath, `{}`); w.Code != http.StatusForbidden || errorCode(t, w) != "password_change_required" {
		t.Fatalf("two-step setup before choosing a password: %d %s", w.Code, w.Body)
	}
	if w := dana.send(t, h, http.MethodPost, changePasswordPath, `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	turnOnTwoStep(t, h, dana, teammateNewPassword)
	if w := operator.send(t, h, http.MethodGet, teammatesPath, ""); !strings.Contains(w.Body.String(), `"two_step":true`) {
		t.Fatalf("the teammate list does not show two-step sign-in: %s", w.Body)
	}
	if w := dana.send(t, h, http.MethodPost, teammateTwoStepResetPath, `{"username":"dana"}`); w.Code != http.StatusNotFound {
		t.Fatalf("a teammate reset two-step sign-in: %d %s", w.Code, w.Body)
	}
	if w := operator.send(t, h, http.MethodPost, teammateTwoStepResetPath, `{"username":"owner"}`); w.Code == http.StatusOK {
		t.Fatalf("the admin reset its own two-step sign-in as a teammate: %d %s", w.Code, w.Body)
	}
	reset := operator.send(t, h, http.MethodPost, teammateTwoStepResetPath, `{"username":"dana"}`)
	if reset.Code != http.StatusOK || !strings.Contains(reset.Body.String(), `"two_step":false`) {
		t.Fatalf("reset: %d %s", reset.Code, reset.Body)
	}
	if w := dana.send(t, h, http.MethodGet, twoStepPath, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("the teammate's session outlived the reset: %d %s", w.Code, w.Body)
	}
	if _, status, reply := signInAs(t, h, "dana", teammateNewPassword); status != http.StatusOK || reply["authenticated"] != true {
		t.Fatalf("the teammate's password needs a code after the reset: %d %v", status, reply)
	}
}

// A setup nobody confirms does not leave its secret in memory, even when no request follows.
func TestUnconfirmedTwoStepSecretIsDroppedWhenItExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{enrollments: make(map[string]enrollment)}
		waiting := func(want bool, when string) {
			t.Helper()
			synctest.Wait()
			h.mu.Lock()
			defer h.mu.Unlock()
			if _, ok := h.enrollments["session"]; ok != want {
				t.Fatalf("%s: secret kept = %v, want %v", when, ok, want)
			}
		}
		start := func() {
			h.keepEnrollment("session", enrollment{secret: []byte("secret"), expires: time.Now().Add(enrollmentTTL)})
		}
		start()
		time.Sleep(enrollmentTTL / 2)
		start()
		time.Sleep(enrollmentTTL / 2)
		waiting(true, "the first setup's expiry after starting again")
		time.Sleep(enrollmentTTL / 2)
		waiting(false, "after expiry")
	})
}
