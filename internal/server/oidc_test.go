package restserver

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func setPolicy(s *AccountStore, join, group string) error {
	s.BindSignInService("team")
	policy, err := s.SignInPolicy()
	if err != nil {
		return err
	}
	_, err = s.SetSignInPolicy(join, group, policy.Revision)
	return err
}

func TestOIDCJoinHashOutsideLock(t *testing.T) {
	s, _ := newAccountStore(t, nil)
	id := Identity{Provider: "oidc", Issuer: "https://team.example", Subject: "1"}
	calls := 0
	hash := func(password string) ([]byte, []byte, error) {
		calls++
		if !s.mu.TryLock() {
			t.Fatal("hashing under store lock")
		}
		s.mu.Unlock()
		if err := setPolicy(s, "invited", ""); err != nil {
			t.Fatal(err)
		}
		return hashPassword(password)
	}
	if _, ok := s.signInIdentity(id, hash); ok || calls != 0 {
		t.Fatal("hashed for closed registration")
	}
	if err := setPolicy(s, "everyone", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.signInIdentity(id, hash); ok || calls != 1 {
		t.Fatal("join did not recheck policy after hashing")
	}
}

func TestOIDCJoinPrivateName(t *testing.T) {
	s, path := newAccountStore(t, nil)
	if err := setPolicy(s, "everyone", ""); err != nil {
		t.Fatal(err)
	}
	id := Identity{Provider: "oidc", Issuer: "https://team.example", Subject: "1", DisplayName: "User <private@example.com>"}
	a, ok := s.SignInIdentity(id)
	members := OpenAccountStore(path, "admin", nil).Teammates()
	if !ok || len(members) != 1 || members[0].Name != a.Username {
		t.Fatal("expected generated username instead of email")
	}
}

func TestOIDCIssuerLimit(t *testing.T) {
	c := OIDCConfig{Name: "Team", SignInProviderConfig: SignInProviderConfig{ClientID: "app", ClientSecretFile: "/etc/secret"}}
	for _, size := range []int{512, 513} {
		c.Issuer = "https://team/" + strings.Repeat("x", size-len("https://team/"))
		if c.Valid("/setup") != (size == 512) {
			t.Errorf("config: issuer length %d", size)
		}
		if validIdentity(Identity{Provider: "oidc", Issuer: c.Issuer, Subject: "1"}) != (size == 512) {
			t.Errorf("identity: issuer length %d", size)
		}
	}
}

func TestOIDCAccountSizeLimit(t *testing.T) {
	s, path := newAccountStore(t, nil)
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the encoded limit: each ampersand becomes six JSON bytes.
	s.accounts[0].Identities = []storedIdentity{{Identity: Identity{Label: strings.Repeat("&", 180000)}}}
	if err := setPolicy(s, "everyone", "staff"); accountCode(err) != "accounts_too_large" {
		t.Errorf("expected size error, got %v", err)
	}
	if !s.loaded || s.oidcJoin != "" || s.oidcGroup != "" || len(s.accounts) != 1 {
		t.Error("changed loaded state")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Error("changed accounts file")
	}
}

func TestUnboundPolicyKeepsGroup(t *testing.T) {
	s, path := newAccountStore(t, nil)
	if err := setPolicy(s, "everyone", "staff"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	delete(file, "oidc_service")
	writeAccountFile(t, path, file)
	s = OpenAccountStore(path, "admin", nil)
	s.BindSignInService("team")
	if p, err := s.SignInPolicy(); err != nil || p.Join != "invited" || p.Group != "staff" {
		t.Fatal("unbound policy widened access")
	}
	if err := setPolicy(s, "everyone", "staff"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.SignInPolicy(); err != nil || p.Join != "everyone" {
		t.Fatal("admin could not reopen joining")
	}
}

func TestOIDCPolicyAndLinksSurviveRestart(t *testing.T) {
	s, path, _ := twoStepStore(t)
	id := Identity{Provider: "oidc", Issuer: "https://team.example/", Subject: "1", Label: "dana@example.com", Groups: []string{"members"}}
	if _, ok := s.SignInIdentity(id); ok {
		t.Fatal("joined without invitation")
	}
	linkIdentity(t, s, "dana", danaPassword, id)
	if err := setPolicy(s, "everyone", "members"); err != nil {
		t.Fatal(err)
	}
	s = OpenAccountStore(path, "admin", nil)
	s.BindSignInService("other")
	if p, err := s.SignInPolicy(); err != nil || p.Join != "invited" || p.Group != "members" {
		t.Fatal("service change must close registration and keep the group")
	}
	if _, ok := s.SignInIdentity(Identity{Provider: "oidc", Issuer: "https://other.example/", Subject: "2", Groups: id.Groups}); ok {
		t.Fatal("joined through another service")
	}
	s.BindSignInService("team")
	if p, err := s.SignInPolicy(); err != nil || p.Join != "everyone" || p.Group != "members" {
		t.Fatal("lost policy")
	}
	id.Label = "new@example.com"
	if a, ok := s.SignInIdentity(id); !ok || a.Username != "dana" {
		t.Fatal("lost link after rename")
	}
	id.Issuer = "https://another.example/"
	if a, ok := s.SignInIdentity(id); !ok || a.Username == "dana" || a.Principal.Role != "submitter" {
		t.Fatal("issuer did not distinguish subjects")
	}
	id.Groups = nil
	if _, ok := s.SignInIdentity(id); ok {
		t.Fatal("signed in without group")
	}
}
