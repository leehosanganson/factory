package restserver

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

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
		if err := s.SetSignInPolicy("invited", ""); err != nil {
			t.Fatal(err)
		}
		return hashPassword(password)
	}
	if _, ok := s.signInIdentity(id, hash); ok || calls != 0 {
		t.Fatal("hashed for closed registration")
	}
	if err := s.SetSignInPolicy("everyone", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.signInIdentity(id, hash); ok || calls != 1 {
		t.Fatal("join did not recheck policy after hashing")
	}
}

func TestOIDCJoinPrivateName(t *testing.T) {
	s, path := newAccountStore(t, nil)
	if err := s.SetSignInPolicy("everyone", ""); err != nil {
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
	if err := s.SetSignInPolicy("everyone", "staff"); accountCode(err) != "accounts_too_large" {
		t.Errorf("expected size error, got %v", err)
	}
	if !s.loaded || s.oidcJoin != "" || s.oidcGroup != "" || len(s.accounts) != 1 {
		t.Error("changed loaded state")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Error("changed accounts file")
	}
}

func TestOIDCPolicyAndLinksSurviveRestart(t *testing.T) {
	s, path, _ := twoStepStore(t)
	id := Identity{Provider: "oidc", Issuer: "https://team.example/", Subject: "1", Label: "dana@example.com", Groups: []string{"members"}}
	if _, ok := s.SignInIdentity(id); ok {
		t.Fatal("joined without invitation")
	}
	linkIdentity(t, s, "dana", danaPassword, id)
	if err := s.SetSignInPolicy("everyone", "members"); err != nil {
		t.Fatal(err)
	}
	s = OpenAccountStore(path, "admin", nil)
	if join, group, err := s.SignInPolicy(); err != nil || join != "everyone" || group != "members" {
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
