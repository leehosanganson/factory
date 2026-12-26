package restweb

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const inviteePassword = "my-own-long-password"

// createInviteAs has the operator create an invite and returns its token.
func createInviteAs(t *testing.T, h http.Handler, operator webSession, body string) (string, map[string]any) {
	t.Helper()
	w := operator.send(t, h, http.MethodPost, "/ui/api/v1/invites", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", w.Code, w.Body)
	}
	var reply struct {
		Token  string         `json:"token"`
		Invite map[string]any `json:"invite"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Token) < 22 {
		t.Fatalf("invite reply: %s", w.Body)
	}
	return reply.Token, reply.Invite
}

// redeem posts to an invite endpoint without a session, from client address remote.
func redeem(t *testing.T, h http.Handler, path, remote string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "https://factory.example"+path, strings.NewReader(string(data)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://factory.example")
	r.RemoteAddr = remote
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func accept(t *testing.T, h http.Handler, token, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	return redeem(t, h, "/ui/api/v1/invites/accept", "192.0.2.10:4000", map[string]string{"token": token, "username": username, "password": password})
}

func sessionCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	return nil
}

func TestOperatorCreatesListsAndRevokesInvites(t *testing.T) {
	h, dir := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	before := time.Now()
	token, invite := createInviteAs(t, h, operator, `{"name":"Dana Lee"}`)
	expires, err := time.Parse(time.RFC3339, fmt.Sprint(invite["expires_at"]))
	if err != nil || expires.Before(before.Add(7*24*time.Hour-time.Minute)) || expires.After(time.Now().Add(7*24*time.Hour)) {
		t.Fatalf("default expiry: %v %v", invite["expires_at"], err)
	}
	if invite["name"] != "Dana Lee" || invite["created_by"] != "owner" {
		t.Fatalf("invite = %v", invite)
	}
	short, _ := createInviteAs(t, h, operator, `{"expires_in_days":1}`)
	for _, days := range []string{"0", "15"} {
		if w := operator.send(t, h, http.MethodPost, "/ui/api/v1/invites", `{"expires_in_days":`+days+`}`); w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_expiry" {
			t.Fatalf("%s days: %d %s", days, w.Code, w.Body)
		}
	}

	list := operator.send(t, h, http.MethodGet, "/ui/api/v1/invites", "")
	if list.Code != http.StatusOK || strings.Count(list.Body.String(), `"id"`) != 2 {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	data, err := os.ReadFile(filepath.Join(dir, "web-passwords.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{token, short} {
		if strings.Contains(list.Body.String(), secret) || strings.Contains(string(data), secret) {
			t.Fatal("invite token is readable after creation")
		}
	}
	for _, field := range []string{"token_hash", "token"} {
		if strings.Contains(list.Body.String(), `"`+field+`"`) {
			t.Fatalf("list exposes %s: %s", field, list.Body)
		}
	}

	revoke := operator.send(t, h, http.MethodPost, "/ui/api/v1/invites/revoke", `{"id":"`+fmt.Sprint(invite["id"])+`"}`)
	if revoke.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", revoke.Code, revoke.Body)
	}
	if list := operator.send(t, h, http.MethodGet, "/ui/api/v1/invites", ""); strings.Count(list.Body.String(), `"id"`) != 1 {
		t.Fatalf("list after revoke: %s", list.Body)
	}
	if again := operator.send(t, h, http.MethodPost, "/ui/api/v1/invites/revoke", `{"id":"`+fmt.Sprint(invite["id"])+`"}`); again.Code != http.StatusNotFound {
		t.Fatalf("second revoke: %d", again.Code)
	}
	if w := accept(t, h, token, "dana", inviteePassword); w.Code != http.StatusNotFound || errorCode(t, w) != "invite_invalid" {
		t.Fatalf("revoked invite accepted: %d %s", w.Code, w.Body)
	}
}

func TestOnlyTheOperatorManagesInvites(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, invite := createInviteAs(t, h, operator, `{}`)
	joined := accept(t, h, token, "dana", inviteePassword)
	var reply map[string]any
	_ = json.Unmarshal(joined.Body.Bytes(), &reply)
	teammate := webSession{cookie: sessionCookie(joined), csrf: stringField(reply, "csrf")}
	if teammate.cookie == nil || teammate.csrf == "" {
		t.Fatalf("accept did not start a session: %d %s", joined.Code, joined.Body)
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/ui/api/v1/invites", ""},
		{http.MethodPost, "/ui/api/v1/invites", `{}`},
		{http.MethodPost, "/ui/api/v1/invites/revoke", `{"id":"` + fmt.Sprint(invite["id"]) + `"}`},
	} {
		if w := teammate.send(t, h, call.method, call.path, call.body); w.Code != http.StatusForbidden {
			t.Fatalf("teammate %s %s: %d %s", call.method, call.path, w.Code, w.Body)
		}
		if w := (webSession{}).send(t, h, call.method, call.path, call.body); w.Code != http.StatusUnauthorized {
			t.Fatalf("signed out %s %s: %d", call.method, call.path, w.Code)
		}
	}
	noCSRF := webSession{cookie: operator.cookie}
	if w := noCSRF.send(t, h, http.MethodPost, "/ui/api/v1/invites", `{}`); w.Code != http.StatusForbidden || errorCode(t, w) != "request_rejected" {
		t.Fatalf("create without CSRF: %d %s", w.Code, w.Body)
	}
	if list := operator.send(t, h, http.MethodGet, "/ui/api/v1/invites", ""); strings.Contains(list.Body.String(), `"id"`) {
		t.Fatalf("invites changed by others: %s", list.Body)
	}
}

func TestAcceptingAnInviteSignsTheTeammateIn(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{"name":"Dana Lee"}`)
	if w := redeem(t, h, "/ui/api/v1/invites/check", "192.0.2.10:4000", map[string]string{"token": token}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"expires_at"`) {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	w := accept(t, h, token, "dana", inviteePassword)
	if w.Code != http.StatusOK {
		t.Fatalf("accept: %d %s", w.Code, w.Body)
	}
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if reply["authenticated"] != true || reply["role"] != "submitter" || reply["must_change_password"] != false {
		t.Fatalf("accept reply: %v", reply)
	}
	teammate := webSession{cookie: sessionCookie(w), csrf: stringField(reply, "csrf")}
	if teammate.cookie == nil || !teammate.cookie.HttpOnly || !teammate.cookie.Secure || teammate.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie: %+v", teammate.cookie)
	}
	if got := teammate.send(t, h, http.MethodGet, "/ui/api/v1/people", ""); got.Code != http.StatusOK {
		t.Fatalf("teammate call after accept: %d %s", got.Code, got.Body)
	}
	if _, status, _ := signInAs(t, h, "dana", inviteePassword); status != http.StatusOK {
		t.Fatalf("sign in with chosen password: %d", status)
	}
	list := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", "")
	if !strings.Contains(list.Body.String(), `"name":"Dana Lee"`) || !strings.Contains(list.Body.String(), `"must_change_password":false`) {
		t.Fatalf("teammates: %s", list.Body)
	}
}

func TestTheInvitePageShowsAndSendsTheName(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	named, _ := createInviteAs(t, h, operator, `{"name":"Dana Lee"}`)
	unnamed, _ := createInviteAs(t, h, operator, `{}`)
	check := func(token string) *httptest.ResponseRecorder {
		return redeem(t, h, "/ui/api/v1/invites/check", "192.0.2.10:4000", map[string]string{"token": token})
	}
	if w := check(named); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"Dana Lee"`) {
		t.Fatalf("check of a named invite: %d %s", w.Code, w.Body)
	}
	if w := check(unnamed); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":""`) {
		t.Fatalf("check of an invite without a name: %d %s", w.Code, w.Body)
	}
	if w := check("not-an-invite"); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Dana") {
		t.Fatalf("check of a wrong link: %d %s", w.Code, w.Body)
	}
	join := func(token, name, username string) *httptest.ResponseRecorder {
		return redeem(t, h, "/ui/api/v1/invites/accept", "192.0.2.10:4000", map[string]string{"token": token, "name": name, "username": username, "password": inviteePassword})
	}
	if w := join(named, strings.Repeat("n", 81), "dana"); w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_name" {
		t.Fatalf("a name that is too long: %d %s", w.Code, w.Body)
	}
	if w := join(named, "OWNER", "dana"); w.Code != http.StatusConflict || errorCode(t, w) != "name_taken" || !strings.Contains(w.Body.String(), "Someone here already uses that name. Add a last name or choose another.") {
		t.Fatalf("a taken name: %d %s", w.Code, w.Body)
	}
	if w := join(named, "Dana Q. Lee", "dana"); w.Code != http.StatusOK {
		t.Fatalf("join with a changed name: %d %s", w.Code, w.Body)
	}
	if w := join(unnamed, "Riley Chen", "riley"); w.Code != http.StatusOK {
		t.Fatalf("join with a name on an unnamed invite: %d %s", w.Code, w.Body)
	}
	if w := check(named); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "Dana") {
		t.Fatalf("check of a used link: %d %s", w.Code, w.Body)
	}
	list := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", "").Body.String()
	if !strings.Contains(list, `"name":"Dana Q. Lee"`) || !strings.Contains(list, `"name":"Riley Chen"`) || strings.Contains(list, `"name":"Dana Lee"`) {
		t.Fatalf("teammates: %s", list)
	}
}

// Opening an invite in a browser that is already signed in replaces that
// session: the old one must end on the server, not only lose its cookie, so a
// copy of the old cookie cannot keep acting as the previous account.
func TestAcceptingInASignedInBrowserEndsTheOldSession(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{}`)
	r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/invites/accept", strings.NewReader(`{"token":"`+token+`","username":"dana","password":"`+inviteePassword+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://factory.example")
	r.RemoteAddr = "192.0.2.10:4000"
	r.AddCookie(operator.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("accept: %d %s", w.Code, w.Body)
	}
	if fresh := sessionCookie(w); fresh == nil || fresh.Value == operator.cookie.Value {
		t.Fatalf("accept did not start a new session: %+v", fresh)
	}
	if got := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("old session after accept: %d %s", got.Code, got.Body)
	}
}

func TestUnusableInviteLinksGetOneAnswer(t *testing.T) {
	h, dir := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	used, _ := createInviteAs(t, h, operator, `{}`)
	if w := accept(t, h, used, "first", inviteePassword); w.Code != http.StatusOK {
		t.Fatalf("first accept: %d %s", w.Code, w.Body)
	}
	revoked, revokedInvite := createInviteAs(t, h, operator, `{}`)
	operator.send(t, h, http.MethodPost, "/ui/api/v1/invites/revoke", `{"id":"`+fmt.Sprint(revokedInvite["id"])+`"}`)
	expired, _ := createInviteAs(t, h, operator, `{}`)
	expireInvites(t, filepath.Join(dir, "web-passwords.json"))
	h.accounts = restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)

	var bodies []string
	for _, token := range []string{used, revoked, expired, "not-a-real-invite-token"} {
		w := redeem(t, h, "/ui/api/v1/invites/accept", fmt.Sprintf("192.0.2.%d:4000", len(bodies)+20), map[string]string{"token": token, "username": "second", "password": inviteePassword})
		if w.Code != http.StatusNotFound || sessionCookie(w) != nil {
			t.Fatalf("unusable invite: %d %s", w.Code, w.Body)
		}
		bodies = append(bodies, w.Body.String())
		check := redeem(t, h, "/ui/api/v1/invites/check", fmt.Sprintf("192.0.2.%d:4000", len(bodies)+40), map[string]string{"token": token})
		if check.Code != http.StatusNotFound || check.Body.String() != w.Body.String() {
			t.Fatalf("check differs from accept: %d %s", check.Code, check.Body)
		}
	}
	for _, body := range bodies[1:] {
		if body != bodies[0] {
			t.Fatalf("unusable invites answer differently: %q and %q", bodies[0], body)
		}
	}
}

// expireInvites rewrites the account file so every invite expired an hour ago.
func expireInvites(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	for _, invite := range doc["invites"].([]any) {
		invite.(map[string]any)["expires_at"] = past
	}
	data, _ = json.Marshal(doc)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRefusedChoicesDoNotUseTheInvite(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{}`)
	for _, c := range []struct{ username, password, code string }{
		{"bad name", inviteePassword, "invalid_username"},
		{"dana", "short", "invalid_password"},
		{"owner", inviteePassword, "username_taken"},
	} {
		w := accept(t, h, token, c.username, c.password)
		if errorCode(t, w) != c.code || sessionCookie(w) != nil {
			t.Fatalf("accept %q: %d %s", c.username, w.Code, w.Body)
		}
	}
	if w := accept(t, h, token, "dana", inviteePassword); w.Code != http.StatusOK {
		t.Fatalf("accept after refusals: %d %s", w.Code, w.Body)
	}
	if w := accept(t, h, token, "dana2", inviteePassword); w.Code != http.StatusNotFound || errorCode(t, w) != "invite_invalid" {
		t.Fatalf("second accept: %d %s", w.Code, w.Body)
	}
}

func TestConcurrentAcceptsMakeOneAccount(t *testing.T) {
	h, _ := teammateHandler(t)
	h.loginSlots = make(chan struct{}, 8)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{}`)
	const attempts = 4
	codes := make(chan int, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- redeem(t, h, "/ui/api/v1/invites/accept", fmt.Sprintf("192.0.2.%d:4000", 100+i), map[string]string{"token": token, "username": fmt.Sprintf("person%d", i), "password": inviteePassword}).Code
		}()
	}
	wg.Wait()
	close(codes)
	accepted := 0
	for code := range codes {
		if code == http.StatusOK {
			accepted++
		} else if code != http.StatusNotFound {
			t.Fatalf("unexpected status %d", code)
		}
	}
	list := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", "")
	if accepted != 1 || strings.Count(list.Body.String(), `"username"`) != 1 {
		t.Fatalf("%d accepts succeeded; teammates %s", accepted, list.Body)
	}
}

func TestInviteAttemptsAreLimitedPerClientAndNeverLogged(t *testing.T) {
	h, _ := teammateHandler(t)
	var logged []string
	h.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, operator, `{}`)
	guesses := []string{}
	for i := range clientFailureLimit {
		guess := fmt.Sprintf("guessed-token-%d-abcdefghijklmnop", i)
		guesses = append(guesses, guess)
		if w := redeem(t, h, "/ui/api/v1/invites/check", "198.51.100.7:5000", map[string]string{"token": guess}); w.Code != http.StatusNotFound {
			t.Fatalf("guess %d: %d", i, w.Code)
		}
	}
	locked := redeem(t, h, "/ui/api/v1/invites/accept", "198.51.100.7:5000", map[string]string{"token": token, "username": "dana", "password": inviteePassword})
	if locked.Code != http.StatusTooManyRequests || locked.Header().Get("Retry-After") == "" || errorCode(t, locked) != "too_many_attempts" {
		t.Fatalf("locked client: %d %s", locked.Code, locked.Body)
	}
	if _, status, _ := signInAs(t, h, "owner", teammateOperatorPassword); status != http.StatusOK {
		t.Fatalf("invite failures blocked sign-in: %d", status)
	}
	if w := accept(t, h, token, "dana", inviteePassword); w.Code != http.StatusOK {
		t.Fatalf("another client: %d %s", w.Code, w.Body)
	}
	if len(logged) == 0 {
		t.Fatal("refused invite attempts were not logged")
	}
	all := strings.Join(logged, "\n")
	for _, secret := range append(guesses, token) {
		if strings.Contains(all, secret) {
			t.Fatalf("log holds an invite token: %s", all)
		}
	}
}

func TestInvitePageKeepsTheLinkPrivate(t *testing.T) {
	h, _ := teammateHandler(t)
	h.dashboard = stubDashboard
	r := httptest.NewRequest(http.MethodGet, "https://factory.example/ui/invite", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("invite page: %d %s", w.Code, w.Header())
	}
	if w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("invite page headers: %v", w.Header())
	}
	r = httptest.NewRequest(http.MethodGet, "https://factory.example/ui/invite?token=abc", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("token in the query was accepted: %d", w.Code)
	}
	cross := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/invites/accept", strings.NewReader(`{"token":"x","username":"dana","password":"`+inviteePassword+`"}`))
	cross.Header.Set("Content-Type", "application/json")
	cross.Header.Set("Origin", "https://attacker.invalid")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, cross)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin accept: %d", w.Code)
	}
}
