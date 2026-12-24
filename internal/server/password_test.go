package restserver

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPasswordAccounts(t *testing.T) {
	salt := []byte("0123456789abcdef")
	hash, err := pbkdf2.Key(sha256.New, "correct horse battery staple", salt, 600000, 32)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": "alice", "principal_id": "owner", "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}}})
	path := filepath.Join(t.TempDir(), "passwords.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	principals := []PrincipalConfig{{ID: "owner", Role: "submitter", Enabled: true}}
	auth, err := LoadPasswordAccounts(path, principals, "operator")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user, password string
		ok             bool
	}{{"alice", "correct horse battery staple", true}, {"alice", "wrong", false}, {"missing", "correct horse battery staple", false}, {"owner", "correct horse battery staple", false}} {
		got, ok := auth.Authenticate(tc.user, tc.password)
		if ok != tc.ok || ok && (got.ID != "owner" || got.Role != "submitter") {
			t.Errorf("Authenticate(%q)=(%v,%v)", tc.user, got, ok)
		}
	}
	if got, ok := auth.Principal("alice"); !ok || got.ID != "owner" || got.Role != "submitter" {
		t.Errorf("Principal(alice)=(%v,%v)", got, ok)
	}
	for _, unknown := range []string{"", "owner", "missing"} {
		if got, ok := auth.Principal(unknown); ok {
			t.Errorf("Principal(%q)=(%v,%v)", unknown, got, ok)
		}
	}
	for _, invalid := range []string{
		`{"version":1,"version":1,"accounts":[]}`,
		string(bytes.Replace(data, []byte(`"version":1`), []byte(`"Version":1`), 1)),
		string(bytes.Replace(data, []byte(`"username":"alice"`), []byte(`"username":"ignored","username":"alice"`), 1)),
	} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPasswordAccounts(path, principals, "operator"); err == nil {
			t.Fatal("ambiguous password verifier accepted")
		}
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	principals[0].Enabled = false
	if _, err := LoadPasswordAccounts(path, principals, "operator"); err == nil {
		t.Fatal("disabled principal accepted")
	}
	principals[0].Enabled = true
	if _, err := LoadPasswordAccounts(path, principals, "operator"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPasswordAccounts(path, principals, "operator"); err == nil {
		t.Fatal("public password verifier accepted")
	}
}

func TestAdminNameKeepsThePasswordFileSafe(t *testing.T) {
	account := func(username, principal, name string) map[string]string {
		entry := map[string]string{"username": username, "principal_id": principal, "salt": strings.Repeat("ab", 16), "password_hash": strings.Repeat("cd", 32)}
		if name != "" {
			entry["display_name"] = name
		}
		return entry
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "passwords.json")
	write := func(accounts ...map[string]string) []byte {
		data, _ := json.Marshal(map[string]any{"version": 1, "accounts": accounts})
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	principals := []PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}, {ID: "alice", Role: "submitter", Enabled: true}}
	load := func() (*PasswordAccounts, error) { return LoadPasswordAccounts(path, principals, "admin") }

	for name, accounts := range map[string][]map[string]string{
		"teammate with a name": {account("owner", "admin", ""), account("alice", "alice", "Alice")},
		"two admin names":      {account("owner", "admin", "Jo"), account("owner2", "admin", "Mira")},
		"control character":    {account("owner", "admin", "Jo\nLee")},
	} {
		write(accounts...)
		if _, err := load(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	write(account("owner", "admin", ""), account("alice", "alice", ""))
	accounts, err := load()
	if err != nil {
		t.Fatal(err)
	}
	refused := func(why string, want []byte) {
		t.Helper()
		var accountErr *AccountError
		if err := accounts.SetAdminName("Jo Lee"); !errors.As(err, &accountErr) || accounts.AdminName() != "" {
			t.Fatalf("%s: err %v, name %q", why, err, accounts.AdminName())
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: the file changed: %s %v", why, got, err)
		}
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		refused("read-only folder", original)
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	refused("rotated outside Factory", write(account("owner", "admin", "")))

	if accounts, err = load(); err != nil {
		t.Fatal(err)
	}
	if err := accounts.SetAdminName("Jo Lee"); err != nil {
		t.Fatal(err)
	}
	if again, err := load(); err != nil || again.AdminName() != "Jo Lee" {
		t.Fatalf("saved name: %v", err)
	}
}
