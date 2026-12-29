package restweb

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	teammateOperatorPassword = "operator-password-long"
	teammateNewPassword      = "a-brand-new-password"
)

// teammateHandler serves the UI with a setup-directory account file holding the operator.
func teammateHandler(t *testing.T) (*Handler, string) {
	t.Helper()
	dir := t.TempDir()
	if err := createSetupAccount(dir, "admin", "owner", teammateOperatorPassword); err != nil {
		t.Fatal(err)
	}
	h := testWebHandler(t).(*Handler)
	h.accounts = restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil)
	return h, dir
}

type webSession struct {
	cookie *http.Cookie
	csrf   string
}

func signInAs(t *testing.T, h http.Handler, username, password string) (webSession, int, map[string]any) {
	t.Helper()
	form := url.Values{"username": {username}, "password": {password}}.Encode()
	r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(form))
	r.Header.Set("Origin", "https://factory.example")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	session := webSession{csrf: stringField(reply, "csrf")}
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			session.cookie = c
		}
	}
	return session, w.Code, reply
}

func (s webSession) send(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://factory.example"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://factory.example")
	if s.cookie != nil {
		r.AddCookie(s.cookie)
	}
	if s.csrf != "" {
		r.Header.Set("X-CSRF-Token", s.csrf)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func stringField(m map[string]any, key string) string {
	value, _ := m[key].(string)
	return value
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body %q: %v", w.Body.String(), err)
	}
	return body.Error.Code
}

// addTeammate has the operator add a teammate and returns the starting password.
func addTeammate(t *testing.T, h http.Handler, operator webSession, username string) string {
	t.Helper()
	w := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates", `{"name":"Dana Lee","username":"`+username+`"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("add teammate: %d %s", w.Code, w.Body)
	}
	var reply struct {
		StartingPassword string `json:"starting_password"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.StartingPassword) < 20 {
		t.Fatalf("starting password missing: %s", w.Body)
	}
	return reply.StartingPassword
}

func TestOperatorManagesTeammatesWithoutLeakingCredentials(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, status, reply := signInAs(t, h, "owner", teammateOperatorPassword)
	if status != http.StatusOK || reply["role"] != "operator" || reply["must_change_password"] != false {
		t.Fatalf("operator sign-in: %d %v", status, reply)
	}
	password := addTeammate(t, h, operator, "dana")
	list := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", "")
	if list.Code != http.StatusOK {
		t.Fatalf("list: %d", list.Code)
	}
	body := list.Body.String()
	for _, forbidden := range []string{password, "password_hash", "salt"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("teammate list exposes %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, `"username":"dana"`) || !strings.Contains(body, `"must_change_password":true`) {
		t.Fatalf("teammate list: %s", body)
	}
	duplicate := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates", `{"name":"Owner two","username":"owner"}`)
	if duplicate.Code != http.StatusConflict || errorCode(t, duplicate) != "username_taken" {
		t.Fatalf("operator username reused: %d %s", duplicate.Code, duplicate.Body)
	}
	invalid := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates", `{"name":"Bad","username":"bad name"}`)
	if invalid.Code != http.StatusBadRequest || errorCode(t, invalid) != "invalid_username" {
		t.Fatalf("invalid username: %d %s", invalid.Code, invalid.Body)
	}
	extra := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates", `{"name":"Extra","username":"extra","role":"operator"}`)
	if extra.Code != http.StatusBadRequest {
		t.Fatalf("unknown field accepted: %d", extra.Code)
	}
}

func TestOperatorEndpointsNeedCSRFAndSameOrigin(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/teammates", strings.NewReader(`{"name":"Dana","username":"dana"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://factory.example")
	r.AddCookie(operator.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("add without CSRF token: %d", w.Code)
	}
	if got := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates/remove", `{"username":"nobody"}`); got.Code != http.StatusNotFound || errorCode(t, got) != "not_found" {
		t.Fatalf("remove of a missing teammate: %d %s", got.Code, got.Body)
	}
	r = httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/teammates", strings.NewReader(`{"name":"Dana","username":"dana"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://attacker.invalid")
	r.Header.Set("X-CSRF-Token", operator.csrf)
	r.AddCookie(operator.cookie)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin add: %d", w.Code)
	}
}

func TestTeammateSignInRequiresNewPasswordBeforeAnyProxiedCall(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")

	teammate, status, reply := signInAs(t, h, "dana", starting)
	if status != http.StatusOK || reply["role"] != "submitter" || reply["must_change_password"] != true {
		t.Fatalf("teammate sign-in: %d %v", status, reply)
	}
	if _, ok := reply["repositories"]; ok {
		t.Fatal("must-change session received workspace data")
	}
	// Without this the page cannot drop the unsent text of whoever used the browser before.
	if id, _ := reply["principal_id"].(string); id == "" || sessionFields(t, h, teammate)["principal_id"] != id {
		t.Fatalf("must-change session does not say who it is: %v", reply)
	}
	session := teammate.send(t, h, http.MethodGet, "/ui/session", "")
	if !strings.Contains(session.Body.String(), `"must_change_password":true`) {
		t.Fatalf("session status hides the flag: %s", session.Body)
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/ui/api/v1/threads", ""},
		{http.MethodPost, "/ui/api/v1/threads", `{}`},
		{http.MethodGet, "/ui/api/v1/people", ""},
	} {
		w := teammate.send(t, h, call.method, call.path, call.body)
		if w.Code != http.StatusForbidden || errorCode(t, w) != "password_change_required" {
			t.Fatalf("%s %s before change: %d %s", call.method, call.path, w.Code, w.Body)
		}
	}
	wrong := teammate.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"not-the-password","new_password":"`+teammateNewPassword+`"}`)
	if wrong.Code != http.StatusForbidden || errorCode(t, wrong) != "wrong_password" {
		t.Fatalf("wrong current password: %d %s", wrong.Code, wrong.Body)
	}
	short := teammate.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"short"}`)
	if short.Code != http.StatusBadRequest {
		t.Fatalf("short new password: %d", short.Code)
	}
	changed := teammate.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`)
	if changed.Code != http.StatusOK || !strings.Contains(changed.Body.String(), `"must_change_password":false`) {
		t.Fatalf("change password: %d %s", changed.Code, changed.Body)
	}
	if w := teammate.send(t, h, http.MethodGet, "/ui/api/v1/people", ""); w.Code != http.StatusOK {
		t.Fatalf("teammate call after change: %d %s", w.Code, w.Body)
	}
	if _, status, reply := signInAs(t, h, "dana", starting); status != http.StatusUnauthorized {
		t.Fatalf("starting password still signs in: %d %v", status, reply)
	}
	if _, status, reply := signInAs(t, h, "dana", teammateNewPassword); status != http.StatusOK || reply["must_change_password"] != false || reply["role"] != "submitter" {
		t.Fatalf("new password sign-in: %d %v", status, reply)
	}
}

func TestAdminNameAcrossSignInModes(t *testing.T) {
	for _, strict := range []bool{false, true} {
		h, dir := teammateHandler(t)
		path := filepath.Join(dir, "web-passwords.json")
		load := func() *restserver.PasswordAccounts {
			passwords, err := restserver.LoadPasswordAccounts(path, []restserver.PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}, "admin")
			if err != nil {
				t.Fatal(err)
			}
			return passwords
		}
		if strict {
			h.accounts = nil
			h.passwords = load()
		}
		operator, status, reply := signInAs(t, h, "owner", teammateOperatorPassword)
		if status != 200 || reply["account_name"] == "owner" || reply["account_name"] == nil {
			t.Fatal("missing public name")
		}
		for _, name := range []string{"  ", strings.Repeat("x", 81), "Jo\nLee"} {
			body, _ := json.Marshal(map[string]string{"name": name})
			if w := operator.send(t, h, http.MethodPost, accountNamePath, string(body)); w.Code != 400 {
				t.Fatalf("invalid name: %d", w.Code)
			}
		}
		if w := operator.send(t, h, http.MethodPost, accountNamePath, `{"name":" Jo Lee "}`); w.Code != 200 {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		if strict {
			if h.passwords.AdminName() != "Jo Lee" || load().AdminName() != "Jo Lee" {
				t.Fatal("strict name not saved")
			}
		} else if h.accounts.AdminName() != "Jo Lee" || restserver.OpenAccountStore(path, "admin", nil).AdminName() != "Jo Lee" {
			t.Fatal("setup name not saved")
		}
		if _, status, _ := signInAs(t, h, "owner", teammateOperatorPassword); status != 200 {
			t.Fatal("sign-in failed after name change")
		}
	}
}

func TestTeammateChangesOnlyTheirOwnName(t *testing.T) {
	h, dir := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	addTeammate(t, h, operator, "eve")
	// names reads the file again, so it shows what was saved.
	names := func() string {
		store, got := restserver.OpenAccountStore(filepath.Join(dir, "web-passwords.json"), "admin", nil), []string{}
		for _, teammate := range store.Teammates() {
			got = append(got, teammate.Username+"="+teammate.Name)
		}
		return strings.Join(append(got, "admin="+store.AdminName()), ",")
	}
	const before = "dana=Dana Lee,eve=Dana Lee,admin="
	dana, _, reply := signInAs(t, h, "dana", starting)
	if _, ok := reply["account_name"]; ok {
		t.Fatal("a session that must change its password was offered a name change")
	}
	if w := dana.send(t, h, http.MethodPost, accountNamePath, `{"name":"Dee"}`); w.Code != http.StatusForbidden || errorCode(t, w) != "password_change_required" {
		t.Fatalf("name before the password change: %d %s", w.Code, w.Body)
	}
	if w := dana.send(t, h, http.MethodPost, changePasswordPath, `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change password: %d", w.Code)
	}
	if w := dana.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(w.Body.String(), `"account_name":"Dana Lee"`) {
		t.Fatalf("session has no own name: %s", w.Body)
	}
	for _, body := range []string{`{"name":"  "}`, `{"name":"` + strings.Repeat("x", 81) + `"}`, `{"name":"Dana\nLee"}`} {
		if w := dana.send(t, h, http.MethodPost, accountNamePath, body); w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_name" {
			t.Fatalf("invalid name %s: %d %s", body, w.Code, w.Body)
		}
	}
	for _, body := range []string{`{"name":"EVE"}`, `{"name":"Admin"}`} {
		if w := dana.send(t, h, http.MethodPost, accountNamePath, body); w.Code != http.StatusConflict || errorCode(t, w) != "name_taken" {
			t.Fatalf("taken name %s: %d %s", body, w.Code, w.Body)
		}
	}
	for _, body := range []string{`{"name":"Eve","username":"eve"}`, `{"name":"Eve","principal_id":"tm-eve"}`, `{"name":"Eve","username":"owner"}`, `{"name":"Dana","role":"operator"}`} {
		if w := dana.send(t, h, http.MethodPost, accountNamePath, body); w.Code != http.StatusBadRequest {
			t.Fatalf("request naming more than a name %s: %d", body, w.Code)
		}
	}
	if w := (webSession{}).send(t, h, http.MethodPost, accountNamePath, `{"name":"Eve"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", w.Code)
	}
	if w := (webSession{cookie: dana.cookie, csrf: "wrong"}).send(t, h, http.MethodPost, accountNamePath, `{"name":"Eve"}`); w.Code != http.StatusForbidden {
		t.Fatalf("wrong CSRF token: %d", w.Code)
	}
	if got := names(); got != before {
		t.Fatalf("a refused request changed a name: %s", got)
	}

	if w := dana.send(t, h, http.MethodPost, accountNamePath, `{"name":" Dana Diaz "}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"Dana Diaz"`) {
		t.Fatalf("own name: %d %s", w.Code, w.Body)
	}
	if got := names(); got != "dana=Dana Diaz,eve=Dana Lee,admin=" {
		t.Fatalf("saved names: %s", got)
	}
	// The change keeps the session, its role and the password.
	if w := dana.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(w.Body.String(), `"account_name":"Dana Diaz"`) || !strings.Contains(w.Body.String(), `"role":"submitter"`) {
		t.Fatalf("session after the change: %s", w.Body)
	}
	if _, status, _ := signInAs(t, h, "dana", teammateNewPassword); status != http.StatusOK {
		t.Fatalf("sign-in after the change: %d", status)
	}
	if w := operator.send(t, h, http.MethodPost, accountNamePath, `{"name":"Jo Lee"}`); w.Code != http.StatusOK || names() != "dana=Dana Diaz,eve=Dana Lee,admin=Jo Lee" {
		t.Fatalf("operator name: %d %s", w.Code, names())
	}
}

// A submitter from the server configuration has a name Factory does not write, in either kind of password file.
func TestConfiguredSubmitterNameIsReadOnly(t *testing.T) {
	hash, err := pbkdf2.Key(sha256.New, teammateNewPassword, make([]byte, 16), restserver.PasswordIterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	principals := []restserver.PrincipalConfig{{ID: "alice", Role: "submitter", Enabled: true}}
	for _, strict := range []bool{false, true} {
		data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": "alice", "principal_id": "alice", "salt": strings.Repeat("00", 16), "password_hash": hex.EncodeToString(hash)}}})
		path := filepath.Join(t.TempDir(), "web-passwords.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		h := testWebHandler(t).(*Handler)
		if strict {
			if h.passwords, err = restserver.LoadPasswordAccounts(path, principals, "admin"); err != nil {
				t.Fatal(err)
			}
		} else {
			h.accounts = restserver.OpenAccountStore(path, "admin", principals)
		}
		alice, status, reply := signInAs(t, h, "alice", teammateNewPassword)
		if _, ok := reply["account_name"]; status != http.StatusOK || ok {
			t.Fatalf("strict %v sign-in: %d %v", strict, status, reply)
		}
		if w := alice.send(t, h, http.MethodPost, accountNamePath, `{"name":"Eve"}`); w.Code != http.StatusNotFound {
			t.Fatalf("strict %v name change: %d %s", strict, w.Code, w.Body)
		}
		if after, err := os.ReadFile(path); err != nil || string(after) != string(data) {
			t.Fatalf("strict %v: the file changed: %v", strict, err)
		}
	}
}

func TestTeammateCannotReachOperatorEndpoints(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	teammate, _, _ := signInAs(t, h, "dana", starting)
	if w := teammate.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change: %d", w.Code)
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/ui/api/v1/teammates", ""},
		{http.MethodPost, "/ui/api/v1/teammates", `{"name":"Eve","username":"eve"}`},
		{http.MethodPost, teammatesPath + "/email", `{"username":"dana","email":"test@example.org"}`},
		{http.MethodPost, teammatesPath + "/enabled", `{"username":"dana","enabled":false}`},
		{http.MethodPost, "/ui/api/v1/teammates/reset", `{"username":"dana"}`},
		{http.MethodPost, "/ui/api/v1/teammates/remove", `{"username":"dana"}`},
	} {
		if w := teammate.send(t, h, call.method, call.path, call.body); w.Code != http.StatusNotFound {
			t.Fatalf("teammate %s %s: %d", call.method, call.path, w.Code)
		}
	}
	list := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", "")
	if !strings.Contains(list.Body.String(), `"enabled":true`) || strings.Contains(list.Body.String(), `"username":"eve"`) {
		t.Fatalf("teammate changed accounts: %s", list.Body)
	}
}

func TestRemovedTeammateCannotSignInAndLiveSessionEnds(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	teammate, status, _ := signInAs(t, h, "dana", starting)
	if status != http.StatusOK {
		t.Fatalf("teammate sign-in: %d", status)
	}
	if w := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates/remove", `{"username":"dana"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := teammate.send(t, h, http.MethodGet, "/ui/api/v1/threads", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("live session after removal: %d", w.Code)
	}
	if session := teammate.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(session.Body.String(), `"authenticated":false`) {
		t.Fatalf("removed session still authenticated: %s", session.Body)
	}
	if _, status, _ := signInAs(t, h, "dana", starting); status != http.StatusUnauthorized {
		t.Fatalf("removed teammate signed in: %d", status)
	}
}

func TestResetEndsSessionsAndRequiresNewPassword(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	teammate, _, _ := signInAs(t, h, "dana", starting)
	if w := teammate.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change: %d", w.Code)
	}
	reset := operator.send(t, h, http.MethodPost, "/ui/api/v1/teammates/reset", `{"username":"dana"}`)
	var resetReply struct {
		StartingPassword string `json:"starting_password"`
	}
	if reset.Code != http.StatusOK || json.Unmarshal(reset.Body.Bytes(), &resetReply) != nil || len(resetReply.StartingPassword) < 20 {
		t.Fatalf("reset: %d %s", reset.Code, reset.Body)
	}
	if w := teammate.send(t, h, http.MethodGet, "/ui/api/v1/threads", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("session survived reset: %d", w.Code)
	}
	if _, status, _ := signInAs(t, h, "dana", teammateNewPassword); status != http.StatusUnauthorized {
		t.Fatalf("password before reset still works: %d", status)
	}
	if _, status, reply := signInAs(t, h, "dana", resetReply.StartingPassword); status != http.StatusOK || reply["must_change_password"] != true {
		t.Fatalf("reset password: %d %v", status, reply)
	}
}

func TestSetupStillLoadsWithTeammatesPresent(t *testing.T) {
	h, dir := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	addTeammate(t, h, operator, "dana")
	w := httptest.NewRecorder()
	NewSetup(dir, "admin", nil).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://localhost/ui/setup", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"required":false`) {
		t.Fatalf("setup with teammates: %d %s", w.Code, w.Body)
	}
}

func TestPasswordChangeSharesTheSignInLimit(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	teammate, _, _ := signInAs(t, h, "dana", starting)
	h.mu.Lock()
	h.loginAttempts = 30
	h.mu.Unlock()
	w := teammate.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("password change past the limit: %d %s", w.Code, w.Body)
	}
	if mustChange := h.accounts.MustChange("dana"); !mustChange {
		t.Fatal("a refused change still changed the password")
	}
}

func TestAccountEndpointsRequireSignIn(t *testing.T) {
	h, _ := teammateHandler(t)
	anonymous := webSession{}
	for _, call := range []struct{ method, path string }{
		{http.MethodGet, "/ui/api/v1/teammates"},
		{http.MethodPost, "/ui/api/v1/teammates"},
		{http.MethodPost, "/ui/api/v1/teammates/reset"},
		{http.MethodPost, "/ui/api/v1/teammates/remove"},
		{http.MethodPost, "/ui/api/v1/account/password"},
	} {
		if w := anonymous.send(t, h, call.method, call.path, `{}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("signed out %s %s: %d", call.method, call.path, w.Code)
		}
	}
}

func TestAccountBodiesMustBeSmallJSON(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	post := func(contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/teammates", strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("Origin", "https://factory.example")
		r.Header.Set("X-CSRF-Token", operator.csrf)
		r.AddCookie(operator.cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	valid := `{"name":"Dana","username":"dana"}`
	if w := post("text/plain", valid); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain body: %d", w.Code)
	}
	if w := post("", valid); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("missing content type: %d", w.Code)
	}
	if w := post("application/json", valid+"{}"); w.Code != http.StatusBadRequest {
		t.Fatalf("two JSON objects: %d", w.Code)
	}
	oversized := `{"name":"` + strings.Repeat("n", 9000) + `","username":"big"}`
	if w := post("application/json", oversized); w.Code != http.StatusBadRequest {
		t.Fatalf("body over 8192 bytes: %d", w.Code)
	}
	if list := operator.send(t, h, http.MethodGet, "/ui/api/v1/teammates", ""); strings.Contains(list.Body.String(), `"username":"big"`) {
		t.Fatalf("oversized body created a teammate: %s", list.Body)
	}
}

func TestStrictModeHasNoTeammateRoutes(t *testing.T) {
	h := testWebHandler(t)
	form := url.Values{"token": {"web-test-token"}}.Encode()
	r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(form))
	r.Header.Set("Origin", "https://factory.example")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if w.Code != http.StatusOK || reply["role"] != "operator" {
		t.Fatalf("strict operator sign-in: %d %v", w.Code, reply)
	}
	operator := webSession{csrf: stringField(reply, "csrf")}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == cookieName {
			operator.cookie = cookie
		}
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/ui/api/v1/teammates", ""},
		{http.MethodPost, "/ui/api/v1/teammates", `{"name":"Dana","username":"dana"}`},
		{http.MethodPost, "/ui/api/v1/teammates/reset", `{"username":"dana"}`},
		{http.MethodPost, "/ui/api/v1/teammates/remove", `{"username":"dana"}`},
		{http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"a","new_password":"b"}`},
	} {
		if w := operator.send(t, h, call.method, call.path, call.body); w.Code != http.StatusNotFound {
			t.Fatalf("strict mode %s %s: %d", call.method, call.path, w.Code)
		}
	}
}

func TestOpenModeKeepsItsSignInAndHidesTeammates(t *testing.T) {
	h := signInOffHandler(t, openFront())
	reply, cookie := getLocalSession(t, h, "localhost:8443", proxyAddress)
	if !reply.Authenticated || !reply.SignInOff || reply.Role != "operator" || cookie == nil {
		t.Fatalf("open mode did not sign the local browser in: %+v", reply)
	}
	name := localRequest(http.MethodPost, accountNamePath, "localhost:8443", proxyAddress, `{"name":"Eve"}`)
	name.AddCookie(cookie)
	name.Header.Set("Content-Type", "application/json")
	name.Header.Set("Origin", "https://localhost:8443")
	name.Header.Set("X-CSRF-Token", reply.CSRF)
	out := httptest.NewRecorder()
	h.ServeHTTP(out, name)
	if out.Code != 404 {
		t.Fatalf("open mode change name: %d", out.Code)
	}
	add := localRequest(http.MethodPost, "/ui/api/v1/teammates", "localhost:8443", proxyAddress, `{"name":"Dana","username":"dana"}`)
	add.Header.Set("Content-Type", "application/json")
	add.Header.Set("Origin", "https://localhost:8443")
	add.Header.Set("X-CSRF-Token", reply.CSRF)
	add.AddCookie(cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, add)
	if w.Code != http.StatusNotFound {
		t.Fatalf("open mode teammate call: %d %s", w.Code, w.Body)
	}
	login := localRequest(http.MethodPost, "/ui/login", "localhost:8443", proxyAddress, url.Values{"username": {"dana"}, "password": {"anything-long-enough"}}.Encode())
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	login.Header.Set("Origin", "https://localhost:8443")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, login)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("open mode account sign-in: %d %s", w.Code, w.Body)
	}
}

func TestSessionsEndWhenAnAccountChangesWithoutTheHandler(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	teammate, _, _ := signInAs(t, h, "dana", starting)
	if reply := teammate.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(reply.Body.String(), `"authenticated":true`) {
		t.Fatalf("teammate session before reset: %s", reply.Body)
	}
	// The store changes directly, so only the per-request credential check can end the session.
	_, fresh, err := h.accounts.ResetTeammate("dana")
	if err != nil {
		t.Fatal(err)
	}
	if reply := teammate.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(reply.Body.String(), `"authenticated":false`) {
		t.Fatalf("reset left the old session signed in: %s", reply.Body)
	}
	second, status, _ := signInAs(t, h, "dana", fresh)
	if status != http.StatusOK {
		t.Fatalf("sign-in after reset: %d", status)
	}
	if _, _, err := h.accounts.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	if reply := second.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(reply.Body.String(), `"authenticated":false`) {
		t.Fatalf("removal left the session signed in: %s", reply.Body)
	}
}

func TestPasswordChangeKeepsOwnSessionAndEndsOthers(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, operator, "dana")
	first, _, _ := signInAs(t, h, "dana", starting)
	second, _, _ := signInAs(t, h, "dana", starting)
	if w := first.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change: %d %s", w.Code, w.Body)
	}
	if reply := first.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(reply.Body.String(), `"authenticated":true`) {
		t.Fatalf("own session ended after password change: %s", reply.Body)
	}
	if reply := second.send(t, h, http.MethodGet, "/ui/session", ""); !strings.Contains(reply.Body.String(), `"authenticated":false`) {
		t.Fatalf("other session survived password change: %s", reply.Body)
	}
}
