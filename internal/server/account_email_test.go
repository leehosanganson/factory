package restserver

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestEmailFileCompatibility(t *testing.T) {
	s, path := newAccountStore(t, nil)
	_, pw, err := s.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	// The previous version rejects unknown fields in every account.
	type oldAccount struct {
		Username, Role, Salt string
		Principal            string `json:"principal_id"`
		Hash                 string `json:"password_hash"`
		Display              string `json:"display_name"`
		Enabled              bool
		MustChange           bool   `json:"must_change_password"`
		Created              string `json:"created_at"`
	}
	checkOld := func(want bool) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Version  int
			Accounts []oldAccount
		}
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		if err := d.Decode(&doc); (err == nil) != want || err != nil && !strings.Contains(err.Error(), `unknown field "email"`) {
			t.Fatalf("old reader: %v", err)
		}
	}
	checkOld(true)
	for _, bad := range []string{"a", "a@", "@b", "a@b@c", "a@b ", "a\u00a0@b", "a@\x00b", "a@.", "a@b.", "a@.b", "a@b..c", strings.Repeat("é", 126) + "@bc"} {
		if _, err := s.SetEmail("dana", bad); accountCode(err) != "email_invalid" {
			t.Errorf("invalid address accepted: %v", err)
		}
	}
	address := strings.Repeat("x", 252) + "@b"
	if _, err := s.SetEmail("dana", address); err != nil {
		t.Fatal(err)
	}
	checkOld(false)
	reopened := OpenAccountStore(path, "admin", nil)
	if a, ok := reopened.Authenticate(strings.ToUpper(address), pw); !ok || a.Username != "dana" {
		t.Fatal("email sign-in after restart")
	}
	if _, _, err := reopened.AddTeammate("Other", "a@b"); accountCode(err) != "invalid_username" {
		t.Fatal("email-like username accepted")
	}
	if _, err := reopened.SetEmail("dana", ""); err != nil {
		t.Fatal(err)
	}
	checkOld(true)
	if _, ok := reopened.Authenticate(address, pw); ok {
		t.Fatal("removed address still signs in")
	}
}

func TestEmailConcurrentEdits(t *testing.T) {
	s, path := newAccountStore(t, nil)
	if _, _, err := s.AddTeammate("Dana", "dana"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for user, address := range map[string]string{"owner": "a@b", "dana": "A@B"} {
		go func() { _, err := s.SetEmail(user, address); results <- err }()
	}
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if accountCode(a) != "email_taken" || b != nil {
		t.Fatalf("concurrent changes: %v %v", a, b)
	}
	reopened := OpenAccountStore(path, "admin", nil)
	if _, ok := reopened.Authenticate("owner", operatorPassword); !ok || len(reopened.Teammates()) != 1 {
		t.Fatal("lost account")
	}
}

func TestSwitchOffSurvivesRestartWithoutSessionSweep(t *testing.T) {
	s, path := newAccountStore(t, nil)
	_, token := createInvite(t, s, "Dana", 7)
	a, err := s.AcceptInviteWithIdentity(token, nil, "dana", danaGoogle)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetEmail("owner", danaGoogle.Label); err != nil {
		t.Fatal(err)
	}
	if s.Teammates()[0].HasPassword {
		t.Error("provider-only member has password")
	}
	if _, err := s.SetTeammateEnabled("dana", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResetTeammate("dana"); accountCode(err) != "turned_off" {
		t.Fatalf("reset of a turned off account: %v", err)
	}
	s = OpenAccountStore(path, "admin", nil)
	if _, ok := s.SignInWithIdentity("google", danaGoogle.Subject); ok {
		t.Fatal("disabled identity signed in or linked by email")
	}
	if _, err := s.SetTeammateEnabled("dana", true); err != nil {
		t.Fatal(err)
	}
	if s.CredentialCurrent("dana", a.Credential()) {
		t.Fatal("old session works again")
	}
	if signed, ok := s.SignInWithIdentity("google", danaGoogle.Subject); !ok || signed.Username != "dana" {
		t.Fatal("identity not restored")
	}
	if _, _, err := s.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTeammateEnabled("dana", true); accountCode(err) != "removed" {
		t.Fatal("removed account restored")
	}
}
