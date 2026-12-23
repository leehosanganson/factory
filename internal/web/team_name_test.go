package restweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOnlyTheAdminSavesTheTeamName(t *testing.T) {
	h, _ := teammateHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, owner, `{}`)
	joined := accept(t, h, token, "dana", inviteePassword)
	var reply map[string]any
	if joined.Code != http.StatusOK || json.Unmarshal(joined.Body.Bytes(), &reply) != nil {
		t.Fatalf("join: %d %s", joined.Code, joined.Body)
	}
	dana := webSession{cookie: sessionCookie(joined), csrf: stringField(reply, "csrf")}

	save := func(s webSession, body string) *httptest.ResponseRecorder {
		return s.send(t, h, http.MethodPost, teamNamePath, body)
	}
	if w := save(dana, `{"name":"Dana's"}`); w.Code != http.StatusNotFound {
		t.Fatalf("a teammate: %d %s", w.Code, w.Body)
	}
	if w := save(webSession{cookie: owner.cookie, csrf: "wrong"}, `{"name":"Forged"}`); w.Code != http.StatusForbidden {
		t.Fatalf("wrong CSRF token: %d %s", w.Code, w.Body)
	}
	foreign := httptest.NewRequest(http.MethodPost, "https://factory.example"+teamNamePath, strings.NewReader(`{"name":"Forged"}`))
	foreign.Header.Set("Content-Type", "application/json")
	foreign.Header.Set("Origin", "https://elsewhere.example")
	foreign.Header.Set("X-CSRF-Token", owner.csrf)
	foreign.AddCookie(owner.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, foreign)
	if w.Code != http.StatusForbidden {
		t.Fatalf("another site: %d %s", w.Code, w.Body)
	}
	if w := save(owner, `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("no name: %d %s", w.Code, w.Body)
	}
	if w := save(owner, `{"name":"`+strings.Repeat("a", 61)+`"}`); w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_team_name" {
		t.Fatalf("61 characters: %d %s", w.Code, w.Body)
	}
	if h.accounts.TeamName() != "" {
		t.Fatalf("a refused call saved %q", h.accounts.TeamName())
	}
	if w := save(owner, `{"name":" Harbour Lab "}`); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"name":"Harbour Lab"}` {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if w := owner.send(t, h, http.MethodGet, teammatesPath, ""); !strings.Contains(w.Body.String(), `"team_name":"Harbour Lab"`) {
		t.Fatalf("list: %s", w.Body)
	}
}

func TestInviteCheckNamesTheInviterAndTeamOnlyForAWorkingLink(t *testing.T) {
	h, _ := teammateHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	token, _ := createInviteAs(t, h, owner, `{}`)
	check := func(token string) (int, map[string]any, string) {
		t.Helper()
		w := redeem(t, h, inviteCheckPath, "192.0.2.10:4000", map[string]string{"token": token})
		var reply map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return w.Code, reply, w.Body.String()
	}
	code, reply, body := check(token)
	if code != http.StatusOK || reply["inviter"] != "" || reply["team"] != "" || strings.Contains(body, "owner") || strings.Contains(body, "admin") {
		t.Fatalf("with no names set: %d %s", code, body)
	}
	if err := h.accounts.SetAdminName("Jo Lee"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.accounts.SetTeamName("<b>Harbour</b> Lab"); err != nil {
		t.Fatal(err)
	}
	code, reply, body = check(token)
	if code != http.StatusOK || reply["inviter"] != "Jo Lee" || reply["team"] != "<b>Harbour</b> Lab" || strings.Contains(body, "owner") || strings.Contains(body, "admin") {
		t.Fatalf("with names set: %d %s", code, body)
	}
	if len(reply) != 5 {
		t.Fatalf("the reply says more than the page needs: %s", body)
	}

	_, _, unknown := check(strings.Repeat("a", 43))
	if w := accept(t, h, token, "dana", inviteePassword); w.Code != http.StatusOK {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	code, _, used := check(token)
	if code != http.StatusNotFound || used != unknown || strings.Contains(used, "Jo Lee") || strings.Contains(used, "Harbour") {
		t.Fatalf("a used link: %d %s, an unknown one: %s", code, used, unknown)
	}

	// Nothing a signed-out browser reads says the team's name.
	for _, path := range []string{"/ui", "/ui/session", "/ui/invite"} {
		r := httptest.NewRequest(http.MethodGet, "https://factory.example"+path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), "Harbour") {
			t.Errorf("%s names the team", path)
		}
	}
}
