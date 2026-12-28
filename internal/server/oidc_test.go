package restserver

import "testing"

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
