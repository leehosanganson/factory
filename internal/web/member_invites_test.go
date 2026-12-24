package restweb

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// joinByInvite makes an account through an invite of session and returns the new person's session.
func joinByInvite(t *testing.T, h http.Handler, session webSession, username string) webSession {
	t.Helper()
	token, _ := createInviteAs(t, h, session, `{}`)
	return joinedSession(t, accept(t, h, token, username, inviteePassword))
}

func joinedSession(t *testing.T, w *httptest.ResponseRecorder) webSession {
	t.Helper()
	var reply map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	joined := webSession{cookie: sessionCookie(w), csrf: stringField(reply, "csrf")}
	if joined.cookie == nil {
		t.Fatalf("no session: %d %s", w.Code, w.Body)
	}
	return joined
}

func letMembersInvite(t *testing.T, h http.Handler, operator webSession, on bool) string {
	t.Helper()
	w := operator.send(t, h, http.MethodPost, memberInvitesPath, fmt.Sprintf(`{"enabled":%v}`, on))
	if w.Code != http.StatusOK {
		t.Fatalf("switch to %v: %d %s", on, w.Code, w.Body)
	}
	return w.Body.String()
}

func canInvite(t *testing.T, h http.Handler, session webSession) any {
	t.Helper()
	var reply map[string]any
	_ = json.Unmarshal(session.send(t, h, http.MethodGet, "/ui/session", "").Body.Bytes(), &reply)
	return reply["can_invite"]
}

func TestAMemberInvitesWhileTheAdminAllowsIt(t *testing.T) {
	h, _ := teammateHandler(t)
	var logged []string
	h.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	tom := joinByInvite(t, h, operator, "tom")
	if w := tom.send(t, h, http.MethodPost, accountNamePath, `{"name":"Tom Becker"}`); w.Code != http.StatusOK {
		t.Fatalf("name: %d %s", w.Code, w.Body)
	}
	if canInvite(t, h, tom) != false || canInvite(t, h, operator) != true {
		t.Fatal("the session says the wrong people can invite before the switch")
	}
	for _, body := range []string{`{}`, `{"expires_in_days":30}`, `not json`} {
		if w := tom.send(t, h, http.MethodPost, invitesPath, body); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" || !strings.Contains(w.Body.String(), "Only the admin can invite people here.") {
			t.Fatalf("invite with %s while off: %d %s", body, w.Code, w.Body)
		}
	}

	if got := letMembersInvite(t, h, operator, true); !strings.Contains(got, `"members_can_invite":true`) || !strings.Contains(got, `"cancelled":0`) {
		t.Fatalf("switch on: %s", got)
	}
	if canInvite(t, h, tom) != true {
		t.Fatal("the session does not say the member can invite")
	}
	token, invite := createInviteAs(t, h, tom, `{"name":"Riley Chen"}`)
	_, admins := createInviteAs(t, h, operator, `{}`)
	check := redeem(t, h, inviteCheckPath, "192.0.2.10:4000", map[string]string{"token": token})
	if !strings.Contains(check.Body.String(), `"inviter":"Tom Becker"`) || strings.Contains(check.Body.String(), "tm-tom") {
		t.Fatalf("the invite page gets %s", check.Body)
	}
	own := tom.send(t, h, http.MethodGet, invitesPath, "")
	if strings.Count(own.Body.String(), `"id"`) != 1 || !strings.Contains(own.Body.String(), fmt.Sprint(invite["id"])) || strings.Contains(own.Body.String(), "owner") {
		t.Fatalf("the member sees %s", own.Body)
	}
	all := operator.send(t, h, http.MethodGet, invitesPath, "")
	if strings.Count(all.Body.String(), `"id"`) != 2 || !strings.Contains(all.Body.String(), `"created_by_name":"Tom Becker"`) || !strings.Contains(all.Body.String(), `"created_by_name":"Admin"`) || strings.Count(all.Body.String(), `"from_member":true`) != 1 {
		t.Fatalf("the admin sees %s", all.Body)
	}
	foreign := tom.send(t, h, http.MethodPost, inviteRevokePath, `{"id":"`+fmt.Sprint(admins["id"])+`"}`)
	unknown := tom.send(t, h, http.MethodPost, inviteRevokePath, `{"id":"0123456789abcdef"}`)
	if foreign.Code != http.StatusNotFound || foreign.Code != unknown.Code || foreign.Body.String() != unknown.Body.String() {
		t.Fatalf("another person's invite answers %d %s, an unknown one %d %s", foreign.Code, foreign.Body, unknown.Code, unknown.Body)
	}
	if w := accept(t, h, token, "riley", inviteePassword); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"role":"submitter"`) {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	list := operator.send(t, h, http.MethodGet, teammatesPath, "")
	if !strings.Contains(list.Body.String(), `"members_can_invite":true`) || !strings.Contains(list.Body.String(), `"invited_by":"Tom Becker"`) || !strings.Contains(list.Body.String(), `"invited_by":"Admin"`) {
		t.Fatalf("the teammate list is %s", list.Body)
	}

	stopped, _ := createInviteAs(t, h, tom, `{"expires_in_days":1}`)
	if got := letMembersInvite(t, h, operator, false); !strings.Contains(got, `"cancelled":1`) {
		t.Fatalf("switch off: %s", got)
	}
	if w := accept(t, h, stopped, "sam", inviteePassword); w.Code != http.StatusNotFound || errorCode(t, w) != "invite_invalid" {
		t.Fatalf("a link after the switch went off: %d %s", w.Code, w.Body)
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, invitesPath, ""}, {http.MethodPost, invitesPath, `{}`}, {http.MethodPost, inviteRevokePath, `{"id":"0123456789abcdef"}`},
	} {
		if w := tom.send(t, h, call.method, call.path, call.body); w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
			t.Fatalf("%s %s after the switch went off: %d %s", call.method, call.path, w.Code, w.Body)
		}
	}

	everything := strings.Join(logged, "\n")
	for _, line := range []string{"member invites turned on: 0 open", "member invites turned off: 1 open", "invite created: account " + h.accountDigest("tom")} {
		if !strings.Contains(everything, line) {
			t.Errorf("the log lacks %q:\n%s", line, everything)
		}
	}
	for _, private := range []string{token, stopped, "Tom Becker", "Riley Chen", "riley"} {
		if strings.Contains(everything, private) {
			t.Errorf("the log holds %q:\n%s", private, everything)
		}
	}
}

func TestRemovingAMemberStopsTheirLinksAndIsLogged(t *testing.T) {
	h, _ := teammateHandler(t)
	var logged []string
	h.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	letMembersInvite(t, h, operator, true)
	tom := joinByInvite(t, h, operator, "tom")
	token, _ := createInviteAs(t, h, tom, `{}`)
	if w := operator.send(t, h, http.MethodPost, teammateRemovePath, `{"username":"tom"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := accept(t, h, token, "riley", inviteePassword); w.Code != http.StatusNotFound || errorCode(t, w) != "invite_invalid" {
		t.Fatalf("a removed member's link: %d %s", w.Code, w.Body)
	}
	if w := tom.send(t, h, http.MethodPost, invitesPath, `{}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("a removed member invites: %d", w.Code)
	}
	if log := strings.Join(logged, "\n"); !strings.Contains(log, "1 open invites cancelled with their maker's removal: account "+h.accountDigest("tom")) {
		t.Fatalf("log: %s", log)
	}
}

func TestOnlyTheAdminTurnsMemberInvitesOn(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	tom := joinByInvite(t, h, operator, "tom")
	const body = `{"enabled":true}`
	if w := tom.send(t, h, http.MethodPost, memberInvitesPath, body); w.Code != http.StatusNotFound {
		t.Fatalf("a member: %d", w.Code)
	}
	if w := (webSession{}).send(t, h, http.MethodPost, memberInvitesPath, body); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", w.Code)
	}
	if w := (webSession{cookie: operator.cookie}).send(t, h, http.MethodPost, memberInvitesPath, body); w.Code != http.StatusForbidden || errorCode(t, w) != "request_rejected" {
		t.Fatalf("without CSRF: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{}`, `{"enabled":null}`, `{"enabled":"yes"}`, `{"enabled":true,"days":3}`} {
		if w := operator.send(t, h, http.MethodPost, memberInvitesPath, bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
	if h.accounts.MembersCanInvite() {
		t.Fatal("a refused call turned the switch on")
	}
	letMembersInvite(t, h, operator, true)
	if w := (webSession{cookie: tom.cookie}).send(t, h, http.MethodPost, invitesPath, `{}`); w.Code != http.StatusForbidden || errorCode(t, w) != "request_rejected" {
		t.Fatalf("a member without CSRF: %d %s", w.Code, w.Body)
	}
}

func TestAMemberWithAStartingPasswordCannotInviteYet(t *testing.T) {
	h, _ := teammateHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	letMembersInvite(t, h, operator, true)
	dana, _, _ := signInAs(t, h, "dana", addTeammate(t, h, operator, "dana"))
	if w := dana.send(t, h, http.MethodPost, invitesPath, `{}`); w.Code != http.StatusForbidden || errorCode(t, w) != "password_change_required" {
		t.Fatalf("invite before the password change: %d %s", w.Code, w.Body)
	}
	if canInvite(t, h, dana) != nil {
		t.Fatal("a session that must change its password says who may invite")
	}
}

func TestAMemberWhoSignsInWithAProviderCanInvite(t *testing.T) {
	h, fake, logged := ssoHandler(t)
	operator, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	letMembersInvite(t, h, operator, true)
	first, _ := createInviteAs(t, h, operator, `{"name":"Tom Becker"}`)
	join := func(address, token, username string, user int64) (*browser, string) {
		fake.githubUser = user
		b := newBrowser(address)
		start := b.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": token, "username": username})
		return b, b.returnFrom(t, h, fake.authorize(t, providerURL(t, start)))
	}
	tom, landed := join("192.0.2.20", first, "tom", 501)
	role, csrf := tom.signedInAs(h)
	if landed != "/ui/" || role != "submitter" {
		t.Fatalf("tom landed on %q as %q", landed, role)
	}
	create := func() string {
		w := tom.postJSON(h, invitesPath, csrf, map[string]any{})
		var reply struct {
			Token string `json:"token"`
		}
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("invite: %d %s", w.Code, w.Body)
		}
		return reply.Token
	}
	if riley, landed := join("192.0.2.21", create(), "riley", 502); landed != "/ui/" {
		t.Fatalf("riley landed on %q", landed)
	} else if role, _ := riley.signedInAs(h); role != "submitter" {
		t.Fatalf("riley is %q", role)
	}
	// The switch goes off while the next person is at GitHub.
	fake.githubUser = 503
	sam := newBrowser("192.0.2.22")
	start := sam.postJSON(h, "/ui/sign-in/github/start", "", map[string]string{"purpose": "invite", "token": create(), "username": "sam"})
	callback := fake.authorize(t, providerURL(t, start))
	letMembersInvite(t, h, operator, false)
	if landed := sam.returnFrom(t, h, callback); landed == "/ui/" {
		t.Fatal("a link cancelled on the way back from GitHub signed in")
	}
	if role, _ := sam.signedInAs(h); role != "" || len(h.accounts.Teammates()) != 2 {
		t.Fatalf("a cancelled link made an account: %+v", h.accounts.Teammates())
	}
	assertLogFree(t, *logged)
}

func TestMemberInvitesNeedStoredAccounts(t *testing.T) {
	h, dir := teammateHandler(t)
	path := filepath.Join(dir, "web-passwords.json")
	principals := []restserver.PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}
	passwords, err := restserver.LoadPasswordAccounts(path, principals, "admin")
	if err != nil {
		t.Fatal(err)
	}
	h.accounts, h.passwords = nil, passwords
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	if canInvite(t, h, owner) != nil {
		t.Fatal("a password file setup says who may invite")
	}
	for _, path := range []string{memberInvitesPath, invitesPath} {
		if w := owner.send(t, h, http.MethodPost, path, `{"enabled":true}`); w.Code != http.StatusNotFound {
			t.Fatalf("%s with a password file: %d", path, w.Code)
		}
	}

	open := signInOffHandler(t, openFront())
	reply, cookie := getLocalSession(t, open, "localhost:8443", proxyAddress)
	call := localRequest(http.MethodPost, memberInvitesPath, "localhost:8443", proxyAddress, `{"enabled":true}`)
	call.Header.Set("Content-Type", "application/json")
	call.Header.Set("Origin", "https://localhost:8443")
	call.Header.Set("X-CSRF-Token", reply.CSRF)
	call.AddCookie(cookie)
	w := httptest.NewRecorder()
	open.ServeHTTP(w, call)
	if w.Code != http.StatusNotFound {
		t.Fatalf("with sign-in off: %d %s", w.Code, w.Body)
	}
}

func TestAnAdminWithoutAnAccountStillManagesInvites(t *testing.T) {
	h, _ := teammateHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	letMembersInvite(t, h, owner, true)
	tom := joinByInvite(t, h, owner, "tom")
	_, invite := createInviteAs(t, h, tom, `{}`)

	// An access token or a page opened with sign-in off belongs to the admin but names no account.
	accounts := h.accounts
	h.accounts, h.passwords = nil, nil
	b := newBrowser("192.0.2.9")
	token, _ := b.session(b.request(h, http.MethodPost, "https://factory.example/ui/login", "token=web-test-token", map[string]string{"Origin": "https://factory.example", "Content-Type": "application/x-www-form-urlencoded"}, false))
	h.accounts = accounts
	if w := b.request(h, http.MethodGet, "https://factory.example/ui/session", "", nil, false); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "can_invite") {
		t.Fatalf("the session of an access token: %d %s", w.Code, w.Body)
	}

	list := b.request(h, http.MethodGet, "https://factory.example"+invitesPath, "", nil, false)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), fmt.Sprint(invite["id"])) || !strings.Contains(list.Body.String(), `"from_member":true`) {
		t.Fatalf("the invite list: %d %s", list.Code, list.Body)
	}
	if w := b.postJSON(h, inviteRevokePath, token.csrf, map[string]string{"id": fmt.Sprint(invite["id"])}); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if w := b.postJSON(h, invitesPath, token.csrf, map[string]string{}); w.Code == http.StatusCreated {
		t.Fatalf("an invite nobody made: %s", w.Body)
	}
}
