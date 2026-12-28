package restweb

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestLastAdminCannotBeDisabledOrRemoved(t *testing.T) {
	h, _ := teammateHandler(t)
	owner := mustSignIn(t, h, "owner", teammateOperatorPassword)
	for path, body := range map[string]string{"/enabled": `{"username":"owner","enabled":false}`, "/remove": `{"username":"owner"}`} {
		w := owner.send(t, h, http.MethodPost, teammatesPath+path, body)
		if w.Code != 409 || errorCode(t, w) != "not_teammate" {
			t.Errorf("%s: %d", path, w.Code)
		}
		wantSignedIn(t, h, owner, true, "after refused change")
	}
	mustSignIn(t, h, "owner", teammateOperatorPassword)
}

func TestTeammateEmail(t *testing.T) {
	h, _ := teammateHandler(t)
	var log strings.Builder
	h.logf = func(format string, args ...any) { fmt.Fprintf(&log, format, args...) }
	owner := mustSignIn(t, h, "owner", teammateOperatorPassword)
	other := joinByInvite(t, h, owner, "other")
	post := func(path, body string, want int, code string) string {
		t.Helper()
		w := owner.send(t, h, "POST", teammatesPath+path, body)
		if w.Code != want || code != "" && errorCode(t, w) != code {
			t.Fatalf("%s: got %d want %d %s", path, w.Code, want, code)
		}
		return w.Body.String()
	}
	post("", `{"name":"Dana","email":"bad"}`, 400, "email_invalid")
	added := post("", `{"name":"Dana","email":"Dana@Example.org"}`, 201, "")
	var reply struct {
		Teammate teammateView
		Password string `json:"starting_password"`
	}
	if json.Unmarshal([]byte(added), &reply) != nil || reply.Teammate.Username == "" || len(reply.Password) < 20 {
		t.Fatal("missing username or password")
	}
	username := reply.Teammate.Username
	post("", `{"name":"Duplicate","email":"dana@example.org"}`, 409, "email_taken")
	post("/email", `{"username":"other","email":"DANA@example.org"}`, 409, "email_taken")
	post("/email", `{"username":"other","email":"bad"}`, 400, "email_invalid")
	post("/email", `{"username":"other"}`, 400, "invalid_request")
	post("/enabled", `{"username":"other"}`, 400, "invalid_request")
	list := owner.send(t, h, "GET", teammatesPath, "").Body.String()
	for _, field := range []string{`"email":""`, `"email":"Dana@Example.org"`, `"has_password":true`, `"must_change_password":true`, `"two_step":false`, `"sign_in_providers":[]`} {
		if !strings.Contains(list, field) {
			t.Errorf("list missing %s", field)
		}
	}
	if strings.Contains(list, reply.Password) {
		t.Fatal("password repeated")
	}
	dana := mustSignIn(t, h, "dANA@example.ORG", reply.Password)
	if !strings.Contains(dana.send(t, h, "GET", "/ui/session", "").Body.String(), `"email":"Dana@Example.org"`) {
		t.Error("missing own address")
	}
	for _, path := range []string{"/ui/session", teammatesPath, invitesPath, "/ui/api/v1/people"} {
		if strings.Contains(other.send(t, h, "GET", path, "").Body.String(), "@Example.org") {
			t.Errorf("address disclosed by %s", path)
		}
	}
	post("/enabled", `{"username":"`+username+`","enabled":false}`, 200, "")
	wantSignedIn(t, h, dana, false, "off")
	for _, input := range []string{"DANA@EXAMPLE.ORG", username, "absent@example.org", "other"} {
		w := signIn(h, "192.0.2.30", "", input, reply.Password)
		if w.Code != 401 || w.Body.String() != "invalid credentials\n" {
			t.Errorf("different sign-in refusal: %d", w.Code)
		}
	}
	post("/enabled", `{"username":"`+username+`","enabled":true}`, 200, "")
	mustSignIn(t, h, "dana@example.org", reply.Password)
	post("/email", `{"username":"`+username+`","email":""}`, 200, "")
	if _, status, _ := signInAs(t, h, "dana@example.org", reply.Password); status != 401 {
		t.Fatal("removed alias works")
	}
	mustSignIn(t, h, username, reply.Password)
	if strings.Contains(log.String(), "@") {
		t.Error("email in logs")
	}
}

func TestEmailSharesUsernameSignInLimit(t *testing.T) {
	h, _ := teammateHandler(t)
	owner := mustSignIn(t, h, "owner", teammateOperatorPassword)
	if w := owner.send(t, h, "POST", teammatesPath+"/email", `{"username":"owner","email":"admin@example.org"}`); w.Code != 200 {
		t.Fatalf("set email: %d", w.Code)
	}
	for i := range usernameFailureLimit {
		user := []string{"owner", "Admin@example.org", "ADMIN@example.org"}[i%3]
		if w := signIn(h, fmt.Sprintf("192.0.2.%d", i+1), "", user, "wrong"); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	for _, user := range []string{"owner", "admin@example.org"} {
		if w := signIn(h, "192.0.2.99", "", user, teammateOperatorPassword); w.Code != 429 {
			t.Errorf("alias bypassed limit: %d", w.Code)
		}
	}
}

func TestRemovedMemberDiffersFromOneWhoIsOff(t *testing.T) {
	h, _ := teammateHandler(t)
	owner := mustSignIn(t, h, "owner", teammateOperatorPassword)
	post := func(path, body string, want int) teammateView {
		t.Helper()
		w := owner.send(t, h, http.MethodPost, teammatesPath+path, body)
		var reply struct{ Teammate teammateView }
		if w.Code != want || want < 300 && json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("%s: got %d want %d", path, w.Code, want)
		}
		return reply.Teammate
	}
	off := post("", `{"name":"Off","email":"off@example.org"}`, 201).Username
	gone := post("", `{"name":"Gone","email":"gone@example.org"}`, 201).Username
	post("/enabled", `{"username":"`+off+`","enabled":false}`, 200)
	if w := owner.send(t, h, http.MethodPost, teammatesPath+"/remove", `{"username":"`+gone+`"}`); w.Code != 200 {
		t.Fatalf("remove: %d", w.Code)
	}
	var list struct{ Teammates []teammateView }
	if err := json.Unmarshal(owner.send(t, h, http.MethodGet, teammatesPath, "").Body.Bytes(), &list); err != nil || len(list.Teammates) != 2 {
		t.Fatalf("list: %v %d", err, len(list.Teammates))
	}
	for _, person := range list.Teammates {
		removed, email := person.Username == gone, "off@example.org"
		if removed {
			email = ""
		}
		if person.Enabled || person.Removed != removed || person.Email != email {
			t.Errorf("%s: %+v", person.Name, person)
		}
	}
	// The address of somebody who left is free again, and their old record cannot take it back.
	post("", `{"name":"Gone again","email":"gone@example.org"}`, 201)
	if w := owner.send(t, h, http.MethodPost, teammatesPath+"/email", `{"username":"`+gone+`","email":"new@example.org"}`); w.Code != 409 || errorCode(t, w) != "removed" {
		t.Fatalf("address on a removed account: %d", w.Code)
	}
}
