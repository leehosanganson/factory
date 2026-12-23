package restweb

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const otherLongPassword = "another-long-password"

func passwordBody(current, next string) string {
	return `{"current_password":"` + current + `","new_password":"` + next + `"}`
}

func sessionFields(t *testing.T, h http.Handler, s webSession) map[string]any {
	t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(s.send(t, h, http.MethodGet, "/ui/session", "").Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestAnyoneWithAPasswordChangesTheirOwn(t *testing.T) {
	h, dir := teammateHandler(t)
	owner, _, reply := signInAs(t, h, "owner", teammateOperatorPassword)
	if reply["password_change"] != "here" {
		t.Fatalf("the admin is not offered a password change: %v", reply["password_change"])
	}
	starting := addTeammate(t, h, owner, "dana")
	dana, _, _ := signInAs(t, h, "dana", starting)
	if w := dana.send(t, h, http.MethodPost, changePasswordPath, passwordBody(starting, teammateNewPassword)); w.Code != http.StatusOK {
		t.Fatalf("starting password: %d %s", w.Code, w.Body)
	}
	for _, person := range []struct {
		username, password string
		session            webSession
	}{{"owner", teammateOperatorPassword, owner}, {"dana", teammateNewPassword, dana}} {
		other, _, reply := signInAs(t, h, person.username, person.password)
		if reply["password_change"] != "here" {
			t.Fatalf("%s is not offered a password change", person.username)
		}
		if w := person.session.send(t, h, http.MethodPost, changePasswordPath, passwordBody(person.password, otherLongPassword)); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", person.username, w.Code, w.Body)
		}
		if sessionFields(t, h, person.session)["authenticated"] != true {
			t.Fatalf("%s: the browser that changed the password was signed out", person.username)
		}
		if sessionFields(t, h, other)["authenticated"] != false {
			t.Fatalf("%s: another browser is still signed in", person.username)
		}
		if _, status, _ := signInAs(t, h, person.username, person.password); status != http.StatusUnauthorized {
			t.Fatalf("%s: the old password still signs in: %d", person.username, status)
		}
	}
	// The environment only ever creates the first account, so a restart keeps the new password.
	t.Setenv("FACTORY_ADMIN_USERNAME", "owner")
	t.Setenv("FACTORY_ADMIN_PASSWORD", teammateOperatorPassword)
	if err := SetupAccountFromEnvironment(dir, "admin"); err != nil {
		t.Fatal(err)
	}
	reopened := restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)
	if _, ok := reopened.Authenticate("owner", otherLongPassword); !ok {
		t.Fatal("a restart with the setup password lost the admin's own password")
	}
}

func TestPasswordChangeNeedsCSRFAndSameOrigin(t *testing.T) {
	h, _ := teammateHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	for _, attempt := range []struct{ origin, csrf string }{{"https://factory.example", ""}, {"https://factory.example", "forged"}, {"https://attacker.invalid", owner.csrf}, {"", owner.csrf}} {
		r := httptest.NewRequest(http.MethodPost, "https://factory.example"+changePasswordPath, strings.NewReader(passwordBody(teammateOperatorPassword, otherLongPassword)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", attempt.origin)
		r.Header.Set("X-CSRF-Token", attempt.csrf)
		r.AddCookie(owner.cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || errorCode(t, w) != "request_rejected" {
			t.Fatalf("%+v: %d %s", attempt, w.Code, w.Body)
		}
	}
	if _, status, _ := signInAs(t, h, "owner", teammateOperatorPassword); status != http.StatusOK {
		t.Fatal("a refused request changed the password")
	}
}

func TestWrongCurrentPasswordsAreLimitedLikeSignIn(t *testing.T) {
	h, _ := teammateHandler(t)
	now := time.Now()
	h.now = func() time.Time { return now }
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	for range clientFailureLimit {
		if w := owner.send(t, h, http.MethodPost, changePasswordPath, passwordBody("not the password", otherLongPassword)); w.Code != http.StatusForbidden || errorCode(t, w) != "wrong_password" {
			t.Fatalf("wrong password: %d %s", w.Code, w.Body)
		}
	}
	locked := owner.send(t, h, http.MethodPost, changePasswordPath, passwordBody(teammateOperatorPassword, otherLongPassword))
	if locked.Code != http.StatusTooManyRequests || locked.Header().Get("Retry-After") != "60" || !strings.Contains(locked.Body.String(), "Try again in 1 minute.") {
		t.Fatalf("after %d wrong passwords: %d %s", clientFailureLimit, locked.Code, locked.Body)
	}
	if _, status, _ := signInAs(t, h, "owner", teammateOperatorPassword); status != http.StatusTooManyRequests {
		t.Fatalf("the same client can go on guessing at sign-in: %d", status)
	}
	now = now.Add(firstLockout)
	if w := owner.send(t, h, http.MethodPost, changePasswordPath, passwordBody(teammateOperatorPassword, otherLongPassword)); w.Code != http.StatusOK {
		t.Fatalf("after the lockout: %d %s", w.Code, w.Body)
	}
}

func TestPasswordChangeKeepsTwoStepSignIn(t *testing.T) {
	h := twoStepHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	setup := turnOnTwoStep(t, h, owner, teammateOperatorPassword)
	if w := owner.send(t, h, http.MethodPost, changePasswordPath, passwordBody(teammateOperatorPassword, otherLongPassword)); w.Code != http.StatusOK {
		t.Fatalf("change: %d %s", w.Code, w.Body)
	}
	b := newBrowser("192.0.2.7")
	r := b.password(h, "owner", otherLongPassword)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"second_step":true`) {
		t.Fatalf("the new password did not lead to the code: %d %s", r.Code, r.Body)
	}
	if w := b.code(h, authenticatorCode(t, setup.secret, setup.step+1)); w.Code != http.StatusOK {
		t.Fatalf("the authenticator app stopped working: %d %s", w.Code, w.Body)
	}
}

func TestPasswordChangeLeavesTokenSignInAlone(t *testing.T) {
	h := testWebHandler(t).(*Handler)
	h.passwords = nil
	b := newBrowser("192.0.2.8")
	w := b.request(h, http.MethodPost, "https://factory.example/ui/login", url.Values{"token": {"web-test-token"}}.Encode(), map[string]string{"Origin": "https://factory.example", "Content-Type": "application/x-www-form-urlencoded"}, false)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "password_change\"") {
		t.Fatalf("token sign-in: %d %s", w.Code, w.Body)
	}
	// With accounts set up, the same token session still has no password of its own to change.
	accounts, _ := teammateHandler(t)
	h.accounts = accounts.accounts
	token, _ := b.session(w)
	if got := b.postJSON(h, changePasswordPath, token.csrf, map[string]string{"current_password": teammateOperatorPassword, "new_password": otherLongPassword}); got.Code != http.StatusNotFound {
		t.Fatalf("a token session changed a password: %d %s", got.Code, got.Body)
	}
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	if got := owner.send(t, h, http.MethodPost, changePasswordPath, passwordBody(teammateOperatorPassword, otherLongPassword)); got.Code != http.StatusOK {
		t.Fatalf("change: %d %s", got.Code, got.Body)
	}
	if reply := b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false); !strings.Contains(reply.Body.String(), `"authenticated":true`) {
		t.Fatalf("the admin's password change ended a token session: %s", reply.Body)
	}
}

func TestPasswordFileAccountsAreToldWhereThePasswordIsSet(t *testing.T) {
	h, dir := teammateHandler(t)
	path := filepath.Join(dir, "web-passwords.json")
	passwords, err := restserver.LoadPasswordAccounts(path, []restserver.PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	h.accounts, h.passwords = nil, passwords
	before, _ := os.ReadFile(path)
	owner, _, reply := signInAs(t, h, "owner", teammateOperatorPassword)
	if reply["password_change"] != "password_file" {
		t.Fatalf("password_change: %v", reply["password_change"])
	}
	if w := owner.send(t, h, http.MethodPost, changePasswordPath, passwordBody(teammateOperatorPassword, otherLongPassword)); w.Code != http.StatusNotFound {
		t.Fatalf("change: %d %s", w.Code, w.Body)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("Factory wrote the server's password file")
	}
}

func TestProviderOnlyAccountIsNotOfferedAPasswordChange(t *testing.T) {
	h, fake, _ := ssoHandler(t)
	b := newBrowser("192.0.2.9")
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, owner, `{"name":"Sam"}`)
	start := b.postJSON(h, "/ui/sign-in/google/start", "", map[string]string{"purpose": "invite", "token": token, "username": "sam"})
	if landed := b.returnFrom(t, h, fake.authorize(t, providerURL(t, start))); landed != "/ui/" {
		t.Fatalf("the invite landed on %q", landed)
	}
	w := b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false)
	if !strings.Contains(w.Body.String(), `"authenticated":true`) || strings.Contains(w.Body.String(), `"password_change"`) {
		t.Fatalf("session: %s", w.Body)
	}
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if got := b.postJSON(h, changePasswordPath, stringField(reply, "csrf"), map[string]string{"current_password": "", "new_password": otherLongPassword}); got.Code != http.StatusConflict || errorCode(t, got) != "no_password" {
		t.Fatalf("change without a password: %d %s", got.Code, got.Body)
	}
}

func TestStartingPasswordIsNotAskedForTwice(t *testing.T) {
	setup := func(t *testing.T) (*Handler, *time.Time, string) {
		h, _ := teammateHandler(t)
		now := time.Now()
		h.now = func() time.Time { return now }
		owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
		return h, &now, addTeammate(t, h, owner, "dana")
	}
	withoutCurrent := func(next string) string { return `{"new_password":"` + next + `"}` }

	t.Run("right after sign-in", func(t *testing.T) {
		h, _, starting := setup(t)
		dana, _, reply := signInAs(t, h, "dana", starting)
		if reply["starting_password_known"] != true || sessionFields(t, h, dana)["starting_password_known"] != true {
			t.Fatalf("the page would ask again: %v", reply)
		}
		for next, code := range map[string]string{"short": "invalid_password", starting: "same_password"} {
			if w := dana.send(t, h, http.MethodPost, changePasswordPath, withoutCurrent(next)); w.Code != http.StatusBadRequest || errorCode(t, w) != code {
				t.Fatalf("new password %q: %d %s", next, w.Code, w.Body)
			}
		}
		if w := dana.send(t, h, http.MethodPost, changePasswordPath, withoutCurrent(teammateNewPassword)); w.Code != http.StatusOK {
			t.Fatalf("first password: %d %s", w.Code, w.Body)
		}
		if fields := sessionFields(t, h, dana); fields["authenticated"] != true || fields["must_change_password"] != false {
			t.Fatalf("session after the change: %v", fields)
		}
		// It works once: the next change needs the password.
		if w := dana.send(t, h, http.MethodPost, changePasswordPath, withoutCurrent(otherLongPassword)); w.Code != http.StatusForbidden || errorCode(t, w) != "current_password_needed" {
			t.Fatalf("second change without the password: %d %s", w.Code, w.Body)
		}
		if _, status, _ := signInAs(t, h, "dana", teammateNewPassword); status != http.StatusOK {
			t.Fatal("the chosen password does not sign in")
		}
	})
	t.Run("only for the browser that signed in, and not for long", func(t *testing.T) {
		h, now, starting := setup(t)
		dana, _, _ := signInAs(t, h, "dana", starting)
		delete(h.startingPasswords, sessionHash(dana.cookie.Value))
		other, _, _ := signInAs(t, h, "dana", starting)
		if w := dana.send(t, h, http.MethodPost, changePasswordPath, withoutCurrent(teammateNewPassword)); errorCode(t, w) != "current_password_needed" {
			t.Fatalf("one browser used another's sign-in: %d %s", w.Code, w.Body)
		}
		*now = now.Add(startingPasswordTTL)
		if _, ok := sessionFields(t, h, other)["starting_password_known"]; ok {
			t.Fatal("the page would not ask although the time is up")
		}
		if w := other.send(t, h, http.MethodPost, changePasswordPath, withoutCurrent(teammateNewPassword)); errorCode(t, w) != "current_password_needed" {
			t.Fatalf("after the time is up: %d %s", w.Code, w.Body)
		}
		if w := other.send(t, h, http.MethodPost, changePasswordPath, passwordBody(starting, teammateNewPassword)); w.Code != http.StatusOK {
			t.Fatalf("typing the starting password: %d %s", w.Code, w.Body)
		}
	})
	t.Run("signing out forgets it", func(t *testing.T) {
		h, _, starting := setup(t)
		dana, _, _ := signInAs(t, h, "dana", starting)
		dana.send(t, h, http.MethodPost, "/ui/logout", "")
		if len(h.startingPasswords) != 0 {
			t.Fatal("a signed-out session is still remembered")
		}
	})
	t.Run("never for someone with their own password", func(t *testing.T) {
		h, _, _ := setup(t)
		owner, _, reply := signInAs(t, h, "owner", teammateOperatorPassword)
		if _, ok := reply["starting_password_known"]; ok {
			t.Fatal("offered to an account without a starting password")
		}
		if w := owner.send(t, h, http.MethodPost, changePasswordPath, withoutCurrent(otherLongPassword)); errorCode(t, w) != "current_password_needed" {
			t.Fatalf("change without the password: %d %s", w.Code, w.Body)
		}
	})
	t.Run("a sign-in that did not prove it still asks", func(t *testing.T) {
		h, fake, _ := ssoHandler(t)
		owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
		starting := addTeammate(t, h, owner, "dana")
		b := newBrowser("192.0.2.9")
		csrf := b.passwordSession(t, h, "dana", starting)
		if w := b.postJSON(h, changePasswordPath, csrf, map[string]string{"new_password": teammateNewPassword}); w.Code != http.StatusOK {
			t.Fatalf("first password: %d %s", w.Code, w.Body)
		}
		b.linkProvider(t, h, fake, csrf, "google", teammateNewPassword)
		setup := turnOnTwoStep(t, h, webSession{cookie: b.cookies[cookieName], csrf: csrf}, teammateNewPassword)
		reset := owner.send(t, h, http.MethodPost, teammateResetPath, `{"username":"dana"}`)
		var issued map[string]any
		_ = json.Unmarshal(reset.Body.Bytes(), &issued)

		google := newBrowser("192.0.2.10")
		google.providerSignIn(t, h, fake, "google")
		if w := google.code(h, authenticatorCode(t, setup.secret, setup.step+1)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"must_change_password":true`) || strings.Contains(w.Body.String(), "starting_password_known") {
			t.Fatalf("a Google sign-in counted as knowing the starting password: %d %s", w.Code, w.Body)
		}
		password := newBrowser("192.0.2.11")
		password.password(h, "dana", stringField(issued, "starting_password"))
		if w := password.code(h, setup.recovery[0]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"starting_password_known":true`) {
			t.Fatalf("a password and code sign-in asks for the password again: %d %s", w.Code, w.Body)
		}
	})
}
